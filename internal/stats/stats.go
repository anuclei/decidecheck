// Package stats holds the arithmetic every statement in a report rests on.
//
// Everything here is exact binomial arithmetic: no normal approximation and
// no resampling, so the same input always gives the same answer and a bound
// is never tighter than the data allow. The values are checked against SciPy
// (testdata/reference.json, written by scripts/reference.py) and the cut-off
// procedure is checked by simulation in the tests.
package stats

import (
	"math"
	"sort"
)

// BinomCDF is P(X <= k) for X ~ Binomial(n, p).
func BinomCDF(k, n int, p float64) float64 {
	switch {
	case n < 0 || math.IsNaN(p):
		return math.NaN()
	case k < 0:
		return 0
	case k >= n:
		return 1
	case p <= 0:
		return 1
	case p >= 1:
		return 0
	}
	// Sum the shorter tail: P(X <= k) = 1 - P(Y <= n-k-1) for Y ~ Bin(n, 1-p).
	if k+1 > n-k {
		return 1 - lowerTail(n-k-1, n, 1-p)
	}
	return lowerTail(k, n, p)
}

// lowerTail sums the probabilities of 0..k in log space, so a term that
// underflows a float64 on its own still counts where it matters.
func lowerTail(k, n int, p float64) float64 {
	lp, lq := math.Log(p), math.Log1p(-p)
	lgN, _ := math.Lgamma(float64(n) + 1)
	// Kahan summation: the terms span many orders of magnitude.
	var sum, comp float64
	for i := 0; i <= k; i++ {
		a, _ := math.Lgamma(float64(i) + 1)
		b, _ := math.Lgamma(float64(n-i) + 1)
		term := math.Exp(lgN - a - b + float64(i)*lp + float64(n-i)*lq)
		y := term - comp
		t := sum + y
		comp = (t - sum) - y
		sum = t
	}
	if sum > 1 {
		return 1
	}
	return sum
}

// UpperBound is the exact (Clopper-Pearson) one-sided upper bound on a rate:
// having seen k of n, the largest true rate the data do not rule out at the
// given level (0.95 = "95% sure the rate is at or below this").
func UpperBound(k, n int, level float64) float64 {
	if n <= 0 || k >= n {
		return 1
	}
	if k < 0 {
		k = 0
	}
	target := 1 - level
	lo, hi := float64(k)/float64(n), 1.0
	for i := 0; i < 200 && hi-lo > 1e-15; i++ {
		mid := (lo + hi) / 2
		if BinomCDF(k, n, mid) > target {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// LowerBound is the matching one-sided lower bound.
func LowerBound(k, n int, level float64) float64 {
	if n <= 0 || k <= 0 {
		return 0
	}
	if k > n {
		k = n
	}
	// P(X >= k | p) = 1 - level  <=>  P(X <= k-1 | p) = level.
	lo, hi := 0.0, float64(k)/float64(n)
	for i := 0; i < 200 && hi-lo > 1e-15; i++ {
		mid := (lo + hi) / 2
		if BinomCDF(k-1, n, mid) > level {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// Interval is the exact two-sided interval for a rate at the given
// confidence (0.95 puts 2.5% in each tail).
func Interval(k, n int, conf float64) (lo, hi float64) {
	tail := (1 + conf) / 2
	return LowerBound(k, n, tail), UpperBound(k, n, tail)
}

// McNemarExact is the exact two-sided test that two answerers are equally
// often right on the same rows. b counts rows only the first got right, c
// rows only the second did. Rows both got right or both got wrong say
// nothing about the difference and are not counted. 1 when b + c is 0.
func McNemarExact(b, c int) float64 {
	if b < 0 || c < 0 || b+c == 0 {
		return 1
	}
	lo := b
	if c < b {
		lo = c
	}
	p := 2 * BinomCDF(lo, b+c, 0.5)
	if b == c {
		// The two tails overlap at the centre; SciPy's exact test answers 1.
		return 1
	}
	if p > 1 {
		return 1
	}
	return p
}

// Grid is the fixed list of cut-offs every report examines. It is fixed in
// the code, never taken from the data: a list chosen after seeing the
// answers would break the guarantee. 0 means "accept every answer".
var Grid = []float64{0, 0.5, 0.6, 0.7, 0.8, 0.85, 0.9, 0.95, 0.98, 0.99}

// Item is one answered row: the probability the model gave its own answer
// (HasScore false when the provider reported none) and whether the answer
// matched the label.
type Item struct {
	Score    float64
	HasScore bool
	Correct  bool
}

// CutPoint is what the rows say about accepting answers at or above one
// cut-off.
type CutPoint struct {
	Threshold float64 `json:"cut_off"`
	Accepted  int     `json:"accepted"`
	Wrong     int     `json:"wrong"`
	// ErrorRate is Wrong / Accepted, 0 when nothing is accepted.
	ErrorRate float64 `json:"error_rate"`
	// PValue is the chance of seeing this few errors if the true error rate
	// among accepted answers were exactly the ceiling.
	PValue float64 `json:"p_value"`
	// Proven: the rows rule out an error rate above the ceiling here, at the
	// level the whole list of cut-offs is held to.
	Proven bool `json:"proven"`
	// Upper is the highest error rate the rows do not rule out at that level.
	Upper float64 `json:"error_rate_not_ruled_out"`
}

// CutOffs examines every cut-off of grid over the answered rows.
//
// The guarantee: if the rows are a fair sample of the cases to come, the
// chance that ANY cut-off marked Proven has a true error rate above maxErr
// is at most delta. It holds because each cut-off is tested with an exact
// binomial test at delta divided by the number of cut-offs (Bonferroni), and
// the list of cut-offs is fixed beforehand. Testing each at the full delta
// and keeping the best one does not hold: in simulation that certifies a
// cut-off it should not up to 17% of the time for a promised 5%.
//
// A row with no score is accepted only at cut-off 0.
func CutOffs(items []Item, maxErr, delta float64, grid []float64) []CutPoint {
	level := delta / float64(len(grid))
	out := make([]CutPoint, 0, len(grid))
	for _, t := range grid {
		cp := CutPoint{Threshold: t, PValue: 1, Upper: 1}
		for _, it := range items {
			if t > 0 && (!it.HasScore || it.Score < t) {
				continue
			}
			cp.Accepted++
			if !it.Correct {
				cp.Wrong++
			}
		}
		if cp.Accepted > 0 {
			cp.ErrorRate = float64(cp.Wrong) / float64(cp.Accepted)
			cp.PValue = BinomCDF(cp.Wrong, cp.Accepted, maxErr)
			cp.Proven = cp.PValue <= level
			cp.Upper = UpperBound(cp.Wrong, cp.Accepted, 1-level)
		}
		out = append(out, cp)
	}
	return out
}

// OneCutOff tests a single cut-off the user named before looking, at the
// full delta: with one question asked there is nothing to divide it by.
func OneCutOff(items []Item, threshold, maxErr, delta float64) CutPoint {
	cp := CutOffs(items, maxErr, delta, []float64{threshold})[0]
	return cp
}

// Best is the proven cut-off that accepts the most answers, or false.
func Best(points []CutPoint) (CutPoint, bool) {
	var best CutPoint
	found := false
	for _, p := range points {
		if p.Proven && (!found || p.Accepted > best.Accepted) {
			best, found = p, true
		}
	}
	return best, found
}

// ZeroErrorRows is the fewest accepted rows that can prove a ceiling at a
// per-test level, and only if none of them is wrong.
func ZeroErrorRows(maxErr, level float64) int {
	if maxErr <= 0 || maxErr >= 1 || level <= 0 || level >= 1 {
		return 0
	}
	n := int(math.Ceil(math.Log(level) / math.Log1p(-maxErr)))
	for n > 1 && BinomCDF(0, n-1, maxErr) <= level {
		n--
	}
	for BinomCDF(0, n, maxErr) > level {
		n++
	}
	return n
}

// RowsNeeded is the fewest accepted rows that prove the ceiling when the
// share of wrong answers among them is observed (rounded down to whole
// errors). False when observed is not below the ceiling: no number of rows
// proves a ceiling the model does not meet.
func RowsNeeded(maxErr, level, observed float64) (int, bool) {
	if observed >= maxErr || maxErr <= 0 || maxErr >= 1 {
		return 0, false
	}
	if observed < 0 {
		observed = 0
	}
	ok := func(n int) bool { return BinomCDF(int(math.Floor(observed*float64(n))), n, maxErr) <= level }
	// The condition is not monotone row by row (each extra allowed error is a
	// step), so find a bracket by doubling and then the first n from which it
	// holds for a full period of the step.
	hi := ZeroErrorRows(maxErr, level)
	const limit = 50_000_000
	for !ok(hi) {
		hi *= 2
		if hi > limit {
			return 0, false
		}
	}
	lo := sort.Search(hi, func(n int) bool { return n > 0 && ok(n) })
	for n := lo; n <= hi; n++ {
		if ok(n) {
			return n, true
		}
	}
	return hi, true
}

// LookLevel is the share of delta a result may use at its k-th look (k from
// 1) at a set of answers that grows between looks.
//
// Why it exists: a person who gets "unproven", labels more rows and checks
// again has two chances of a false "proven", and a third after that. If each
// look were held to the full delta, the chance that some look certifies a
// cut-off it should not would exceed delta (in simulation: about 10% over four
// looks for a promised 5%). The shares 0.8, 0.16, 0.032, ... sum to 1, so however many looks are taken, the chance that any of them is
// wrong stays at or under delta.
//
// The first look keeps four fifths because most people look once. Later
// looks cost little: the rows a stricter level needs grow with its logarithm,
// while the rows on hand have usually doubled.
func LookLevel(delta float64, look int) float64 {
	if look < 1 {
		look = 1
	}
	return delta * 0.8 * math.Pow(0.2, float64(look-1))
}
