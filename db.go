package db

import (
	"database/sql"
	"fmt"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/polybot/pkg/models"
)

// DB wraps the SQLite connection with domain methods
type DB struct {
	conn *sql.DB
}

// Open initialises (or reopens) the SQLite database and runs migrations
func Open(path string) (*DB, error) {
	conn, err := sql.Open("sqlite3", path+"?_journal_mode=WAL&_foreign_keys=on")
	if err != nil {
		return nil, fmt.Errorf("opening db: %w", err)
	}

	if err := conn.Ping(); err != nil {
		return nil, fmt.Errorf("pinging db: %w", err)
	}

	d := &DB{conn: conn}
	if err := d.migrate(); err != nil {
		return nil, fmt.Errorf("migrating db: %w", err)
	}
	return d, nil
}

func (d *DB) migrate() error {
	const schema = `
	CREATE TABLE IF NOT EXISTS trades (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		market_id   TEXT    NOT NULL,
		question    TEXT    NOT NULL,
		direction   TEXT    NOT NULL,
		entry_price REAL    NOT NULL,
		exit_price  REAL,
		size        REAL    NOT NULL,
		pnl         REAL    DEFAULT 0,
		status      TEXT    NOT NULL,
		edge        REAL    NOT NULL,
		confidence  REAL    NOT NULL,
		opened_at   DATETIME NOT NULL,
		closed_at   DATETIME
	);

	CREATE TABLE IF NOT EXISTS signals (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		market_id    TEXT    NOT NULL,
		poly_odds    REAL    NOT NULL,
		implied_odds REAL    NOT NULL,
		edge         REAL    NOT NULL,
		confidence   REAL    NOT NULL,
		direction    TEXT    NOT NULL,
		acted_on     INTEGER DEFAULT 0,
		detected_at  DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS snapshots (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		total_value  REAL    NOT NULL,
		daily_pnl    REAL    NOT NULL,
		total_pnl    REAL    NOT NULL,
		win_rate     REAL    NOT NULL,
		drawdown_pct REAL    NOT NULL,
		recorded_at  DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_trades_status    ON trades(status);
	CREATE INDEX IF NOT EXISTS idx_trades_opened_at ON trades(opened_at);
	CREATE INDEX IF NOT EXISTS idx_signals_detected ON signals(detected_at);
	`
	_, err := d.conn.Exec(schema)
	return err
}

// InsertTrade stores a new trade record and returns its ID
func (d *DB) InsertTrade(t *models.Trade) (int64, error) {
	const q = `
	INSERT INTO trades (market_id, question, direction, entry_price, size, pnl, status, edge, confidence, opened_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`
	res, err := d.conn.Exec(q,
		t.MarketID, t.Question, t.Direction,
		t.EntryPrice, t.Size, t.PnL, t.Status,
		t.Edge, t.Confidence, t.OpenedAt,
	)
	if err != nil {
		return 0, fmt.Errorf("inserting trade: %w", err)
	}
	return res.LastInsertId()
}

// CloseTrade updates exit price, PnL, and status for a completed trade
func (d *DB) CloseTrade(id int64, exitPrice, pnl float64, closedAt time.Time) error {
	const q = `
	UPDATE trades SET exit_price=?, pnl=?, status='CLOSED', closed_at=? WHERE id=?
	`
	if _, err := d.conn.Exec(q, exitPrice, pnl, closedAt, id); err != nil {
		return fmt.Errorf("closing trade %d: %w", id, err)
	}
	return nil
}

// RecentTrades fetches the last n trades ordered newest-first
func (d *DB) RecentTrades(n int) ([]*models.Trade, error) {
	const q = `
	SELECT id, market_id, question, direction, entry_price,
	       COALESCE(exit_price,0), size, pnl, status, edge, confidence, opened_at, closed_at
	FROM trades ORDER BY opened_at DESC LIMIT ?
	`
	rows, err := d.conn.Query(q, n)
	if err != nil {
		return nil, fmt.Errorf("querying recent trades: %w", err)
	}
	defer rows.Close()

	var trades []*models.Trade
	for rows.Next() {
		t := &models.Trade{}
		var closedAt sql.NullTime
		if err := rows.Scan(
			&t.ID, &t.MarketID, &t.Question, &t.Direction,
			&t.EntryPrice, &t.ExitPrice, &t.Size, &t.PnL,
			&t.Status, &t.Edge, &t.Confidence, &t.OpenedAt, &closedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning trade row: %w", err)
		}
		if closedAt.Valid {
			t.ClosedAt = &closedAt.Time
		}
		trades = append(trades, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating trade rows: %w", err)
	}
	return trades, nil
}

// OpenTrades returns all trades with status OPEN or PAPER
func (d *DB) OpenTrades() ([]*models.Trade, error) {
	const q = `
	SELECT id, market_id, question, direction, entry_price,
	       COALESCE(exit_price,0), size, pnl, status, edge, confidence, opened_at, closed_at
	FROM trades WHERE status IN ('OPEN','PAPER') ORDER BY opened_at DESC
	`
	rows, err := d.conn.Query(q)
	if err != nil {
		return nil, fmt.Errorf("querying open trades: %w", err)
	}
	defer rows.Close()

	var trades []*models.Trade
	for rows.Next() {
		t := &models.Trade{}
		var closedAt sql.NullTime
		if err := rows.Scan(
			&t.ID, &t.MarketID, &t.Question, &t.Direction,
			&t.EntryPrice, &t.ExitPrice, &t.Size, &t.PnL,
			&t.Status, &t.Edge, &t.Confidence, &t.OpenedAt, &closedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning open trade: %w", err)
		}
		if closedAt.Valid {
			t.ClosedAt = &closedAt.Time
		}
		trades = append(trades, t)
	}
	return trades, rows.Err()
}

// InsertSignal logs a detected arbitrage signal
func (d *DB) InsertSignal(s *models.ArbitrageSignal, actedOn bool) error {
	const q = `
	INSERT INTO signals (market_id, poly_odds, implied_odds, edge, confidence, direction, acted_on, detected_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`
	acted := 0
	if actedOn {
		acted = 1
	}
	if _, err := d.conn.Exec(q,
		s.Market.ConditionID, s.PolyOdds, s.ImpliedOdds,
		s.Edge, s.Confidence, s.Direction, acted, s.DetectedAt,
	); err != nil {
		return fmt.Errorf("inserting signal: %w", err)
	}
	return nil
}

// SaveSnapshot persists a portfolio snapshot
func (d *DB) SaveSnapshot(p *models.Portfolio) error {
	const q = `
	INSERT INTO snapshots (total_value, daily_pnl, total_pnl, win_rate, drawdown_pct, recorded_at)
	VALUES (?, ?, ?, ?, ?, ?)
	`
	if _, err := d.conn.Exec(q,
		p.TotalValue, p.DailyPnL, p.TotalPnL,
		p.WinRate, p.DrawdownPct, time.Now(),
	); err != nil {
		return fmt.Errorf("saving snapshot: %w", err)
	}
	return nil
}

// WinRate computes the historical win rate from closed trades
func (d *DB) WinRate() (float64, int, int, error) {
	const q = `SELECT COUNT(*), SUM(CASE WHEN pnl > 0 THEN 1 ELSE 0 END) FROM trades WHERE status='CLOSED'`
	var total, wins int
	if err := d.conn.QueryRow(q).Scan(&total, &wins); err != nil {
		return 0, 0, 0, fmt.Errorf("computing win rate: %w", err)
	}
	if total == 0 {
		return 0, 0, 0, nil
	}
	return float64(wins) / float64(total), total, wins, nil
}

// Close shuts down the database connection
func (d *DB) Close() error {
	return d.conn.Close()
}
