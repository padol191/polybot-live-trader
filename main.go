package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/polybot/internal/arbitrage"
	"github.com/polybot/internal/binance"
	"github.com/polybot/internal/config"
	"github.com/polybot/internal/dashboard"
	"github.com/polybot/internal/db"
	"github.com/polybot/internal/polymarket"
	"github.com/polybot/internal/telegram"
)

func main() {
	if err := rootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func rootCmd() *cobra.Command {
	var (
		cfgFile   string
		live1     bool
		live2     bool
		live3     bool
		noTUI     bool
	)

	cmd := &cobra.Command{
		Use:   "polybot",
		Short: "Polymarket latency arbitrage bot",
		Long: `PolyBot monitors BTC/ETH prediction markets on Polymarket and
flags pricing discrepancies when Polymarket odds lag Binance prices.

Paper trading is the default. To go live, all three flags must be set:
  --live1 --live2 --live3`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cfgFile, live1, live2, live3, noTUI)
		},
	}

	cmd.Flags().StringVarP(&cfgFile, "config", "c", "config.json", "Path to JSON config file")
	cmd.Flags().BoolVar(&live1, "live1", false, "Live flag 1/3 (all three required to disable paper mode)")
	cmd.Flags().BoolVar(&live2, "live2", false, "Live flag 2/3")
	cmd.Flags().BoolVar(&live3, "live3", false, "Live flag 3/3")
	cmd.Flags().BoolVar(&noTUI, "no-tui", false, "Disable terminal dashboard (log-only mode)")

	cmd.AddCommand(initConfigCmd())

	return cmd
}

func run(cfgFile string, live1, live2, live3, noTUI bool) error {
	// ── Config ────────────────────────────────────────────────────────────────
	cfg, err := config.Load(cfgFile)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	// Count live flags
	liveFlags := 0
	for _, f := range []bool{live1, live2, live3} {
		if f {
			liveFlags++
		}
	}
	if liveFlags == 3 {
		cfg.PaperTrading = false
		cfg.LiveFlags = 3
		log.Printf("[main] ⚠️  LIVE TRADING MODE ENABLED — all 3 flags set")
	} else {
		cfg.PaperTrading = true
		if liveFlags > 0 {
			log.Printf("[main] paper mode — need all 3 --live flags (%d/3 set)", liveFlags)
		} else {
			log.Printf("[main] paper trading mode (default)")
		}
	}

	// ── Context with graceful shutdown ────────────────────────────────────────
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		log.Printf("[main] received %s, shutting down...", sig)
		cancel()
	}()

	// ── Dependencies ──────────────────────────────────────────────────────────
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer func() {
		if err := database.Close(); err != nil {
			log.Printf("[main] db close error: %v", err)
		}
	}()
	log.Printf("[main] database opened: %s", cfg.DBPath)

	tgBot := telegram.New(cfg.TelegramBotToken, cfg.TelegramChatID)

	feed := binance.NewPriceFeed([]string{"BTCUSDT", "ETHUSDT"})

	polyClient := polymarket.NewClient(cfg.PolymarketAPIKey)

	engine := arbitrage.New(cfg, polyClient, feed, tgBot, database)

	// ── Startup message ───────────────────────────────────────────────────────
	mode := "📄 PAPER"
	if !cfg.PaperTrading {
		mode = "🔴 LIVE"
	}
	_ = tgBot.Sendf("🤖 PolyBot started\nMode: %s\nCapital: $%.2f\nMin Edge: %.0f%% | Max Position: %.0f%%",
		mode, cfg.InitialCapital, cfg.MinEdge*100, cfg.MaxPositionPct*100)

	// ── Launch goroutines ─────────────────────────────────────────────────────
	errCh := make(chan error, 4)

	// Binance WebSocket feed
	go func() {
		log.Printf("[main] starting Binance feed")
		if err := feed.Start(ctx, []string{"BTCUSDT", "ETHUSDT"}); err != nil {
			errCh <- fmt.Errorf("binance feed: %w", err)
		}
	}()

	// Polymarket CLOB poller
	go func() {
		log.Printf("[main] starting Polymarket CLOB poller")
		if err := polyClient.Start(ctx); err != nil {
			errCh <- fmt.Errorf("polymarket client: %w", err)
		}
	}()

	// Arbitrage engine
	go func() {
		log.Printf("[main] starting arbitrage engine")
		if err := engine.Run(ctx); err != nil && err != context.Canceled {
			errCh <- fmt.Errorf("engine: %w", err)
		}
	}()

	// Daily reset at midnight UTC
	go func() {
		for {
			now := time.Now().UTC()
			next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(next)):
				engine.ResetDayStart()
				log.Printf("[main] daily PnL reset")
			}
		}
	}()

	// ── TUI or log-only ───────────────────────────────────────────────────────
	if !noTUI {
		dash := dashboard.New(engine, feed, database, cfg)
		go func() {
			if err := dash.Run(); err != nil {
				errCh <- fmt.Errorf("dashboard: %w", err)
			}
			cancel() // quit dashboard → shutdown
		}()
	}

	// ── Wait for termination ──────────────────────────────────────────────────
	select {
	case <-ctx.Done():
		log.Printf("[main] context done, shutting down")
	case err := <-errCh:
		log.Printf("[main] fatal error: %v", err)
		cancel()
	}

	_ = tgBot.Send("🔴 PolyBot stopped")
	return nil
}

// initConfigCmd generates a default config file
func initConfigCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init-config",
		Short: "Write a default config.json",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := config.DefaultConfig()
			if err := config.Save(cfg, "config.json"); err != nil {
				return err
			}
			fmt.Println("✅ config.json written with defaults")
			fmt.Println("   Edit it to add your Telegram credentials and Polymarket API keys.")
			return nil
		},
	}
}
