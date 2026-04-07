package polymarket

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/polybot/pkg/models"
)

const (
	clobBase       = "https://clob.polymarket.com"
	pollInterval   = 3 * time.Second
	httpTimeout    = 10 * time.Second
)

var (
	btcRe = regexp.MustCompile(`(?i)\b(btc|bitcoin)\b`)
	ethRe = regexp.MustCompile(`(?i)\b(eth|ethereum)\b`)
)

// Well-known Polymarket condition IDs for BTC/ETH 5m and 15m up/down markets.
// In production these would be fetched dynamically via the /markets endpoint.
var defaultMarkets = []models.Market{
	{ConditionID: "btc-5min-up",   TokenID: "btc5u",  Question: "BTC up in next 5 min?",  Symbol: "BTC-5MIN-UP",   Outcome: "UP",   Interval: "5MIN",  Asset: "BTC", Active: true},
	{ConditionID: "btc-5min-down", TokenID: "btc5d",  Question: "BTC down in next 5 min?", Symbol: "BTC-5MIN-DOWN", Outcome: "DOWN", Interval: "5MIN",  Asset: "BTC", Active: true},
	{ConditionID: "btc-15min-up",  TokenID: "btc15u", Question: "BTC up in next 15 min?", Symbol: "BTC-15MIN-UP",  Outcome: "UP",   Interval: "15MIN", Asset: "BTC", Active: true},
	{ConditionID: "btc-15min-down",TokenID: "btc15d", Question: "BTC down in next 15 min?",Symbol: "BTC-15MIN-DOWN",Outcome: "DOWN", Interval: "15MIN", Asset: "BTC", Active: true},
	{ConditionID: "eth-5min-up",   TokenID: "eth5u",  Question: "ETH up in next 5 min?",  Symbol: "ETH-5MIN-UP",   Outcome: "UP",   Interval: "5MIN",  Asset: "ETH", Active: true},
	{ConditionID: "eth-5min-down", TokenID: "eth5d",  Question: "ETH down in next 5 min?", Symbol: "ETH-5MIN-DOWN", Outcome: "DOWN", Interval: "5MIN",  Asset: "ETH", Active: true},
	{ConditionID: "eth-15min-up",  TokenID: "eth15u", Question: "ETH up in next 15 min?", Symbol: "ETH-15MIN-UP",  Outcome: "UP",   Interval: "15MIN", Asset: "ETH", Active: true},
	{ConditionID: "eth-15min-down",TokenID: "eth15d", Question: "ETH down in next 15 min?",Symbol: "ETH-15MIN-DOWN",Outcome: "DOWN", Interval: "15MIN", Asset: "ETH", Active: true},
}

// rawOrderBook is the CLOB API response shape
type rawOrderBook struct {
	Market string `json:"market"`
	Bids   []struct {
		Price string `json:"price"`
		Size  string `json:"size"`
	} `json:"bids"`
	Asks []struct {
		Price string `json:"price"`
		Size  string `json:"size"`
	} `json:"asks"`
}

// Client polls Polymarket CLOB for order books
type Client struct {
	mu       sync.RWMutex
	books    map[string]*models.OrderBook // keyed by ConditionID
	markets  []models.Market
	updates  chan *models.OrderBook
	http     *http.Client
	cfg      *models.Config
}

// NewClient creates a CLOB client.
func NewClient(cfg *models.Config) *Client {
	return &Client{
		books:   make(map[string]*models.OrderBook),
		markets: defaultMarkets,
		updates: make(chan *models.OrderBook, 64),
		http: &http.Client{
			Timeout: httpTimeout,
		},
		cfg: cfg,
	}
}

// Start begins polling the CLOB API and feeds parsed order books to Updates()
func (c *Client) Start(ctx context.Context) error {
	c.refreshMarkets(ctx)
	log.Printf("[polymarket] starting CLOB poller for %d markets", len(c.markets))
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	// Initial fetch
	c.fetchAll(ctx)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			c.fetchAll(ctx)
		}
	}
}

func (c *Client) fetchAll(ctx context.Context) {
	for _, m := range c.markets {
		if !m.Active {
			continue
		}
		book, err := c.fetchOrderBook(ctx, m.TokenID)
		if err != nil {
			log.Printf("[polymarket] fetch error for %s: %v", m.Symbol, err)
			continue
		}
		book.MarketID = m.ConditionID

		c.mu.Lock()
		c.books[m.ConditionID] = book
		c.mu.Unlock()

		select {
		case c.updates <- book:
		default:
		}
	}
}

func (c *Client) fetchOrderBook(ctx context.Context, tokenID string) (*models.OrderBook, error) {
	url := fmt.Sprintf("%s/book?token_id=%s", clobBase, tokenID)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http get: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("http %d: %s", resp.StatusCode, body)
	}

	var raw rawOrderBook
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}

	return parseOrderBook(raw), nil
}

func parseOrderBook(raw rawOrderBook) *models.OrderBook {
	book := &models.OrderBook{
		UpdatedAt: time.Now(),
	}
	for _, b := range raw.Bids {
		book.Bids = append(book.Bids, models.PriceLevel{
			Price: parseF(b.Price),
			Size:  parseF(b.Size),
		})
	}
	for _, a := range raw.Asks {
		book.Asks = append(book.Asks, models.PriceLevel{
			Price: parseF(a.Price),
			Size:  parseF(a.Size),
		})
	}
	// Mid price from best bid / ask
	if len(book.Bids) > 0 && len(book.Asks) > 0 {
		book.MidPrice = (book.Bids[0].Price + book.Asks[0].Price) / 2
	} else if len(book.Bids) > 0 {
		book.MidPrice = book.Bids[0].Price
	} else if len(book.Asks) > 0 {
		book.MidPrice = book.Asks[0].Price
	}
	return book
}

// GetBook returns the latest order book for a condition ID (thread-safe)
func (c *Client) GetBook(conditionID string) (*models.OrderBook, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	b, ok := c.books[conditionID]
	if !ok {
		return nil, false
	}
	cp := *b
	return &cp, true
}

// Markets returns all tracked markets
func (c *Client) Markets() []models.Market {
	return c.markets
}

// Updates returns the channel of order book updates
func (c *Client) Updates() <-chan *models.OrderBook {
	return c.updates
}

// PlaceOrder submits a CLOB order (or logs in paper mode)
func (c *Client) PlaceOrder(ctx context.Context, market models.Market, side string, price, size float64, paper bool) error {
	if paper {
		log.Printf("[polymarket][PAPER] %s %s @ %.4f x %.2f on %s", side, market.Symbol, price, size, market.ConditionID)
		return nil
	}

	// If we do not hold conditional shares, SELL market orders fail with
	// insufficient balance. Translate SELL into BUY on the opposite outcome.
	if strings.EqualFold(side, "SELL") {
		if opp, ok := c.oppositeOutcomeMarket(market); ok {
			log.Printf("[polymarket][LIVE] translating SELL %s into BUY %s", market.Symbol, opp.Symbol)
			return c.placeLiveOrderViaNode(ctx, opp, "BUY", 1.0-price, size)
		}
		return fmt.Errorf("cannot translate SELL for %s: opposite outcome token not found", market.Symbol)
	}

	return c.placeLiveOrderViaNode(ctx, market, side, price, size)
}

func (c *Client) oppositeOutcomeMarket(m models.Market) (models.Market, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, x := range c.markets {
		if x.ConditionID != m.ConditionID || x.TokenID == m.TokenID {
			continue
		}
		return x, true
	}
	return models.Market{}, false
}

type gammaMarket struct {
	ConditionID  string `json:"conditionId"`
	Slug         string `json:"slug"`
	Question     string `json:"question"`
	ClobTokenIDs string `json:"clobTokenIds"`
	Outcomes     string `json:"outcomes"`
	LiquidityNum float64 `json:"liquidityNum"`
	Active       bool   `json:"active"`
	Closed       bool   `json:"closed"`
}

func (c *Client) refreshMarkets(ctx context.Context) {
	url := c.cfg.GammaMarketsURL
	if url == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"?active=true&closed=false&limit=1000", nil)
	if err != nil {
		return
	}
	resp, err := c.http.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return
	}
	defer resp.Body.Close()

	var gm []gammaMarket
	if err := json.NewDecoder(resp.Body).Decode(&gm); err != nil {
		return
	}

	sort.Slice(gm, func(i, j int) bool {
		return gm[i].LiquidityNum > gm[j].LiquidityNum
	})

	var discovered []models.Market
	for _, m := range gm {
		if !m.Active || m.Closed {
			continue
		}
		if c.cfg.TargetEventSlug != "" && m.Slug != c.cfg.TargetEventSlug {
			continue
		}
		tokenIDs, outcomes := parseGammaArrays(m.ClobTokenIDs, m.Outcomes)
		if len(tokenIDs) != 2 || len(outcomes) != 2 {
			continue
		}
		// General mode: only YES/NO markets map cleanly to UP/DOWN style logic.
		if !isYesNo(outcomes) {
			continue
		}
		asset, interval, ok := inferAssetInterval(m.Question)
		if !ok {
			continue
		}
		for i, tokenID := range tokenIDs {
			outcome := inferOutcome(m.Question, outcomes[i])
			symbol := fmt.Sprintf("%s-%s-%s", asset, interval, strings.ToUpper(outcomes[i]))
			discovered = append(discovered, models.Market{
				ConditionID: m.ConditionID,
				TokenID:     tokenID,
				Question:    m.Question,
				Symbol:      symbol,
				Outcome:     outcome,
				Interval:    interval,
				Asset:       asset,
				Active:      true,
			})
		}
		// Keep a compact set of high-liquidity markets.
		if c.cfg.TargetEventSlug == "" && len(discovered) >= 40 {
			break
		}
	}
	if len(discovered) > 0 {
		c.markets = discovered
		log.Printf("[polymarket] discovered %d active markets from gamma", len(discovered))
	}
}

func parseGammaArrays(tokenIDsRaw, outcomesRaw string) ([]string, []string) {
	var tokenIDs []string
	var outcomes []string
	_ = json.Unmarshal([]byte(tokenIDsRaw), &tokenIDs)
	_ = json.Unmarshal([]byte(outcomesRaw), &outcomes)
	return tokenIDs, outcomes
}

func inferAssetInterval(question string) (asset, interval string, ok bool) {
	q := strings.ToLower(question)
	switch {
	case btcRe.MatchString(q):
		asset = "BTC"
	case ethRe.MatchString(q):
		asset = "ETH"
	default:
		return "", "", false
	}
	switch {
	case strings.Contains(q, "5 min"):
		interval = "5MIN"
	case strings.Contains(q, "15 min"):
		interval = "15MIN"
	default:
		// Fallback so active BTC/ETH markets can still be evaluated.
		interval = "5MIN"
	}
	return asset, interval, true
}

func isYesNo(outcomes []string) bool {
	if len(outcomes) != 2 {
		return false
	}
	a := strings.ToLower(strings.TrimSpace(outcomes[0]))
	b := strings.ToLower(strings.TrimSpace(outcomes[1]))
	return (a == "yes" && b == "no") || (a == "no" && b == "yes")
}

func inferOutcome(question, outcome string) string {
	q := strings.ToLower(question)
	o := strings.ToLower(outcome)
	if strings.Contains(q, "down") || strings.Contains(q, "lower") || strings.Contains(q, "below") {
		if o == "yes" {
			return "DOWN"
		}
		return "UP"
	}
	if o == "yes" {
		return "UP"
	}
	return "DOWN"
}

func (c *Client) placeLiveOrderViaNode(ctx context.Context, market models.Market, side string, price, sizeUSD float64) error {
	if c.cfg.PolymarketPrivateKey == "" || c.cfg.PolymarketPassphrase == "" || c.cfg.PolymarketFunder == "" || c.cfg.PolymarketAPIKey == "" || c.cfg.PolymarketAPISecret == "" {
		return fmt.Errorf("missing required polymarket live credentials")
	}

	payload := map[string]any{
		"host":           c.cfg.PolymarketHost,
		"chain_id":       c.cfg.PolymarketChainID,
		"private_key":    c.cfg.PolymarketPrivateKey,
		"api_key":        c.cfg.PolymarketAPIKey,
		"api_secret":     c.cfg.PolymarketAPISecret,
		"api_passphrase": c.cfg.PolymarketPassphrase,
		"signature_type": c.cfg.PolymarketSignatureType,
		"funder":         c.cfg.PolymarketFunder,
		"token_id":       market.TokenID,
		"side":           strings.ToUpper(side),
		"price":          price,
		"size_usd":       sizeUSD,
	}
	b, _ := json.Marshal(payload)
	script := filepath.Join("scripts", "polymarket_order.mjs")
	cmd := exec.CommandContext(ctx, "node", script, string(b))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("node order submit failed: %w: %s", err, string(out))
	}
	log.Printf("[polymarket][LIVE] order response: %s", string(out))
	return nil
}

func parseF(s string) float64 {
	var f float64
	fmt.Sscanf(s, "%f", &f)
	return f
}
