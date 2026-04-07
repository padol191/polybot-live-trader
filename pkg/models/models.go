package models

import "time"

// Market represents a Polymarket prediction market
type Market struct {
	ConditionID string
	TokenID     string
	Question    string
	Symbol      string     // e.g. "BTC-5MIN-UP"
	Outcome     string     // "UP" or "DOWN"
	Interval    string     // "5MIN" or "15MIN"
	Asset       string     // "BTC" or "ETH"
	Active      bool
}

// OrderBook represents a simplified CLOB order book
type OrderBook struct {
	MarketID  string
	Bids      []PriceLevel
	Asks      []PriceLevel
	MidPrice  float64
	UpdatedAt time.Time
}

type PriceLevel struct {
	Price float64
	Size  float64
}

// CEXPrice represents real-time price data from Binance
type CEXPrice struct {
	Symbol    string  // "BTCUSDT" or "ETHUSDT"
	Price     float64
	Change5m  float64 // % change over 5 min
	Change15m float64 // % change over 15 min
	UpdatedAt time.Time
}

// ArbitrageSignal represents a detected pricing discrepancy
type ArbitrageSignal struct {
	Market        Market
	PolyOdds      float64 // e.g. 0.45 = 45%
	ImpliedOdds   float64 // derived from CEX move
	Edge          float64 // ImpliedOdds - PolyOdds
	Confidence    float64 // 0..1
	Direction     string  // "BUY" or "SELL"
	KellyFraction float64
	PositionSize  float64 // in USD
	DetectedAt    time.Time
}

// Trade represents a completed or paper trade
type Trade struct {
	ID           int64
	MarketID     string
	Question     string
	Direction    string
	EntryPrice   float64
	ExitPrice    float64
	Size         float64
	PnL          float64
	Status       string // "OPEN", "CLOSED", "PAPER"
	Edge         float64
	Confidence   float64
	OpenedAt     time.Time
	ClosedAt     *time.Time
}

// Portfolio tracks overall account state
type Portfolio struct {
	TotalValue     float64
	AvailableCash  float64
	OpenPositions  []*Trade
	DailyPnL       float64
	TotalPnL       float64
	WinRate        float64
	TotalTrades    int
	WinningTrades  int
	PeakValue      float64
	DrawdownPct    float64
	LastUpdated    time.Time
}

// Config holds all runtime configuration
type Config struct {
	// Trading params
	InitialCapital   float64
	MaxPositionPct   float64 // 0.08 = 8%
	MinEdge          float64 // 0.05 = 5%
	MinConfidence    float64 // 0.85
	LagThreshold     float64 // 0.03 = 3pp
	KellyFraction    float64 // 0.5 = half-Kelly
	MaxDailyDrawdown float64 // 0.20 = 20%
	MinTradeUSD      float64
	FixedTradeUSD    float64
	MarketCooldownSec int

	// Mode
	PaperTrading bool
	LiveFlags    int // must reach 3 to go live

	// API keys
	PolymarketAPIKey    string
	PolymarketAPISecret string
	PolymarketPassphrase string
	PolymarketPrivateKey string
	PolymarketFunder     string
	PolymarketSignatureType int
	PolymarketChainID    int
	PolymarketHost       string
	GammaMarketsURL      string
	TargetEventSlug      string
	TelegramBotToken    string
	TelegramChatID      string

	// DB
	DBPath string
}

// KillSwitch signals emergency halt
type KillSwitch struct {
	Triggered bool
	Reason    string
	TriggeredAt time.Time
}
