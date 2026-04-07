# PolyBot — Polymarket Latency Arbitrage Bot

A Go bot that monitors BTC/ETH prediction markets on Polymarket and flags
pricing discrepancies when Polymarket odds lag Binance prices.

---

## Architecture

```
┌─────────────────────────────────────────────────────────────────┐
│                          cmd/polybot/main.go                    │
│              (CLI bootstrap, graceful shutdown, wiring)         │
└────────────┬────────────────────────────────────────────────────┘
             │
    ┌────────▼────────┐   ┌──────────────────┐   ┌─────────────┐
    │ internal/binance│   │internal/polymarket│   │internal/db  │
    │  Binance WS feed│   │  CLOB REST poller │   │  SQLite DAL │
    └────────┬────────┘   └────────┬─────────┘   └──────┬──────┘
             │                     │                     │
    ┌────────▼─────────────────────▼─────────────────────▼──────┐
    │              internal/arbitrage/engine.go                  │
    │  • Detects lag > 3pp                                       │
    │  • Filters: edge>5%, conf>85%, position<8% of portfolio    │
    │  • Half-Kelly sizing                                       │
    │  • Kill switch at 20% daily drawdown                       │
    └────────┬───────────────────────────────────────────────────┘
             │
    ┌────────▼────────┐   ┌──────────────────┐
    │internal/telegram│   │internal/dashboard │
    │  Trade alerts   │   │  TUI (tview)      │
    └─────────────────┘   └──────────────────┘
```

---

## Quick Start

### 1. Prerequisites
- Go 1.22+
- GCC / CGO (required by `go-sqlite3`)

```bash
# macOS
brew install go gcc

# Ubuntu
apt install golang gcc libsqlite3-dev
```

### 2. Install
```bash
git clone <repo>
cd polybot
go mod tidy
make build
```

### 3. Configure
```bash
# Generate default config
./polybot init-config

# Copy example and edit local secrets
cp config.json.example config.json
```

Set live credentials only in local `config.json`:
- `PolymarketPrivateKey`
- `PolymarketFunder`
- `PolymarketAPIKey`
- `PolymarketAPISecret`
- `PolymarketPassphrase`

`config.json` is intentionally gitignored; do not commit secrets.

### 4. Run (paper mode — safe default)
```bash
./polybot --config config.json
# or
make paper
```

### 5. Go live (requires ALL THREE flags)
```bash
./polybot --live1 --live2 --live3 --config config.json
# or
make live
```

---

## Configuration

| Key | Default | Description |
|---|---|---|
| `InitialCapital` | 10000 | Starting capital in USD |
| `MaxPositionPct` | 0.08 | Max 8% of portfolio per trade |
| `MinEdge` | 0.05 | Minimum 5% edge before trading |
| `MinConfidence` | 0.85 | Minimum 85% model confidence |
| `LagThreshold` | 0.03 | Flag when odds lag by ≥3pp |
| `KellyFraction` | 0.5 | Half-Kelly position sizing |
| `MaxDailyDrawdown` | 0.20 | Kill switch at 20% daily loss |
| `MinTradeUSD` | 1.0 | Skip trades smaller than this size |
| `FixedTradeUSD` | 1.0 | Fixed per-trade bet size (when > 0) |
| `MarketCooldownSec` | 30 | Per-market cooldown between executions |
| `PolymarketHost` | https://clob.polymarket.com | CLOB base URL |
| `GammaMarketsURL` | https://gamma-api.polymarket.com/markets | Market discovery endpoint |
| `TargetEventSlug` | "" | Optional single-event filter |
| `TelegramBotToken` | "" | Optional: Telegram bot token |
| `TelegramChatID` | "" | Optional: Telegram chat/channel ID |
| `DBPath` | polybot.db | SQLite database path |

---

## Safety Features

| Feature | Detail |
|---|---|
| **Paper trading default** | All trades simulated until 3 explicit `--live` flags passed |
| **Kill switch** | Halts all trading if daily drawdown exceeds 20% |
| **Position cap** | Hard limit: never exceed 8% portfolio in a single market |
| **Half-Kelly sizing** | Bet half the Kelly-optimal fraction to reduce variance |
| **Confidence filter** | Signal must score >85% confidence before acting |
| **Edge filter** | Minimum 5% pricing edge required |
| **Lag filter** | Only flags when Poly odds lag CEX by >3pp |
| **Min trade floor** | Skips tiny/zero size orders |
| **Per-market cooldown** | Prevents rapid repeat firing on same market |
| **SELL translation** | Converts SELL signals to BUY on opposite token when needed |

---

## Dashboard

```
  PolyBot — Latency Arbitrage   ● PAPER TRADING   14:32:07

 ╔═══════════════════╗  ╔════════════════════════════╗
 ║  💼 Portfolio     ║  ║  🔓 Open Positions         ║
 ║  Total: $10,250   ║  ║  # Market     Dir  Size    ║
 ║  Cash:  $9,100    ║  ║  1 BTC-5MIN-UP BUY  $412   ║
 ║  P&L:   +$250     ║  ╚════════════════════════════╝
 ║  WinRate: 64%     ║
 ╚═══════════════════╝

 ╔══════════════════════════════════════════════════════╗
 ║  📋 Last 10 Trades                                   ║
 ║  #  Market        Dir  Entry  Exit   P&L   Edge%    ║
 ║  12 BTC-5MIN-UP   BUY  0.430  0.510  +$33  8.2%    ║
 ║  11 ETH-15MIN-DN  SELL 0.520  0.460  +$24  6.1%    ║
 ╚══════════════════════════════════════════════════════╝

 Press Q to quit
```

---

## Database Schema

All trades, signals, and portfolio snapshots are logged to SQLite:

```sql
trades    — every trade (open/closed/paper)
signals   — every detected arbitrage signal (acted on or not)
snapshots — periodic portfolio snapshots (every 5 min)
```

---

## Extending

- **Live order execution**: update `scripts/polymarket_order.mjs` for your desired order type (FOK/FAK/GTC)
- **Market discovery**: refine filtering in `internal/polymarket/client.go` for your preferred symbols/events
- **Confidence model**: calibrate `kelly.ImpliedOddsFromMove()` against
  historical Polymarket resolve data

---

## Disclaimer

This software is for educational purposes. Prediction market trading
involves substantial risk. Always paper trade first and understand the
mechanics before risking real capital.
