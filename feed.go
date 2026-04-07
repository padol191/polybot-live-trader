package binance

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/polybot/pkg/models"
)

const (
	wsBase      = "wss://stream.binance.com:9443/stream?streams="
	reconnectWait = 5 * time.Second
	pingInterval  = 20 * time.Second
)

// bookTickerMsg is the raw Binance stream payload
type bookTickerMsg struct {
	Stream string `json:"stream"`
	Data   struct {
		Symbol   string `json:"s"`
		BidPrice string `json:"b"`
		AskPrice string `json:"a"`
	} `json:"data"`
}

// klineMsg is used for historical candle snapshots
type klineMsg struct {
	EventType string `json:"e"`
	Symbol    string `json:"s"`
	Kline     struct {
		Interval  string `json:"i"`
		CloseTime int64  `json:"T"`
		Open      string `json:"o"`
		Close     string `json:"c"`
		IsClosed  bool   `json:"x"`
	} `json:"k"`
}

// PriceFeed streams real-time prices from Binance
type PriceFeed struct {
	mu      sync.RWMutex
	prices  map[string]*models.CEXPrice // keyed by "BTCUSDT" etc.
	history map[string][]float64        // recent close prices per symbol

	updates chan *models.CEXPrice
	done    chan struct{}
}

// NewPriceFeed creates a feed for the given Binance symbols (e.g. "BTCUSDT","ETHUSDT")
func NewPriceFeed(symbols []string) *PriceFeed {
	pf := &PriceFeed{
		prices:  make(map[string]*models.CEXPrice),
		history: make(map[string][]float64),
		updates: make(chan *models.CEXPrice, 256),
		done:    make(chan struct{}),
	}
	for _, s := range symbols {
		pf.prices[s] = &models.CEXPrice{Symbol: s}
		pf.history[s] = make([]float64, 0, 300)
	}
	return pf
}

// Start opens the WebSocket and begins streaming; blocks until ctx is cancelled
func (pf *PriceFeed) Start(ctx context.Context, symbols []string) error {
	streams := buildStreamList(symbols)
	url := wsBase + streams

	for {
		select {
		case <-ctx.Done():
			close(pf.done)
			return ctx.Err()
		default:
		}

		if err := pf.connect(ctx, url); err != nil {
			log.Printf("[binance] connection error: %v — retrying in %s", err, reconnectWait)
			select {
			case <-ctx.Done():
				close(pf.done)
				return ctx.Err()
			case <-time.After(reconnectWait):
			}
		}
	}
}

func (pf *PriceFeed) connect(ctx context.Context, url string) error {
	log.Printf("[binance] connecting to %s", url)

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, url, nil)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()

	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pingInterval * 2))
	})

	pingTicker := time.NewTicker(pingInterval)
	defer pingTicker.Stop()

	readErr := make(chan error, 1)
	go func() {
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				readErr <- fmt.Errorf("read: %w", err)
				return
			}
			if err := pf.handleMessage(msg); err != nil {
				log.Printf("[binance] message error: %v", err)
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			_ = conn.WriteMessage(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
			return nil
		case err := <-readErr:
			return err
		case <-pingTicker.C:
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return fmt.Errorf("ping: %w", err)
			}
		}
	}
}

func (pf *PriceFeed) handleMessage(raw []byte) error {
	// Try book ticker first (for mid-price)
	var bt bookTickerMsg
	if err := json.Unmarshal(raw, &bt); err == nil && bt.Data.Symbol != "" {
		return pf.applyBookTicker(bt)
	}

	// Try kline
	var kl klineMsg
	if err := json.Unmarshal(raw, &kl); err == nil && kl.EventType == "kline" {
		return pf.applyKline(kl)
	}

	return nil
}

func (pf *PriceFeed) applyBookTicker(msg bookTickerMsg) error {
	bid := parseFloat(msg.Data.BidPrice)
	ask := parseFloat(msg.Data.AskPrice)
	if bid == 0 && ask == 0 {
		return nil
	}
	mid := (bid + ask) / 2.0

	pf.mu.Lock()
	p, ok := pf.prices[msg.Data.Symbol]
	if !ok {
		p = &models.CEXPrice{Symbol: msg.Data.Symbol}
		pf.prices[msg.Data.Symbol] = p
	}

	// Maintain rolling history (max 300 ticks ~ 5 min at 1s intervals)
	hist := pf.history[msg.Data.Symbol]
	hist = append(hist, mid)
	if len(hist) > 300 {
		hist = hist[len(hist)-300:]
	}
	pf.history[msg.Data.Symbol] = hist

	prevPrice := p.Price
	p.Price = mid
	p.UpdatedAt = time.Now()

	// Compute approximate % changes from history window
	if len(hist) >= 300 {
		p.Change5m = pctChange(hist[len(hist)-300], mid)
	} else if prevPrice > 0 {
		p.Change5m = pctChange(prevPrice, mid)
	}
	if len(hist) >= 300 {
		p.Change15m = pctChange(hist[0], mid) // oldest in 300-tick window
	}

	snapshot := *p
	pf.mu.Unlock()

	select {
	case pf.updates <- &snapshot:
	default:
		// Drop if channel full — dashboard will catch next tick
	}
	return nil
}

func (pf *PriceFeed) applyKline(msg klineMsg) error {
	close := parseFloat(msg.Kline.Close)
	if close == 0 {
		return nil
	}

	pf.mu.Lock()
	p, ok := pf.prices[msg.Symbol]
	if !ok {
		p = &models.CEXPrice{Symbol: msg.Symbol}
		pf.prices[msg.Symbol] = p
	}
	p.Price = close
	p.UpdatedAt = time.Now()
	pf.mu.Unlock()

	return nil
}

// GetPrice returns the latest price for a symbol (thread-safe)
func (pf *PriceFeed) GetPrice(symbol string) (*models.CEXPrice, bool) {
	pf.mu.RLock()
	defer pf.mu.RUnlock()
	p, ok := pf.prices[symbol]
	if !ok {
		return nil, false
	}
	cp := *p
	return &cp, true
}

// Updates returns the channel of price updates
func (pf *PriceFeed) Updates() <-chan *models.CEXPrice {
	return pf.updates
}

// buildStreamList formats symbols into Binance combined stream path
func buildStreamList(symbols []string) string {
	result := ""
	for i, s := range symbols {
		lower := toLower(s)
		if i > 0 {
			result += "/"
		}
		// Subscribe to both bookTicker (real-time quotes) and 1m klines
		result += lower + "@bookTicker/" + lower + "@kline_1m"
	}
	return result
}

func toLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func pctChange(from, to float64) float64 {
	if from == 0 {
		return 0
	}
	return math.Round(((to-from)/from)*10000) / 100 // 2 decimal places, as %
}

func parseFloat(s string) float64 {
	var f float64
	fmt.Sscanf(s, "%f", &f)
	return f
}
