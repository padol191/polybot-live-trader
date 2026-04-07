package dashboard

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/polybot/internal/arbitrage"
	"github.com/polybot/internal/binance"
	"github.com/polybot/internal/db"
	"github.com/polybot/pkg/models"
	"github.com/rivo/tview"
)

// Dashboard renders the TUI trading dashboard
type Dashboard struct {
	app      *tview.Application
	engine   *arbitrage.Engine
	feed     *binance.PriceFeed
	database *db.DB
	cfg      *models.Config

	// UI panels
	headerBox    *tview.TextView
	portfolioBox *tview.TextView
	positionsBox *tview.Table
	tradesBox    *tview.Table
	pricesBox    *tview.TextView
	statusBox    *tview.TextView
	logBox       *tview.TextView
}

// New creates and wires up the dashboard
func New(engine *arbitrage.Engine, feed *binance.PriceFeed, database *db.DB, cfg *models.Config) *Dashboard {
	return &Dashboard{
		app:      tview.NewApplication(),
		engine:   engine,
		feed:     feed,
		database: database,
		cfg:      cfg,
	}
}

// Run starts the TUI (blocks until quit)
func (d *Dashboard) Run() error {
	d.buildUI()
	go d.refreshLoop()
	return d.app.Run()
}

func (d *Dashboard) buildUI() {
	// ── Header ──────────────────────────────────────────────────────────────
	d.headerBox = tview.NewTextView().
		SetDynamicColors(true).
		SetTextAlign(tview.AlignCenter)
	d.headerBox.SetBorder(false)

	// ── Portfolio stats ──────────────────────────────────────────────────────
	d.portfolioBox = tview.NewTextView().
		SetDynamicColors(true)
	d.portfolioBox.SetBorder(true).SetTitle(" 💼 Portfolio ")

	// ── CEX prices ───────────────────────────────────────────────────────────
	d.pricesBox = tview.NewTextView().
		SetDynamicColors(true)
	d.pricesBox.SetBorder(true).SetTitle(" 📈 CEX Prices ")

	// ── Open positions ───────────────────────────────────────────────────────
	d.positionsBox = tview.NewTable().
		SetBorders(false).
		SetSelectable(false, false)
	d.positionsBox.SetBorder(true).SetTitle(" 🔓 Open Positions ")

	// ── Recent trades ────────────────────────────────────────────────────────
	d.tradesBox = tview.NewTable().
		SetBorders(false).
		SetSelectable(false, false)
	d.tradesBox.SetBorder(true).SetTitle(" 📋 Last 10 Trades ")

	// ── Status bar ───────────────────────────────────────────────────────────
	d.statusBox = tview.NewTextView().
		SetDynamicColors(true)

	// ── Log ──────────────────────────────────────────────────────────────────
	d.logBox = tview.NewTextView().
		SetDynamicColors(true).
		SetScrollable(true).
		SetMaxLines(200)
	d.logBox.SetBorder(true).SetTitle(" 📝 Activity Log ")

	// ── Layout ───────────────────────────────────────────────────────────────
	topLeft := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(d.portfolioBox, 0, 1, false).
		AddItem(d.pricesBox, 6, 0, false)

	topRight := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(d.positionsBox, 0, 1, false)

	topRow := tview.NewFlex().
		AddItem(topLeft, 0, 1, false).
		AddItem(topRight, 0, 1, false)

	main := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(d.headerBox, 3, 0, false).
		AddItem(topRow, 0, 2, false).
		AddItem(d.tradesBox, 16, 0, false).
		AddItem(d.logBox, 10, 0, false).
		AddItem(d.statusBox, 1, 0, false)

	d.app.SetRoot(main, true).EnableMouse(false)

	d.app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape || event.Rune() == 'q' {
			d.app.Stop()
		}
		return event
	})
}

func (d *Dashboard) refreshLoop() {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		d.app.QueueUpdateDraw(d.refresh)
	}
}

func (d *Dashboard) refresh() {
	port := d.engine.Portfolio()
	ks := d.engine.KillSwitch()

	d.renderHeader(port, ks)
	d.renderPortfolio(port)
	d.renderPrices()
	d.renderPositions(port)
	d.renderTrades()
	d.renderStatus(port, ks)
}

func (d *Dashboard) renderHeader(port models.Portfolio, ks models.KillSwitch) {
	mode := "[green]● PAPER TRADING[white]"
	if !d.cfg.PaperTrading {
		mode = "[red]● LIVE TRADING[white]"
	}
	if ks.Triggered {
		mode = "[red::b]🚨 KILL SWITCH ACTIVE[white]"
	}

	d.headerBox.SetText(fmt.Sprintf(
		"[yellow::b]  PolyBot — Latency Arbitrage[white]   %s   [grey]%s[white]",
		mode, time.Now().Format("15:04:05"),
	))
}

func (d *Dashboard) renderPortfolio(port models.Portfolio) {
	pnlColor := "[green]"
	if port.TotalPnL < 0 {
		pnlColor = "[red]"
	}
	dailyColor := "[green]"
	if port.DailyPnL < 0 {
		dailyColor = "[red]"
	}
	ddColor := "[white]"
	if port.DrawdownPct > 0.10 {
		ddColor = "[red]"
	} else if port.DrawdownPct > 0.05 {
		ddColor = "[yellow]"
	}

	text := fmt.Sprintf(
		"  [white]Total Value:   [cyan]$%s[white]\n"+
			"  Available Cash:[cyan]$%s[white]\n"+
			"  Total P&L:     %s%s[white]\n"+
			"  Daily P&L:     %s%s[white]\n"+
			"  Win Rate:      [cyan]%.1f%%[white]  (%d/%d)\n"+
			"  Drawdown:      %s%.2f%%[white]\n"+
			"  Open Positions:[cyan]%d[white]",
		commify(port.TotalValue),
		commify(port.AvailableCash),
		pnlColor, fmtPnL(port.TotalPnL),
		dailyColor, fmtPnL(port.DailyPnL),
		port.WinRate*100, port.WinningTrades, port.TotalTrades,
		ddColor, port.DrawdownPct*100,
		len(port.OpenPositions),
	)
	d.portfolioBox.SetText(text)
}

func (d *Dashboard) renderPrices() {
	var sb strings.Builder
	for _, sym := range []string{"BTCUSDT", "ETHUSDT"} {
		price, ok := d.feed.GetPrice(sym)
		if !ok {
			fmt.Fprintf(&sb, "  [grey]%s — awaiting data[white]\n", sym)
			continue
		}
		label := sym[:3]
		c5color := priceColor(price.Change5m)
		c15color := priceColor(price.Change15m)
		fmt.Fprintf(&sb, "  [white]%s $%s  5m:%s%+.2f%%[white]  15m:%s%+.2f%%[white]\n",
			label, commify(price.Price), c5color, price.Change5m, c15color, price.Change15m)
	}
	d.pricesBox.SetText(sb.String())
}

func (d *Dashboard) renderPositions(port models.Portfolio) {
	t := d.positionsBox
	t.Clear()

	headers := []string{"#", "Market", "Dir", "Entry", "Size", "Status", "Opened"}
	for i, h := range headers {
		t.SetCell(0, i, tview.NewTableCell(h).
			SetTextColor(tcell.ColorYellow).
			SetAlign(tview.AlignLeft).
			SetExpansion(1))
	}

	if len(port.OpenPositions) == 0 {
		t.SetCell(1, 0, tview.NewTableCell("  (none)").SetTextColor(tcell.ColorGray))
		return
	}

	for i, p := range port.OpenPositions {
		row := i + 1
		color := tcell.ColorGreen
		if p.Direction == "SELL" {
			color = tcell.ColorRed
		}
		t.SetCell(row, 0, cell(fmt.Sprintf("%d", p.ID), tcell.ColorWhite))
		t.SetCell(row, 1, cell(p.MarketID, tcell.ColorWhite))
		t.SetCell(row, 2, cell(p.Direction, color))
		t.SetCell(row, 3, cell(fmt.Sprintf("%.4f", p.EntryPrice), tcell.ColorWhite))
		t.SetCell(row, 4, cell(fmt.Sprintf("$%.2f", p.Size), tcell.ColorWhite))
		t.SetCell(row, 5, cell(p.Status, tcell.ColorYellow))
		t.SetCell(row, 6, cell(p.OpenedAt.Format("15:04:05"), tcell.ColorGray))
	}
}

func (d *Dashboard) renderTrades() {
	trades, err := d.database.RecentTrades(10)
	if err != nil {
		return
	}

	t := d.tradesBox
	t.Clear()

	headers := []string{"#", "Market", "Dir", "Entry", "Exit", "Size", "P&L", "Edge%", "Status", "Time"}
	for i, h := range headers {
		t.SetCell(0, i, tview.NewTableCell(h).
			SetTextColor(tcell.ColorYellow).
			SetExpansion(1))
	}

	for i, tr := range trades {
		row := i + 1
		dirColor := tcell.ColorGreen
		if tr.Direction == "SELL" {
			dirColor = tcell.ColorRed
		}
		pnlColor := tcell.ColorGreen
		if tr.PnL < 0 {
			pnlColor = tcell.ColorRed
		}
		exitStr := "-"
		if tr.ExitPrice > 0 {
			exitStr = fmt.Sprintf("%.4f", tr.ExitPrice)
		}

		t.SetCell(row, 0, cell(fmt.Sprintf("%d", tr.ID), tcell.ColorGray))
		t.SetCell(row, 1, cell(shortMarket(tr.MarketID), tcell.ColorWhite))
		t.SetCell(row, 2, cell(tr.Direction, dirColor))
		t.SetCell(row, 3, cell(fmt.Sprintf("%.4f", tr.EntryPrice), tcell.ColorWhite))
		t.SetCell(row, 4, cell(exitStr, tcell.ColorWhite))
		t.SetCell(row, 5, cell(fmt.Sprintf("$%.0f", tr.Size), tcell.ColorWhite))
		t.SetCell(row, 6, cell(fmtPnL(tr.PnL), pnlColor))
		t.SetCell(row, 7, cell(fmt.Sprintf("%.1f", tr.Edge*100), tcell.ColorWhite))
		t.SetCell(row, 8, cell(tr.Status, tcell.ColorYellow))
		t.SetCell(row, 9, cell(tr.OpenedAt.Format("15:04"), tcell.ColorGray))
	}
}

func (d *Dashboard) renderStatus(port models.Portfolio, ks models.KillSwitch) {
	if ks.Triggered {
		d.statusBox.SetText(fmt.Sprintf("[red::b] 🚨 KILL SWITCH: %s[white]", ks.Reason))
		return
	}
	d.statusBox.SetText(" [grey]Press Q to quit[white]  •  " +
		"[grey]Refreshing every 500ms[white]  •  " +
		fmt.Sprintf("[grey]Uptime: %s[white]", fmtDuration(time.Since(time.Now()))))
}

// Log appends a line to the activity log
func (d *Dashboard) Log(line string) {
	d.app.QueueUpdateDraw(func() {
		fmt.Fprintf(d.logBox, "[grey]%s[white]  %s\n",
			time.Now().Format("15:04:05"), line)
	})
}

// ── helpers ──────────────────────────────────────────────────────────────────

func cell(text string, color tcell.Color) *tview.TableCell {
	return tview.NewTableCell(text).SetTextColor(color).SetExpansion(1)
}

func priceColor(pct float64) string {
	if pct > 0 {
		return "[green]"
	}
	if pct < 0 {
		return "[red]"
	}
	return "[white]"
}

func fmtPnL(v float64) string {
	if v >= 0 {
		return fmt.Sprintf("+$%.2f", v)
	}
	return fmt.Sprintf("-$%.2f", math.Abs(v))
}

func commify(v float64) string {
	if v >= 1_000_000 {
		return fmt.Sprintf("%.2fM", v/1_000_000)
	}
	if v >= 1_000 {
		return fmt.Sprintf("%,.2f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

func shortMarket(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func fmtDuration(d time.Duration) string {
	d = d.Abs()
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}
