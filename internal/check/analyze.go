// Package check turns rows and answers into the statements a report makes.
package check

import (
	"sort"

	"github.com/anuclei/decidecheck/internal/data"
	"github.com/anuclei/decidecheck/internal/stats"
)

// Verdicts.
const (
	Meets    = "MEETS"
	Unproven = "UNPROVEN"
	Exceeds  = "EXCEEDS"
	TooFew   = "TOO FEW ROWS"
)

// Options are what the person asked for.
type Options struct {
	// MaxError is the ceiling: the share of accepted answers that may be
	// wrong. Default 0.05.
	MaxError float64
	// Sureness is how sure the statement must be. Default 0.95.
	Sureness float64
	// CutOff, when set, is the one cut-off the person already uses. It is
	// tested alone, which needs fewer rows, and is sound only if it was
	// chosen before these rows were looked at.
	CutOff *float64
	// ReviewAt is the probability from which a disagreement with a label is
	// listed for a second look. Default 0.9.
	ReviewAt float64
}

func (o Options) filled() Options {
	if o.MaxError == 0 {
		o.MaxError = 0.05
	}
	if o.Sureness == 0 {
		o.Sureness = 0.95
	}
	if o.ReviewAt == 0 {
		o.ReviewAt = 0.9
	}
	return o
}

// Rate is a count out of a total with the range the data leave open.
type Rate struct {
	Count int     `json:"count"`
	Of    int     `json:"of"`
	Rate  float64 `json:"rate"`
	Low   float64 `json:"low"`
	High  float64 `json:"high"`
}

func rate(k, n int, conf float64) Rate {
	r := Rate{Count: k, Of: n}
	if n > 0 {
		r.Rate = float64(k) / float64(n)
	}
	r.Low, r.High = stats.Interval(k, n, conf)
	return r
}

// Bin is one row of the confidence table.
type Bin struct {
	From    float64 `json:"from"`
	To      float64 `json:"to"`
	Rows    int     `json:"rows"`
	Right   int     `json:"right"`
	Claimed float64 `json:"claimed"`
	// Off is "over" when the model claimed more than the rows can support
	// in this band, "under" when less, empty when the rows fit the claim.
	Off string `json:"off,omitempty"`
}

// Calibration says whether the model's stated probabilities match how often
// it was right.
type Calibration struct {
	// Why is set when nothing can be said, and says why.
	Why     string  `json:"not_assessed_because,omitempty"`
	Rows    int     `json:"rows"`
	Claimed float64 `json:"claimed"`
	Right   Rate    `json:"right"`
	// Finding is "over", "under" or "fits".
	Finding string `json:"finding,omitempty"`
	Bins    []Bin  `json:"bands,omitempty"`
}

// ReviewRow is a row where a model confidently disagreed with the label.
type ReviewRow struct {
	ID      string  `json:"id"`
	Label   string  `json:"label"`
	Answer  string  `json:"answer"`
	Score   float64 `json:"probability"`
	Snippet string  `json:"-"`
}

// Changed describes labels edited after the model answered.
type Changed struct {
	Count int `json:"labels_changed"`
	// NowAgree counts the changes that moved a label to the model's answer.
	NowAgree int      `json:"changed_to_the_models_answer"`
	IDs      []string `json:"ids,omitempty"`
	// Before is the accuracy with the labels as they were when the model
	// answered.
	Before Rate `json:"accuracy_with_the_earlier_labels"`
}

// Analysis is everything one report says.
type Analysis struct {
	Name     string        `json:"name"`
	Source   string        `json:"file"`
	Host     string        `json:"host,omitempty"`
	MadeUp   bool          `json:"made_up,omitempty"`
	Question data.Question `json:"question"`

	MaxError float64 `json:"max_error"`
	Sureness float64 `json:"sureness"`
	// Look is which look at these answers this is, counting from 1. A file
	// that grew since a result was last shown is at a later look, and later
	// looks are held to a stricter bar (stats.LookLevel).
	Look int `json:"look"`

	// Rows is every answer in the file. Scored are those a model answered
	// and whose label is one of the answers. Failed got no usable answer;
	// they count as "sent to a person", never as accepted.
	Rows       int            `json:"rows"`
	Scored     int            `json:"scored"`
	Failed     int            `json:"failed"`
	FailedWhy  map[string]int `json:"failed_why,omitempty"`
	Unlabelled int            `json:"rows_without_a_usable_label"`
	// Unmatched counts answers whose row is not in the file of rows given
	// with them: the row was removed, or it is another file.
	Unmatched int `json:"answers_without_a_row,omitempty"`
	// Stale counts answers left out because the row's text has changed since
	// the model was asked. The row counts as not asked.
	Stale    int `json:"answers_to_an_earlier_text,omitempty"`
	NotAsked int `json:"rows_not_asked"`

	Verdict string `json:"verdict"`
	// Named: the person named the cut-off, so it was tested alone.
	Named bool `json:"cut_off_named_beforehand"`
	// Proven is the cut-off the rows prove, when Verdict is MEETS.
	Proven *stats.CutPoint `json:"proven_cut_off,omitempty"`
	// Looks is the best cut-off that looks good but is not proven.
	Looks *stats.CutPoint `json:"looks_good_unproven,omitempty"`
	// RowsNeeded estimates the labelled rows it would take to prove Looks,
	// if the pattern in these rows holds. 0 when there is no such estimate.
	RowsNeeded int `json:"rows_needed_estimate,omitempty"`
	// MinRows is the fewest accepted rows that could prove the ceiling at
	// all, and only with no errors among them.
	MinRows int              `json:"fewest_rows_that_could_prove_it"`
	Points  []stats.CutPoint `json:"cut_offs"`
	// ScoreKind is data.Probability, data.Confidence or "" (no scores).
	ScoreKind string `json:"score_kind,omitempty"`

	Accuracy Rate `json:"accuracy"`
	// Baseline is what always answering the most common label would score.
	BaselineLabel string  `json:"most_common_label"`
	BaselineShare float64 `json:"most_common_share"`

	Calibration Calibration `json:"confidence"`

	Labels      *data.LabelReport `json:"labels,omitempty"`
	Review      []ReviewRow       `json:"confident_disagreements,omitempty"`
	ReviewTotal int               `json:"confident_disagreements_total"`
	ReviewAt    float64           `json:"review_from_probability"`
	Changed     *Changed          `json:"labels_changed_since,omitempty"`

	Notes []string `json:"notes,omitempty"`

	items []stats.Item
	byID  map[string]scored
}

type scored struct {
	label, answer string
	score         *float64
	failed        bool
}

// Analyze reads a set of answers against the labels. rows may be nil; when
// given, its labels are the current ones and its text is quoted in the
// review list.
func Analyze(set *data.AnswerSet, rows *data.RowSet, opt Options) *Analysis {
	opt = opt.filled()
	q := set.Header.Question
	a := &Analysis{
		Name: set.Display(), Source: set.Source, Host: set.Header.Host, MadeUp: set.Header.MadeUp,
		Question: q, MaxError: opt.MaxError, Sureness: opt.Sureness,
		Rows: len(set.Answers), ReviewAt: opt.ReviewAt, Notes: append([]string(nil), set.Assumed...),
		FailedWhy: map[string]int{}, byID: map[string]scored{}, Look: set.Look(),
	}
	current := map[string]data.Row{}
	if rows != nil {
		data.Resolve(rows.Rows, q)
		a.Labels = data.CheckLabels(rows.Rows, q)
		for _, r := range rows.Rows {
			// When an id is used twice the first row has it, as it does when
			// the model is asked. The labels section reports the id.
			if _, taken := current[r.ID]; !taken {
				current[r.ID] = r
			}
		}
	}

	var earlier []stats.Item // with the labels as they were when the model answered
	changed := &Changed{}
	counts := map[string]int{}
	kinds := map[string]int{}
	answered := map[string]bool{}
	for _, ans := range set.Answers {
		label := ans.Label
		if rows != nil {
			r, ok := current[ans.ID]
			if !ok {
				a.Unmatched++ // an answer to a row the file does not have
				continue
			}
			if ans.Text != "" && ans.Text != data.TextDigest(r) {
				a.Stale++ // the row's text is not what the model was asked about
				continue
			}
			label = r.Label
			if ans.Label != "" && r.Label != ans.Label {
				changed.Count++
				changed.IDs = append(changed.IDs, ans.ID)
				if !ans.Failed && r.Label == ans.Answer {
					changed.NowAgree++
				}
			}
		}
		answered[ans.ID] = true
		if ans.Label != "" && !ans.Failed {
			earlier = append(earlier, stats.Item{Correct: ans.Answer == ans.Label})
		}
		if label == "" {
			a.Unlabelled++
			continue
		}
		a.byID[ans.ID] = scored{label: label, answer: ans.Answer, score: ans.Score, failed: ans.Failed}
		if ans.Failed {
			a.Failed++
			code := ans.Code
			if code == "" {
				code = "failed"
			}
			a.FailedWhy[code]++
			continue
		}
		counts[label]++
		it := stats.Item{Correct: ans.Answer == label}
		if ans.Score != nil {
			it.Score, it.HasScore = *ans.Score, true
			kinds[ans.Kind]++
		}
		a.items = append(a.items, it)
		if !it.Correct && it.HasScore && ans.Kind == data.Probability && it.Score >= opt.ReviewAt {
			row := ReviewRow{ID: ans.ID, Label: label, Answer: ans.Answer, Score: it.Score}
			if r, ok := current[ans.ID]; ok {
				row.Snippet = r.Snippet(80)
			}
			a.Review = append(a.Review, row)
		}
	}
	if rows != nil {
		for _, r := range rows.Rows {
			if !answered[r.ID] && data.Usable(r) {
				a.NotAsked++
			}
		}
		if changed.Count > 0 {
			right := 0
			for _, it := range earlier {
				if it.Correct {
					right++
				}
			}
			changed.Before = rate(right, len(earlier), 0.95)
			sort.Strings(changed.IDs)
			a.Changed = changed
		}
	}
	a.Scored = len(a.items)
	sort.SliceStable(a.Review, func(i, j int) bool {
		if a.Review[i].Score != a.Review[j].Score {
			return a.Review[i].Score > a.Review[j].Score
		}
		return a.Review[i].ID < a.Review[j].ID
	})
	a.ReviewTotal = len(a.Review)

	// Accuracy, and what answering the most common label would score.
	right := 0
	for _, it := range a.items {
		if it.Correct {
			right++
		}
	}
	a.Accuracy = rate(right, a.Scored, 0.95)
	for _, name := range q.Names() {
		if a.Scored > 0 && (a.BaselineLabel == "" || counts[name] > counts[a.BaselineLabel]) {
			a.BaselineLabel = name
		}
	}
	if a.Scored > 0 {
		a.BaselineShare = float64(counts[a.BaselineLabel]) / float64(a.Scored)
	}

	switch {
	case kinds[data.Confidence] > 0:
		a.ScoreKind = data.Confidence
	case kinds[data.Probability] > 0:
		a.ScoreKind = data.Probability
	}
	a.cutOff(opt)
	a.calibrate(set)
	return a
}

// LooksMinRows is the fewest accepted rows at which an error rate under the
// ceiling counts as "looks good". Below it a clean record is too easy.
const LooksMinRows = 30

func (a *Analysis) cutOff(opt Options) {
	delta := stats.LookLevel(1-opt.Sureness, a.Look)
	grid := stats.Grid
	switch {
	case opt.CutOff != nil:
		a.Named = true
		grid = []float64{*opt.CutOff}
	case a.ScoreKind == "" && a.Scored > 0:
		// No scores: the only question the rows can answer is whether every
		// answer can be accepted, and that is one test.
		grid = []float64{0}
	}
	level := delta / float64(len(grid))
	a.MinRows = stats.ZeroErrorRows(opt.MaxError, level)
	a.Points = stats.CutOffs(a.items, opt.MaxError, delta, grid)

	if best, ok := stats.Best(a.Points); ok {
		a.Verdict, a.Proven = Meets, &best
		return
	}
	if a.Scored < a.MinRows {
		a.Verdict = TooFew
		return
	}
	// Among the cut-offs that look good, the one fewest extra rows would
	// prove. One with no estimate (its error rate is too close to the
	// ceiling) is taken only when no other looks good.
	asked := a.Scored + a.Failed
	for i := range a.Points {
		p := a.Points[i]
		if p.Accepted < LooksMinRows || p.ErrorRate > opt.MaxError {
			continue
		}
		need := 0
		// The check that follows more labelling is the next look.
		next := stats.LookLevel(1-opt.Sureness, a.Look+1) / float64(len(grid))
		if n, ok := stats.RowsNeeded(opt.MaxError, next, p.ErrorRate); ok {
			// n accepted rows are needed; scale by the share that is accepted.
			need = int(float64(n)*float64(asked)/float64(p.Accepted)) + 1
			if need > EstimateLimit*asked {
				need = 0 // not a number worth printing
			}
		}
		switch {
		case a.Looks == nil,
			need > 0 && (a.RowsNeeded == 0 || need < a.RowsNeeded),
			need == 0 && a.RowsNeeded == 0 && p.Accepted > a.Looks.Accepted:
			a.Looks, a.RowsNeeded = &a.Points[i], need
		}
	}
	if a.Looks == nil {
		a.Verdict = Exceeds
		return
	}
	a.Verdict = Unproven
}

// EstimateLimit bounds the "rows needed" estimate: past this many times the
// rows already labelled, the report says "a great many" and gives no number.
const EstimateLimit = 50

// CalibrationMinRows is the fewest rows the confidence section speaks about.
const CalibrationMinRows = 30

func (a *Analysis) calibrate(set *data.AnswerSet) {
	c := &a.Calibration
	type pt struct {
		p     float64
		right bool
	}
	var pts []pt
	for _, ans := range set.Answers {
		s, ok := a.byID[ans.ID]
		if !ok || s.failed || s.score == nil || ans.Kind != data.Probability {
			continue
		}
		pts = append(pts, pt{*s.score, s.answer == s.label})
	}
	c.Rows = len(pts)
	switch {
	case a.ScoreKind == data.Confidence:
		c.Why = "the provider reported a \"confidence\" figure and no probabilities. That figure ranks answers, so a cut-off can be found, but it is not a chance of being right and cannot be checked as one"
		return
	case a.ScoreKind == "":
		c.Why = "the answers carry no probabilities"
		return
	case len(pts) < CalibrationMinRows:
		c.Why = "there are fewer than 30 answers with a probability"
		return
	}
	var sum float64
	right := 0
	// Narrower bands near 1, where most answers of a usable model fall.
	edges := []float64{0, 0.5, 0.6, 0.7, 0.8, 0.9, 0.95, 0.99, 1}
	nBins := len(edges) - 1
	bins := make([]Bin, nBins)
	sums := make([]float64, nBins)
	for i := range bins {
		bins[i].From, bins[i].To = edges[i], edges[i+1]
	}
	for _, p := range pts {
		sum += p.p
		i := sort.SearchFloat64s(edges, p.p)
		// SearchFloat64s gives the first edge at or above p; the band is the
		// one that starts at or below p.
		if i == len(edges) || edges[i] > p.p {
			i--
		}
		if i >= nBins {
			i = nBins - 1
		}
		bins[i].Rows++
		sums[i] += p.p
		if p.right {
			right++
			bins[i].Right++
		}
	}
	c.Claimed = sum / float64(len(pts))
	c.Right = rate(right, len(pts), 0.95)
	// The claim is compared with the exact range for the share that was
	// right. When the probabilities are honest the count of right answers
	// varies less than a binomial count with the same average, so this
	// comparison raises a false alarm less often than 1 time in 20.
	c.Finding = "fits"
	switch {
	case c.Claimed > c.Right.High:
		c.Finding = "over"
	case c.Claimed < c.Right.Low:
		c.Finding = "under"
	}
	used := 0
	for _, b := range bins {
		if b.Rows > 0 {
			used++
		}
	}
	// The bands are looked at together, so each is held to a stricter bar.
	conf := 1 - 0.05/float64(used)
	for i, b := range bins {
		if b.Rows == 0 {
			continue
		}
		b.Claimed = sums[i] / float64(b.Rows)
		lo, hi := stats.Interval(b.Right, b.Rows, conf)
		switch {
		case b.Claimed > hi:
			b.Off = "over"
		case b.Claimed < lo:
			b.Off = "under"
		}
		c.Bins = append(c.Bins, b)
	}
}

// --- Two sets of answers to the same rows -----------------------------------

// Comparison findings.
const (
	FirstBetter  = "first"
	SecondBetter = "second"
	NoDifference = "no detectable difference"
	CannotTell   = "too few shared rows"
)

// BothDisagree is a row where two models gave the same answer and the label
// says otherwise.
type BothDisagree struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Answer  string `json:"answer"`
	Snippet string `json:"-"`
}

// Comparison sets two models side by side on the rows both answered.
type Comparison struct {
	First  *Analysis `json:"first"`
	Second *Analysis `json:"second"`
	// Shared is the rows both answered, with one and the same label.
	Shared int `json:"rows_both_answered"`
	// LabelsDiffer counts rows the two files hold different labels for.
	// They are left out.
	LabelsDiffer int `json:"rows_left_out_labels_differ"`
	BothRight    int `json:"both_right"`
	BothWrong    int `json:"both_wrong"`
	OnlyFirst    int `json:"only_first_right"`
	OnlySecond   int `json:"only_second_right"`
	// P is the chance of a split at least this uneven between two models
	// that are equally often right.
	P       float64 `json:"p_value"`
	Finding string  `json:"finding"`
	// SameQuestion is false when the two files were asked differently.
	SameQuestion bool `json:"same_question"`

	Review      []BothDisagree `json:"both_disagree_with_the_label,omitempty"`
	ReviewTotal int            `json:"both_disagree_with_the_label_total"`
}

// CompareMinRows is the fewest shared rows a comparison speaks about.
const CompareMinRows = 30

// Compare examines two sets of answers to the same rows.
func Compare(first, second *data.AnswerSet, rows *data.RowSet, opt Options) *Comparison {
	c := &Comparison{First: Analyze(first, rows, opt), Second: Analyze(second, rows, opt)}
	qa, qb := first.Header.Question, second.Header.Question
	c.SameQuestion = qa.Type == qb.Type && qa.Text == qb.Text && len(qa.Options) == len(qb.Options)
	snip := map[string]string{}
	if rows != nil {
		for _, r := range rows.Rows {
			snip[r.ID] = r.Snippet(80)
		}
	}
	ids := make([]string, 0, len(c.First.byID))
	for id := range c.First.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		x := c.First.byID[id]
		y, ok := c.Second.byID[id]
		if !ok || x.failed || y.failed {
			continue
		}
		if x.label != y.label {
			c.LabelsDiffer++
			continue
		}
		c.Shared++
		xr, yr := x.answer == x.label, y.answer == y.label
		switch {
		case xr && yr:
			c.BothRight++
		case xr:
			c.OnlyFirst++
		case yr:
			c.OnlySecond++
		default:
			c.BothWrong++
			if x.answer == y.answer {
				c.Review = append(c.Review, BothDisagree{ID: id, Label: x.label, Answer: x.answer, Snippet: snip[id]})
			}
		}
	}
	c.ReviewTotal = len(c.Review)
	c.P = stats.McNemarExact(c.OnlyFirst, c.OnlySecond)
	switch {
	case c.Shared < CompareMinRows:
		c.Finding = CannotTell
	case c.P > 1-opt.filled().Sureness:
		c.Finding = NoDifference
	case c.OnlyFirst > c.OnlySecond:
		c.Finding = FirstBetter
	default:
		c.Finding = SecondBetter
	}
	return c
}
