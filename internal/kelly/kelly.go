package kelly

import "math"

// Kelly computes the full-Kelly fraction for a binary bet.
//
//   p    = estimated probability of winning
//   b    = net odds (payout per unit staked, e.g. 1.0 for even money)
//   frac = Kelly multiplier (0.5 = half-Kelly)
//
// Returns a fraction of bankroll to stake (clamped to [0, 1]).
func Kelly(p, b, frac float64) float64 {
	if b <= 0 || p <= 0 || p >= 1 {
		return 0
	}
	q := 1 - p
	// f* = (bp - q) / b
	full := (b*p - q) / b
	if full <= 0 {
		return 0
	}
	return math.Min(full*frac, 1.0)
}

// PositionSize converts a Kelly fraction into a dollar amount.
//
//   bankroll    = available capital in USD
//   kelly       = fraction returned by Kelly()
//   maxPct      = hard cap (e.g. 0.08 = 8% of portfolio)
//
// Returns the dollar size to stake.
func PositionSize(bankroll, kellyFraction, maxPct float64) float64 {
	size := bankroll * kellyFraction
	cap := bankroll * maxPct
	if size > cap {
		size = cap
	}
	return math.Max(size, 0)
}

// ImpliedOddsFromMove translates a % price move on a CEX into a
// probability that the direction resolves "correct" on Polymarket.
//
//   changePct = magnitude of move (e.g. 1.5 for +1.5%)
//   direction = "UP" or "DOWN"
//   interval  = "5MIN" or "15MIN"
//
// Uses a logistic mapping calibrated for short-duration crypto contracts.
// Real production usage should be calibrated against historical data.
func ImpliedOddsFromMove(changePct float64, direction, interval string) float64 {
	// Scale factor differs by interval — longer windows have lower sensitivity
	scale := 2.5
	if interval == "15MIN" {
		scale = 1.8
	}

	// For UP contracts: larger positive move → higher implied probability
	// For DOWN contracts: larger negative move → higher implied probability
	signedChange := changePct
	if direction == "DOWN" {
		signedChange = -changePct
	}

	// Logistic: P = 1 / (1 + e^(-k*x))
	k := scale
	prob := 1.0 / (1.0 + math.Exp(-k*signedChange/100.0*100.0))

	// Clamp to [0.01, 0.99]
	if prob < 0.01 {
		prob = 0.01
	}
	if prob > 0.99 {
		prob = 0.99
	}
	return prob
}

// Confidence estimates model confidence given edge and price move magnitude.
//   edge       = ImpliedOdds - PolyOdds (absolute)
//   movePct    = absolute % move on CEX
//   lagSeconds = how many seconds since the move started
func Confidence(edge, movePct, lagSeconds float64) float64 {
	if edge <= 0 {
		return 0
	}
	// Base confidence from edge magnitude
	base := math.Min(edge/0.20, 1.0) // full confidence at 20% edge

	// Boost for larger moves
	moveBoost := math.Min(movePct/5.0, 0.3) // up to 30% boost at 5% move

	// Decay with lag — signal fades as market catches up
	lagDecay := math.Exp(-lagSeconds / 30.0) // halves every ~21s

	conf := (base + moveBoost) * lagDecay
	if conf > 1.0 {
		conf = 1.0
	}
	return conf
}
