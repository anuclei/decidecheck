package stats

import (
	_ "embed"
	"encoding/json"
	"math"
	"math/rand/v2"
	"testing"
)

//go:embed testdata/reference.json
var referenceJSON []byte

type reference struct {
	BinomCDF []struct {
		K, N int
		P    float64
		Want float64
	} `json:"binom_cdf"`
	Upper []struct {
		K, N  int
		Level float64
		Want  float64
	}
	Lower []struct {
		K, N  int
		Level float64
		Want  float64
	}
	McNemar []struct {
		B, C int
		Want float64
	}
}

func near(got, want, tol float64) bool {
	return math.Abs(got-want) <= tol*math.Max(1, math.Abs(want))
}

// Every value here was computed by SciPy, not by this package.
func TestAgainstSciPy(t *testing.T) {
	var ref reference
	if err := json.Unmarshal(referenceJSON, &ref); err != nil {
		t.Fatal(err)
	}
	if len(ref.BinomCDF) == 0 || len(ref.Upper) == 0 || len(ref.Lower) == 0 || len(ref.McNemar) == 0 {
		t.Fatal("reference file is empty: checking nothing is not passing")
	}
	for _, c := range ref.BinomCDF {
		if got := BinomCDF(c.K, c.N, c.P); !near(got, c.Want, 1e-9) {
			t.Errorf("BinomCDF(%d, %d, %g) = %.15g, SciPy %.15g", c.K, c.N, c.P, got, c.Want)
		}
	}
	for _, c := range ref.Upper {
		if got := UpperBound(c.K, c.N, c.Level); !near(got, c.Want, 1e-8) {
			t.Errorf("UpperBound(%d, %d, %g) = %.12g, SciPy %.12g", c.K, c.N, c.Level, got, c.Want)
		}
	}
	for _, c := range ref.Lower {
		if got := LowerBound(c.K, c.N, c.Level); !near(got, c.Want, 1e-8) {
			t.Errorf("LowerBound(%d, %d, %g) = %.12g, SciPy %.12g", c.K, c.N, c.Level, got, c.Want)
		}
	}
	for _, c := range ref.McNemar {
		if got := McNemarExact(c.B, c.C); !near(got, c.Want, 1e-9) {
			t.Errorf("McNemarExact(%d, %d) = %.12g, SciPy %.12g", c.B, c.C, got, c.Want)
		}
	}
}

func TestEdges(t *testing.T) {
	if got := BinomCDF(-1, 10, 0.5); got != 0 {
		t.Errorf("k below 0: %g", got)
	}
	if got := BinomCDF(10, 10, 0.5); got != 1 {
		t.Errorf("k = n: %g", got)
	}
	if got := BinomCDF(3, 10, 0); got != 1 {
		t.Errorf("p = 0: %g", got)
	}
	if got := BinomCDF(3, 10, 1); got != 0 {
		t.Errorf("p = 1: %g", got)
	}
	if got := UpperBound(0, 0, 0.95); got != 1 {
		t.Errorf("no rows must rule out nothing: %g", got)
	}
	if got := LowerBound(0, 50, 0.95); got != 0 {
		t.Errorf("no successes: %g", got)
	}
	lo, hi := Interval(181, 200, 0.95)
	if !(lo < 0.905 && 0.905 < hi) {
		t.Errorf("interval %g..%g does not contain the observed rate", lo, hi)
	}
}

// The numbers the README quotes.
func TestZeroErrorRows(t *testing.T) {
	for _, c := range []struct {
		maxErr, level float64
		want          int
	}{
		{0.05, 0.05, 59}, {0.05, 0.005, 104}, {0.02, 0.05, 149}, {0.01, 0.05, 299}, {0.10, 0.005, 51},
	} {
		got := ZeroErrorRows(c.maxErr, c.level)
		if got != c.want {
			t.Errorf("ZeroErrorRows(%g, %g) = %d, want %d", c.maxErr, c.level, got, c.want)
		}
		if BinomCDF(0, got, c.maxErr) > c.level || BinomCDF(0, got-1, c.maxErr) <= c.level {
			t.Errorf("ZeroErrorRows(%g, %g) = %d is not the smallest that works", c.maxErr, c.level, got)
		}
	}
}

func TestRowsNeeded(t *testing.T) {
	n, ok := RowsNeeded(0.05, 0.005, 0.02)
	if !ok {
		t.Fatal("2% observed under a 5% ceiling must be provable")
	}
	if BinomCDF(int(0.02*float64(n)), n, 0.05) > 0.005 {
		t.Errorf("%d rows do not prove it", n)
	}
	if n < 104 {
		t.Errorf("%d rows is below what zero errors needs", n)
	}
	if _, ok := RowsNeeded(0.05, 0.005, 0.05); ok {
		t.Error("an observed rate at the ceiling can never be proven under it")
	}
	if _, ok := RowsNeeded(0.05, 0.005, 0.08); ok {
		t.Error("an observed rate above the ceiling can never be proven under it")
	}
	zero, _ := RowsNeeded(0.05, 0.005, 0)
	if zero != ZeroErrorRows(0.05, 0.005) {
		t.Errorf("no errors observed: %d, want %d", zero, ZeroErrorRows(0.05, 0.005))
	}
}

func TestCutOffs_CountsAndUnscoredRows(t *testing.T) {
	items := []Item{
		{Score: 0.99, HasScore: true, Correct: true},
		{Score: 0.90, HasScore: true, Correct: false},
		{Score: 0.60, HasScore: true, Correct: true},
		{Correct: true}, // no score: accepted only when everything is
	}
	pts := CutOffs(items, 0.05, 0.05, Grid)
	want := map[float64][2]int{0: {4, 1}, 0.5: {3, 1}, 0.6: {3, 1}, 0.9: {2, 1}, 0.95: {1, 0}, 0.99: {1, 0}}
	for _, p := range pts {
		if w, ok := want[p.Threshold]; ok && (p.Accepted != w[0] || p.Wrong != w[1]) {
			t.Errorf("cut-off %g: %d accepted %d wrong, want %d and %d", p.Threshold, p.Accepted, p.Wrong, w[0], w[1])
		}
		if p.Proven {
			t.Errorf("cut-off %g proven from four rows", p.Threshold)
		}
	}
	if _, ok := Best(pts); ok {
		t.Error("nothing is proven, so there is no best cut-off")
	}
	if pts := CutOffs(nil, 0.05, 0.05, Grid); pts[0].Proven || pts[0].Upper != 1 {
		t.Error("no rows must prove nothing")
	}
}

func TestBest_TakesTheProvenCutOffThatAcceptsMost(t *testing.T) {
	var items []Item
	for i := 0; i < 400; i++ {
		items = append(items, Item{Score: 0.97, HasScore: true, Correct: true})
	}
	for i := 0; i < 60; i++ {
		items = append(items, Item{Score: 0.65, HasScore: true, Correct: i%2 == 0})
	}
	best, ok := Best(CutOffs(items, 0.05, 0.05, Grid))
	if !ok || best.Threshold != 0.7 {
		t.Fatalf("best = %+v, %v; want the cut-off at 0.70, the lowest that leaves the bad rows out", best, ok)
	}
}

// --- The guarantee, checked by simulation --------------------------------

// world draws one answered row: a score and whether the answer was wrong.
type world func(r *rand.Rand) (score float64, wrong bool)

func flat(rate float64) world {
	return func(r *rand.Rand) (float64, bool) { return 0.5 + 0.5*r.Float64(), r.Float64() < rate }
}

// honest: the chance of being wrong is one minus the stated probability.
func honest(r *rand.Rand) (float64, bool) {
	s := 0.5 + 0.5*math.Pow(r.Float64(), 0.3)
	return s, r.Float64() < 1-s
}

// topHeavy: the most confident answers are the worst ones.
func topHeavy(r *rand.Rand) (float64, bool) {
	s := 0.5 + 0.5*r.Float64()
	if s > 0.9 {
		return s, r.Float64() < 0.08
	}
	return s, r.Float64() < 0.03
}

func draw(w world, n int, r *rand.Rand) []Item {
	items := make([]Item, n)
	for i := range items {
		s, wrong := w(r)
		items[i] = Item{Score: s, HasScore: true, Correct: !wrong}
	}
	return items
}

// trueRates measures a world's real error rate at each cut-off on two
// million rows.
func trueRates(w world, r *rand.Rand) []float64 {
	acc, wrong := make([]int, len(Grid)), make([]int, len(Grid))
	for i := 0; i < 2_000_000; i++ {
		s, bad := w(r)
		for j, t := range Grid {
			if s >= t {
				acc[j]++
				if bad {
					wrong[j]++
				}
			}
		}
	}
	out := make([]float64, len(Grid))
	for j := range out {
		out[j] = float64(wrong[j]) / float64(acc[j])
	}
	return out
}

// The promise: a cut-off marked Proven has a true error rate above the
// ceiling at most 5% of the time. The hardest case is a true rate sitting
// exactly on the ceiling at every cut-off, where EVERY certificate counts
// as false.
func TestCutOffs_KeepTheirPromise(t *testing.T) {
	if testing.Short() {
		t.Skip("simulation")
	}
	const maxErr, delta, runs = 0.05, 0.05, 3000
	r := rand.New(rand.NewPCG(20261230, 1))
	cases := []struct {
		name      string
		w         world
		allFalse  bool // every certificate is a false one
		checkTrue bool
	}{
		{"error rate on the ceiling everywhere", flat(maxErr), true, false},
		{"error rate just above the ceiling", flat(0.055), true, false},
		{"most confident answers are the worst", topHeavy, false, true},
		{"honest confidence", honest, false, true},
	}
	for _, c := range cases {
		var truth []float64
		if c.checkTrue {
			truth = trueRates(c.w, r)
		}
		for _, n := range []int{150, 400, 1500} {
			falseCerts := 0
			for i := 0; i < runs; i++ {
				for j, p := range CutOffs(draw(c.w, n, r), maxErr, delta, Grid) {
					// A margin for the noise in the measured truth itself.
					if p.Proven && (c.allFalse || truth[j] > maxErr+0.002) {
						falseCerts++
						break
					}
				}
			}
			rate := float64(falseCerts) / runs
			// 5% promised; allow the simulation's own noise (3 standard errors).
			if limit := delta + 3*math.Sqrt(delta*(1-delta)/runs); rate > limit {
				t.Errorf("%s, %d rows: a false certificate in %.1f%% of runs (promised at most %.0f%%)", c.name, n, 100*rate, 100*delta)
			}
			t.Logf("%-40s %5d rows: false certificate in %.2f%% of runs", c.name, n, 100*rate)
		}
	}
}

// Why the tool does not do the obvious thing. Testing each cut-off at the
// full 5% and keeping whichever passes breaks the promise, and gets worse
// with more rows. If this test ever fails, the correction is no longer
// needed and the comment on CutOffs is wrong.
func TestUncorrectedSelection_BreaksThePromise(t *testing.T) {
	if testing.Short() {
		t.Skip("simulation")
	}
	const maxErr, delta, runs, n = 0.05, 0.05, 3000, 3000
	r := rand.New(rand.NewPCG(7, 7))
	w := flat(maxErr)
	falseCerts := 0
	for i := 0; i < runs; i++ {
		for _, p := range CutOffs(draw(w, n, r), maxErr, delta, Grid) {
			if p.PValue <= delta { // the full allowance for every cut-off
				falseCerts++
				break
			}
		}
	}
	rate := float64(falseCerts) / runs
	t.Logf("uncorrected: a false certificate in %.1f%% of runs for a promised 5%%", 100*rate)
	if rate < 0.10 {
		t.Errorf("uncorrected selection certified falsely in only %.1f%% of runs; the stated reason for the correction no longer holds", 100*rate)
	}
}

// A model that is good enough is found with enough rows: the correction
// must not make the tool useless.
func TestCutOffs_FindAGoodModel(t *testing.T) {
	if testing.Short() {
		t.Skip("simulation")
	}
	r := rand.New(rand.NewPCG(3, 3))
	good := func(r *rand.Rand) (float64, bool) {
		s := 0.5 + 0.5*math.Pow(r.Float64(), 0.3)
		return s, r.Float64() < 0.3*(1-s)
	}
	found := 0
	const runs = 500
	for i := 0; i < runs; i++ {
		if _, ok := Best(CutOffs(draw(good, 1000, r), 0.05, 0.05, Grid)); ok {
			found++
		}
	}
	if found < runs*9/10 {
		t.Errorf("a model with a 3%% error rate was certified in only %d of %d runs of 1,000 rows", found, runs)
	}
}

// A person who gets "unproven", labels more rows and looks again has more
// than one chance of a false "proven". The world here sits exactly on the
// ceiling, so every certificate is false. Four looks, each at the full 5%,
// certify far more often than 5%; the same looks at LookLevel do not.
func TestLooks_LookingAgainNeedsItsOwnAllowance(t *testing.T) {
	const (
		maxErr = 0.05
		delta  = 0.05
		runs   = 4000
	)
	sizes := []int{200, 400, 800, 1600}
	r := rand.New(rand.NewPCG(11, 12))
	var plain, spent int
	for i := 0; i < runs; i++ {
		wrong := 0
		n := 0
		var plainHit, spentHit bool
		for k, size := range sizes {
			for ; n < size; n++ {
				if r.Float64() < maxErr {
					wrong++
				}
			}
			p := BinomCDF(wrong, n, maxErr)
			if p <= delta {
				plainHit = true
			}
			if p <= LookLevel(delta, k+1) {
				spentHit = true
			}
		}
		if plainHit {
			plain++
		}
		if spentHit {
			spent++
		}
	}
	plainRate, spentRate := float64(plain)/runs, float64(spent)/runs
	t.Logf("false certificates over four looks: %.2f%% at the full level each time, %.2f%% with LookLevel (promised at most %.0f%%)", 100*plainRate, 100*spentRate, 100*delta)
	if plainRate < 0.07 {
		t.Errorf("looking four times at the full level gave false certificates in only %.2f%% of runs; the reason for LookLevel is that it should be well over 5%%", 100*plainRate)
	}
	// 3 standard errors above 5% at 4,000 runs is 6.03%.
	if spentRate > 0.0603 {
		t.Errorf("with LookLevel, false certificates in %.2f%% of runs, over the promised 5%%", 100*spentRate)
	}
	sum := 0.0
	for k := 1; k <= 60; k++ {
		sum += LookLevel(1, k)
	}
	if sum > 1+1e-9 {
		t.Errorf("the looks' shares sum to %g, over 1", sum)
	}
}
