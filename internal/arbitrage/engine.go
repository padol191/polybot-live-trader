package arbitrage

import (
	"context"
	"fmt"
	"log"
	"math"
	"sync"
	"time"

	"github.com/polybot/internal/binance"
	"github.com/polybot/internal/db"
	"github.com/polybot/internal/kelly"
	"github.com/polybot/internal/polymarket"
	"github.com/polybot/internal/telegram"
	"github.com/polybot/pkg/models"
)

// Engine is the core arbitrage loop
type Engine struct {
	mu        sync.RWMutex
	cfg       *models.Config
	poly      *polymarket.Client
	feed      *binance.PriceFeed
	tg        *telegram.Bot
	database  *db.DB
	portfolio *models.Portfolio
	kill      *models.KillSwitch
	signals   chan *models.ArbitrageSignal
	lastTrade map[string]time.Time
	dayStart  float64
	startedAt time.Time
}

// New creates an arbitrage Engine
func New(
	cfg *models.Config,
	poly *polymarket.Client,
	feed *binance.PriceFeed,
	tg *telegram.Bot,
	database *db.DB,
) *Engine {
	return &Engine{
		cfg:  cfg,
		poly: poly,
		feed: feed,
		tg:   tg,
		database: database,
		portfolio: &models.Portfolio{
			TotalValue:    cfg.InitialCapital,
			AvailableCash: cfg.InitialCapital,
			PeakValue:     cfg.InitialCapital,
		},
		kill:      &models.KillSwitch{},
		signals:   make(chan *models.ArbitrageSignal, 64),
		lastTrade: make(map[string]time.Time),
		dayStart:  cfg.InitialCapital,
		startedAt: time.Now(),
	}
}

// Run starts the main trading loop
func (e *Engine) Run(ctx context.Context) error {
	log.Printf("[engine] starting — paper=%v, capital=$%.2f", e.cfg.PaperTrading, e.cfg.InitialCapital)

	// Snapshot loop (every 5 min)
	go e.snapshotLoop(ctx)
	// Evaluation loop (on every Binance price update)
	go e.evaluationLoop(ctx)
	// Execution loop (on confirmed signals)
	go e.executionLoop(ctx)

	<-ctx.Done()
	return ctx.Err()
}

// evaluationLoop watches Binance price updates and checks all Poly markets
func (e *Engine) evaluationLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case price, ok := <-e.feed.Updates():
			if !ok {
				return
			}
			if e.kill.Triggered {
				continue
			}
			e.evaluateMarkets(price)
		}
	}
}

func (e *Engine) evaluateMarkets(price *models.CEXPrice) {
	markets := e.poly.Markets()
	for _, m := range markets {
		if !m.Active {
			continue
		}
		// Only process markets matching this asset
		if !assetMatchesSymbol(m.Asset, price.Symbol) {
			continue
		}

		book, ok := e.poly.GetBook(m.ConditionID)
		if !ok || book.MidPrice == 0 {
			continue
		}

		// Determine the relevant % change for this market's interval
		var changePct float64
		switch m.Interval {
		case "5MIN":
			changePct = price.Change5m
		case "15MIN":
			changePct = price.Change15m
		}

		// Lag detection: Poly odds vs. what CEX move implies
		implied := kelly.ImpliedOddsFromMove(changePct, m.Outcome, m.Interval)
		polyOdds := book.MidPrice // e.g. 0.45
		edge := implied - polyOdds

		lag := math.Abs(edge)
		if lag < e.cfg.LagThreshold {
			continue // not enough lag to investigate
		}

		// Determine trade direction
		direction := "BUY"
		if edge < 0 {
			direction = "SELL"
			edge = -edge
		}

		if edge < e.cfg.MinEdge {
			continue
		}

		// Confidence estimate (using absolute change and rough lag time)
		lagSec := time.Since(book.UpdatedAt).Seconds()
		conf := kelly.Confidence(edge, math.Abs(changePct), lagSec)
		if conf < e.cfg.MinConfidence {
			continue
		}

		// Kelly sizing
		// b = implied payout for binary contract
		var b float64
		if direction == "BUY" {
			b = (1.0 / implied) - 1.0
		} else {
			b = (1.0 / (1 - implied)) - 1.0
		}
		kf := kelly.Kelly(implied, b, e.cfg.KellyFraction)

		e.mu.RLock()
		cash := e.portfolio.AvailableCash
		total := e.portfolio.TotalValue
		e.mu.RUnlock()

		size := kelly.PositionSize(total, kf, e.cfg.MaxPositionPct)
		if e.cfg.FixedTradeUSD > 0 {
			size = e.cfg.FixedTradeUSD
		}
		if size > cash {
			size = cash
		}
		if size <= 0 {
			continue
		}
		if size < e.cfg.MinTradeUSD {
			continue
		}

		signal := &models.ArbitrageSignal{
			Market:        m,
			PolyOdds:      polyOdds,
			ImpliedOdds:   implied,
			Edge:          edge,
			Confidence:    conf,
			Direction:     direction,
			KellyFraction: kf,
			PositionSize:  size,
			DetectedAt:    time.Now(),
		}

		log.Printf("[engine] signal: %s %s | poly=%.3f implied=%.3f edge=%.3f conf=%.3f size=$%.2f",
			direction, m.Symbol, polyOdds, implied, edge, conf, size)

		select {
		case e.signals <- signal:
		default:
			log.Printf("[engine] signal channel full, dropping %s", m.Symbol)
		}
	}
}

// executionLoop processes confirmed signals
func (e *Engine) executionLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case sig, ok := <-e.signals:
			if !ok {
				return
			}
			if e.kill.Triggered {
				log.Printf("[engine] kill switch active — ignoring signal")
				continue
			}
			if err := e.execute(ctx, sig); err != nil {
				log.Printf("[engine] execution error: %v", err)
				_ = e.tg.Send(fmt.Sprintf("⚠️ EXECUTION ERROR\nMarket: %s\nReason: %v", sig.Market.Symbol, err))
			}
		}
	}
}

func (e *Engine) execute(ctx context.Context, sig *models.ArbitrageSignal) error {
	e.mu.RLock()
	last := e.lastTrade[sig.Market.ConditionID]
	e.mu.RUnlock()
	if e.cfg.MarketCooldownSec > 0 && !last.IsZero() && time.Since(last) < time.Duration(e.cfg.MarketCooldownSec)*time.Second {
		return fmt.Errorf("cooldown active for %s", sig.Market.Symbol)
	}

	// Log signal regardless of outcome
	if err := e.database.InsertSignal(sig, true); err != nil {
		log.Printf("[engine] signal log error: %v", err)
	}

	// Check kill switch / drawdown before placing
	if err := e.checkDrawdown(); err != nil {
		return err
	}

	trade := &models.Trade{
		MarketID:   sig.Market.ConditionID,
		Question:   sig.Market.Question,
		Direction:  sig.Direction,
		EntryPrice: sig.PolyOdds,
		Size:       sig.PositionSize,
		Status:     "PAPER",
		Edge:       sig.Edge,
		Confidence: sig.Confidence,
		OpenedAt:   time.Now(),
	}
	if !e.cfg.PaperTrading {
		trade.Status = "OPEN"
	}

	// Submit to Polymarket (or log if paper)
	if err := e.poly.PlaceOrder(ctx, sig.Market, sig.Direction, sig.PolyOdds, sig.PositionSize, e.cfg.PaperTrading); err != nil {
		return fmt.Errorf("placing order: %w", err)
	}

	// Persist trade
	id, err := e.database.InsertTrade(trade)
	if err != nil {
		return fmt.Errorf("persisting trade: %w", err)
	}
	trade.ID = id

	// Update portfolio state
	e.mu.Lock()
	e.portfolio.AvailableCash -= sig.PositionSize
	e.portfolio.OpenPositions = append(e.portfolio.OpenPositions, trade)
	e.lastTrade[sig.Market.ConditionID] = time.Now()
	e.mu.Unlock()

	// Telegram alert
	mode := "📄 PAPER"
	if !e.cfg.PaperTrading {
		mode = "🔴 LIVE"
	}
	msg := fmt.Sprintf(
		"%s TRADE OPENED\n"+
			"Market: %s\n"+
			"Direction: %s @ %.4f\n"+
			"Size: $%.2f | Edge: %.1f%% | Conf: %.0f%%\n"+
			"Kelly: %.2f%%",
		mode, sig.Market.Symbol,
		sig.Direction, sig.PolyOdds,
		sig.PositionSize, sig.Edge*100, sig.Confidence*100,
		sig.KellyFraction*100,
	)
	if err := e.tg.Send(msg); err != nil {
		log.Printf("[engine] telegram error: %v", err)
	}

	return nil
}

// SimulateClose marks a paper trade as closed (for testing)
func (e *Engine) SimulateClose(tradeID int64, exitPrice float64) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	for i, t := range e.portfolio.OpenPositions {
		if t.ID != tradeID {
			continue
		}
		now := time.Now()
		pnl := (exitPrice - t.EntryPrice) * t.Size
		if t.Direction == "SELL" {
			pnl = -pnl
		}
		if err := e.database.CloseTrade(tradeID, exitPrice, pnl, now); err != nil {
			return err
		}
		e.portfolio.OpenPositions = append(e.portfolio.OpenPositions[:i], e.portfolio.OpenPositions[i+1:]...)
		e.portfolio.AvailableCash += t.Size + pnl
		e.portfolio.TotalPnL += pnl
		e.portfolio.DailyPnL += pnl
		e.portfolio.TotalTrades++
		if pnl > 0 {
			e.portfolio.WinningTrades++
		}
		if e.portfolio.TotalTrades > 0 {
			e.portfolio.WinRate = float64(e.portfolio.WinningTrades) / float64(e.portfolio.TotalTrades)
		}

		msg := fmt.Sprintf("✅ TRADE CLOSED\nID: %d | PnL: $%.2f (%.1f%%)",
			tradeID, pnl, (pnl/t.Size)*100)
		_ = e.tg.Send(msg)

		return e.checkDrawdown()
	}
	return fmt.Errorf("trade %d not found in open positions", tradeID)
}

func (e *Engine) checkDrawdown() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	total := e.portfolio.AvailableCash
	for _, t := range e.portfolio.OpenPositions {
		total += t.Size
	}
	e.portfolio.TotalValue = total

	if total > e.portfolio.PeakValue {
		e.portfolio.PeakValue = total
	}

	drawdown := 0.0
	if e.portfolio.PeakValue > 0 {
		drawdown = (e.portfolio.PeakValue - total) / e.portfolio.PeakValue
	}
	e.portfolio.DrawdownPct = drawdown

	dailyDD := 0.0
	if e.dayStart > 0 {
		dailyDD = (e.dayStart - total) / e.dayStart
	}

	if dailyDD >= e.cfg.MaxDailyDrawdown {
		e.kill.Triggered = true
		e.kill.Reason = fmt.Sprintf("daily drawdown %.1f%% exceeded limit %.1f%%", dailyDD*100, e.cfg.MaxDailyDrawdown*100)
		e.kill.TriggeredAt = time.Now()

		msg := fmt.Sprintf("🚨 KILL SWITCH TRIGGERED\n%s\nHalting all trading.", e.kill.Reason)
		_ = e.tg.Send(msg)
		log.Printf("[engine] KILL SWITCH: %s", e.kill.Reason)

		return fmt.Errorf("kill switch: %s", e.kill.Reason)
	}

	// Warn at 15%
	if dailyDD >= 0.15 {
		msg := fmt.Sprintf("⚠️ DRAWDOWN WARNING: %.1f%% daily loss", dailyDD*100)
		_ = e.tg.Send(msg)
	}

	return nil
}

func (e *Engine) snapshotLoop(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.mu.RLock()
			p := *e.portfolio
			e.mu.RUnlock()
			if err := e.database.SaveSnapshot(&p); err != nil {
				log.Printf("[engine] snapshot error: %v", err)
			}
		}
	}
}

// Portfolio returns a snapshot of current portfolio state (thread-safe)
func (e *Engine) Portfolio() models.Portfolio {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return *e.portfolio
}

// KillSwitch returns kill switch state
func (e *Engine) KillSwitch() models.KillSwitch {
	return *e.kill
}

// ResetDayStart resets the daily starting value (called at midnight)
func (e *Engine) ResetDayStart() {
	e.mu.Lock()
	e.dayStart = e.portfolio.TotalValue
	e.portfolio.DailyPnL = 0
	e.mu.Unlock()
}

func assetMatchesSymbol(asset, symbol string) bool {
	switch asset {
	case "BTC":
		return symbol == "BTCUSDT"
	case "ETH":
		return symbol == "ETHUSDT"
	}
	return false
}
