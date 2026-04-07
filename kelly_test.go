package kelly_test

import (
	"math"
	"testing"

	"github.com/polybot/internal/kelly"
)

func TestKelly_EvenMoney(t *testing.T) {
	// p=0.6, b=1.0 (even money): full Kelly = 0.6 - 0.4 = 0.20
	f := kelly.Kelly(0.6, 1.0, 1.0)
	if math.Abs(f-0.20) > 0.001 {
		t.Errorf("expected 0.20 got %.4f", f)
	}
}

func TestKelly_HalfKelly(t *testing.T) {
	f := kelly.Kelly(0.6, 1.0, 0.5)
	if math.Abs(f-0.10) > 0.001 {
		t.Errorf("expected 0.10 got %.4f", f)
	}
}

func TestKelly_NegativeEdge(t *testing.T) {
	// p=0.4, b=1.0: negative edge → 0
	f := kelly.Kelly(0.4, 1.0, 0.5)
	if f != 0 {
		t.Errorf("expected 0 for negative edge, got %.4f", f)
	}
}

func TestPositionSize_Capped(t *testing.T) {
	// bankroll=10000, kelly=0.20, maxPct=0.08 → capped at 800
	size := kelly.PositionSize(10_000, 0.20, 0.08)
	if math.Abs(size-800) > 0.01 {
		t.Errorf("expected 800 got %.2f", size)
	}
}

func TestPositionSize_WithinCap(t *testing.T) {
	// bankroll=10000, kelly=0.05, maxPct=0.08 → 500 (under cap)
	size := kelly.PositionSize(10_000, 0.05, 0.08)
	if math.Abs(size-500) > 0.01 {
		t.Errorf("expected 500 got %.2f", size)
	}
}

func TestImpliedOdds_UpMove(t *testing.T) {
	// Large positive move → high probability for UP contract
	p := kelly.ImpliedOddsFromMove(3.0, "UP", "5MIN")
	if p < 0.7 {
		t.Errorf("expected >0.7 for 3%% up, got %.4f", p)
	}
}

func TestImpliedOdds_DownMove(t *testing.T) {
	// Positive move → low probability for DOWN contract
	p := kelly.ImpliedOddsFromMove(3.0, "DOWN", "5MIN")
	if p > 0.3 {
		t.Errorf("expected <0.3 for DOWN with 3%% up, got %.4f", p)
	}
}

func TestConfidence_DecaysWithLag(t *testing.T) {
	c0 := kelly.Confidence(0.10, 2.0, 0)
	c30 := kelly.Confidence(0.10, 2.0, 30)
	if c0 <= c30 {
		t.Errorf("confidence should decay with lag: c0=%.3f c30=%.3f", c0, c30)
	}
}
