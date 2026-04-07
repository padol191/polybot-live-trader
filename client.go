package polymarket

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/polybot/pkg/models"
)

const (
	clobBase       = "https://clob.polymarket.com"
	pollInterval   = 3 * time.Second
	httpTimeout    = 10 * time.Second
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
	apiKey   string
}

// NewClient creates a CLOB client; pass empty apiKey for unauthenticated reads
func NewClient(apiKey string) *Client {
	return &Client{
		books:   make(map[string]*models.OrderBook),
		markets: defaultMarkets,
		updates: make(chan *models.OrderBook, 64),
		http: &http.Client{
			Timeout: httpTimeout,
		},
		apiKey: apiKey,
	}
}

// Start begins polling the CLOB API and feeds parsed order books to Updates()
func (c *Client) Start(ctx context.Context) error {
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
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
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

	// Real order submission would use POST /order with HMAC auth
	// Stubbed here — integrate Polymarket py_clob_client logic or REST signing
	log.Printf("[polymarket][LIVE] submitting %s %s @ %.4f x %.2f", side, market.Symbol, price, size)
	return fmt.Errorf("live order submission not yet implemented — enable and integrate signing library")
}

func parseF(s string) float64 {
	var f float64
	fmt.Sscanf(s, "%f", &f)
	return f
}
