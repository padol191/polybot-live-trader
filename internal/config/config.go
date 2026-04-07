package config

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/polybot/pkg/models"
)

// DefaultConfig returns safe paper-trading defaults
func DefaultConfig() *models.Config {
	return &models.Config{
		InitialCapital:   10_000.0,
		MaxPositionPct:   0.08,
		MinEdge:          0.05,
		MinConfidence:    0.85,
		LagThreshold:     0.03,
		KellyFraction:    0.5,
		MaxDailyDrawdown: 0.20,
		MinTradeUSD:      1.0,
		FixedTradeUSD:    1.0,
		MarketCooldownSec: 30,
		PaperTrading:     true,
		LiveFlags:        0,
		PolymarketSignatureType: 2,
		PolymarketChainID: 137,
		PolymarketHost: "https://clob.polymarket.com",
		GammaMarketsURL: "https://gamma-api.polymarket.com/markets",
		DBPath:           "polybot.db",
	}
}

// Load reads config from a JSON file, falling back to defaults for missing fields
func Load(path string) (*models.Config, error) {
	cfg := DefaultConfig()

	if path == "" {
		return cfg, nil
	}

	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Printf("[config] No config file at %s, using defaults\n", path)
			return cfg, nil
		}
		return nil, fmt.Errorf("opening config: %w", err)
	}
	defer f.Close()

	if err := json.NewDecoder(f).Decode(cfg); err != nil {
		return nil, fmt.Errorf("parsing config JSON: %w", err)
	}

	// Enforce paper trading unless 3 live flags explicitly set
	if cfg.LiveFlags < 3 {
		cfg.PaperTrading = true
	}

	if err := validate(cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	return cfg, nil
}

func validate(cfg *models.Config) error {
	if cfg.InitialCapital <= 0 {
		return fmt.Errorf("initial_capital must be > 0")
	}
	if cfg.MaxPositionPct <= 0 || cfg.MaxPositionPct > 1 {
		return fmt.Errorf("max_position_pct must be between 0 and 1")
	}
	if cfg.MinEdge <= 0 || cfg.MinEdge > 1 {
		return fmt.Errorf("min_edge must be between 0 and 1")
	}
	if cfg.MinConfidence <= 0 || cfg.MinConfidence > 1 {
		return fmt.Errorf("min_confidence must be between 0 and 1")
	}
	if cfg.MaxDailyDrawdown <= 0 || cfg.MaxDailyDrawdown > 1 {
		return fmt.Errorf("max_daily_drawdown must be between 0 and 1")
	}
	if cfg.KellyFraction <= 0 || cfg.KellyFraction > 1 {
		return fmt.Errorf("kelly_fraction must be between 0 and 1")
	}
	return nil
}

// Save writes current config to JSON file
func Save(cfg *models.Config, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("creating config file: %w", err)
	}
	defer f.Close()

	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	return nil
}
