package check

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/anuclei/decidecheck/internal/data"
)

var yesNo = data.Question{Type: data.YesNo, Text: "Is it late?"}

func f(x float64) *float64 { return &x }

// answers builds n answers, the first `wrong` of them wrong, all at one score.
func answers(n, wrong int, score *float64) *data.AnswerSet {
	set := &data.AnswerSet{Source: "a.jsonl", Own: true, Header: data.Header{Version: 1, Question: yesNo, Model: "m"}}
	for i := 0; i < n; i++ {
		a := data.Answer{ID: fmt.Sprintf("r%d", i), Label: "yes", Answer: "yes", Score: score}
		if i%2 == 1 {
			a.Label, a.Answer = "no", "no"
		}
		if i < wrong {
			a.Answer = map[string]string{"yes": "no", "no": "yes"}[a.Label]
		}
		if score != nil {
			a.Kind = data.Probability
		}
		set.Answers = append(set.Answers, a)
	}
	return set
}

func TestVerdicts(t *testing.T) {
	cases := []struct {
		name    string
		set     *data.AnswerSet
		opt     Options
		verdict string
	}{
		// 108 is the fewest accepted rows that can prove 5% when ten
		// cut-offs are examined at a first look; 107 is one too few.
		{"clean and just enough", answers(108, 0, f(0.97)), Options{}, Meets},
		{"clean and one short", answers(107, 0, f(0.97)), Options{}, TooFew},
		{"a named cut-off needs fewer", answers(63, 0, f(0.97)), Options{CutOff: f(0.9)}, Meets},
		{"a named cut-off, one short", answers(62, 0, f(0.97)), Options{CutOff: f(0.9)}, TooFew},
		{"under the ceiling but not provably", answers(200, 6, f(0.97)), Options{}, Unproven},
		{"over the ceiling", answers(200, 30, f(0.97)), Options{}, Exceeds},
		{"no scores: one test, of accepting everything", answers(63, 0, nil), Options{}, Meets},
		{"a stricter ceiling needs more rows", answers(200, 0, f(0.97)), Options{MaxError: 0.01}, TooFew},
	}
	for _, c := range cases {
		a := Analyze(c.set, nil, c.opt)
		if a.Verdict != c.verdict {
			t.Errorf("%s: verdict %s, want %s (min rows %d)", c.name, a.Verdict, c.verdict, a.MinRows)
		}
		if (a.Verdict == Meets) != (a.Proven != nil) {
			t.Errorf("%s: MEETS and a proven cut-off must go together", c.name)
		}
		var out bytes.Buffer
		WriteReport(&out, a)
		if !strings.Contains(out.String(), "RESULT: "+c.verdict) {
			t.Errorf("%s: the report does not state the verdict:\n%s", c.name, out.String())
		}
	}
}

// Only the answers the model was sure of are accepted, and a failed row is
// sent to a person: it can never count as accepted or as right.
func TestCutOff_AcceptsOnlyWhatIsAtOrAboveIt(t *testing.T) {
	set := answers(400, 0, f(0.99))
	for i := 0; i < 100; i++ { // unsure and often wrong
		set.Answers[i].Score = f(0.6)
		if i < 40 {
			set.Answers[i].Answer = map[string]string{"yes": "no", "no": "yes"}[set.Answers[i].Label]
		}
	}
	for i := 100; i < 120; i++ {
		set.Answers[i] = data.Answer{ID: set.Answers[i].ID, Label: "yes", Failed: true, Status: 503, Code: "refused"}
	}
	a := Analyze(set, nil, Options{})
	if a.Verdict != Meets || a.Proven.Threshold != 0.7 || a.Proven.Accepted != 280 || a.Proven.Wrong != 0 {
		t.Fatalf("verdict %s, proven %+v; want MEETS at 0.7 with 280 accepted", a.Verdict, a.Proven)
	}
	if a.Failed != 20 || a.Scored != 380 || a.FailedWhy["refused"] != 20 {
		t.Errorf("failed %d scored %d why %v", a.Failed, a.Scored, a.FailedWhy)
	}
	var out bytes.Buffer
	WriteReport(&out, a)
	// 280 of the 400 rows asked, failures included, are decided without a person.
	if !strings.Contains(out.String(), "70% of cases decided without a person (280 of 400)") {
		t.Errorf("failed rows must count as sent to a person:\n%s", out.String())
	}
}

// A later look at answers that grew is held to a stricter bar.
func TestLook_ALaterLookNeedsMore(t *testing.T) {
	first := answers(108, 0, f(0.97))
	if a := Analyze(first, nil, Options{}); a.Verdict != Meets || a.Look != 1 {
		t.Fatalf("first look: %s, look %d", a.Verdict, a.Look)
	}
	// The same 108 clean rows, but a result was shown before at 60 rows.
	second := answers(108, 0, f(0.97))
	second.Looks = []int{60}
	a := Analyze(second, nil, Options{})
	if a.Look != 2 || a.Verdict == Meets {
		t.Errorf("look %d, verdict %s: 108 clean rows prove 5%% at a first look and must not at a second", a.Look, a.Verdict)
	}
	// Showing the result again for the same answers is the same look.
	again := answers(108, 0, f(0.97))
	again.Looks = []int{108}
	if a := Analyze(again, nil, Options{}); a.Look != 1 || a.Verdict != Meets {
		t.Errorf("the same answers shown twice: look %d, verdict %s", a.Look, a.Verdict)
	}
	enough := answers(140, 0, f(0.97))
	enough.Looks = []int{60}
	if a := Analyze(enough, nil, Options{}); a.Verdict != Meets {
		t.Errorf("140 clean rows at a second look: %s (min %d)", a.Verdict, a.MinRows)
	}
}

func TestUnproven_SaysHowManyRowsOrThatItIsTooClose(t *testing.T) {
	a := Analyze(answers(200, 4, f(0.97)), nil, Options{})
	if a.Verdict != Unproven || a.RowsNeeded <= 200 || a.RowsNeeded > 2000 {
		t.Errorf("2%% wrong in 200 rows: %s, about %d rows needed", a.Verdict, a.RowsNeeded)
	}
	// 4.9% against a 5% ceiling: no honest estimate is a number to act on.
	b := Analyze(answers(2000, 98, f(0.97)), nil, Options{})
	if b.Verdict != Unproven || b.RowsNeeded != 0 {
		t.Errorf("4.9%% wrong: %s, rows needed %d, want UNPROVEN and no number", b.Verdict, b.RowsNeeded)
	}
	var out bytes.Buffer
	WriteReport(&out, b)
	if !strings.Contains(out.String(), "close to your ceiling") {
		t.Errorf("the report must say why there is no number:\n%s", out.String())
	}
}

// honest draws answers whose stated probability is the real chance they are
// right; over inflates the stated probability.
func drawn(r *rand.Rand, n int, over float64) *data.AnswerSet {
	set := &data.AnswerSet{Source: "a", Own: true, Header: data.Header{Version: 1, Question: yesNo}}
	for i := 0; i < n; i++ {
		p := 0.55 + 0.44*r.Float64() // the real chance of being right
		said := p + over*(1-p)
		a := data.Answer{ID: fmt.Sprint(i), Label: "yes", Answer: "yes", Score: &said, Kind: data.Probability}
		if r.Float64() > p {
			a.Answer = "no"
		}
		set.Answers = append(set.Answers, a)
	}
	return set
}

// The confidence section promises not to cry wolf: on a model whose
// probabilities are honest it may call them off in at most 1 run in 20, for
// the overall finding and for the bands taken together.
func TestCalibration_HonestModelIsRarelyCalledOff(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	const runs = 1500
	overall, bands := 0, 0
	for i := 0; i < runs; i++ {
		c := Analyze(drawn(r, 600, 0), nil, Options{}).Calibration
		if c.Finding != "fits" {
			overall++
		}
		for _, b := range c.Bins {
			if b.Off != "" {
				bands++
				break
			}
		}
	}
	t.Logf("an honest model was called off overall in %.2f%% of runs, and in some band in %.2f%%", 100*float64(overall)/runs, 100*float64(bands)/runs)
	// 3 standard errors above 5% at 1,500 runs is 6.7%.
	if float64(overall)/runs > 0.067 || float64(bands)/runs > 0.067 {
		t.Errorf("false alarms: overall %d, bands %d of %d runs; promised at most 5%%", overall, bands, runs)
	}
}

func TestCalibration_OverconfidenceIsFound(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	found := 0
	for i := 0; i < 200; i++ {
		if Analyze(drawn(r, 600, 0.5), nil, Options{}).Calibration.Finding == "over" {
			found++
		}
	}
	if found < 190 {
		t.Errorf("a clearly overconfident model was found in %d of 200 runs", found)
	}
}

func TestCalibration_SaysWhenItCannotSpeak(t *testing.T) {
	conf := answers(200, 0, f(0.9))
	for i := range conf.Answers {
		conf.Answers[i].Kind = data.Confidence
	}
	for name, set := range map[string]*data.AnswerSet{"confidence figure": conf, "no scores": answers(200, 0, nil), "too few": answers(20, 0, f(0.9))} {
		if c := Analyze(set, nil, Options{}).Calibration; c.Why == "" || c.Finding != "" {
			t.Errorf("%s: %+v, want a reason and no finding", name, c)
		}
	}
	// A cut-off can still be found from a confidence figure: it ranks answers.
	if a := Analyze(conf, nil, Options{}); a.Verdict != Meets {
		t.Errorf("confidence figure: verdict %s", a.Verdict)
	}
}

func rowsFor(set *data.AnswerSet) *data.RowSet {
	rs := &data.RowSet{Source: "rows.csv"}
	for i, a := range set.Answers {
		rs.Rows = append(rs.Rows, data.Row{ID: a.ID, Text: fmt.Sprintf("case number %d", i), RawLabel: a.Label})
	}
	return rs
}

// The trap this guards against: fix the labels the model disagreed with,
// score again, and the model looks better because it marked its own exam.
func TestChangedLabels_AreReportedWithTheScoreBeforeTheChange(t *testing.T) {
	set := answers(300, 12, f(0.97))
	rows := rowsFor(set)
	for i := 0; i < 10; i++ { // ten labels moved to the model's answer
		rows.Rows[i].RawLabel = set.Answers[i].Answer
	}
	rows.Rows[200].RawLabel = map[string]string{"yes": "no", "no": "yes"}[set.Answers[200].Label] // one moved away from it
	a := Analyze(set, rows, Options{})
	if a.Changed == nil || a.Changed.Count != 11 || a.Changed.NowAgree != 10 {
		t.Fatalf("changed = %+v", a.Changed)
	}
	if a.Changed.Before.Count != 288 || a.Changed.Before.Of != 300 {
		t.Errorf("before the changes: %d of %d, want 288 of 300", a.Changed.Before.Count, a.Changed.Before.Of)
	}
	if a.Accuracy.Count != 297 {
		t.Errorf("with the labels as they are now: %d right, want 297", a.Accuracy.Count)
	}
	var out bytes.Buffer
	WriteReport(&out, a)
	for _, want := range []string{"11 labels were changed after the model answered, 10 of them to the model's own answer", "288 of 300"} {
		if !strings.Contains(strings.Join(strings.Fields(out.String()), " "), want) {
			t.Errorf("the report must say %q:\n%s", want, out.String())
		}
	}
}

func TestRows_AnswersThatNoLongerApplyAreLeftOutAndSaid(t *testing.T) {
	set := answers(200, 0, f(0.97))
	rows := rowsFor(set)
	for i := range set.Answers {
		set.Answers[i].Text = data.TextDigest(rows.Rows[i])
	}
	rows.Rows[0].Text = "this row was rewritten after the model answered"
	rows.Rows = append(rows.Rows[:150:150], data.Row{ID: "new", Text: "a new row", RawLabel: "yes"}) // 50 removed, 1 added
	a := Analyze(set, rows, Options{})
	if a.Stale != 1 || a.Unmatched != 50 || a.Scored != 149 || a.NotAsked != 2 {
		t.Errorf("stale %d, unmatched %d, scored %d, not asked %d; want 1, 50, 149, 2", a.Stale, a.Unmatched, a.Scored, a.NotAsked)
	}
	var out bytes.Buffer
	WriteReport(&out, a)
	flat := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{"1 left out because the row's text has changed", "50 left out because the file of rows has no row with that id", "2 rows in the file have no answer yet"} {
		if !strings.Contains(flat, want) {
			t.Errorf("the report must say %q:\n%s", want, out.String())
		}
	}
}

func TestReview_ListsConfidentDisagreementsMostSureFirstAndAllInJSON(t *testing.T) {
	set := answers(300, 25, f(0.95))
	set.Answers[3].Score = f(0.999)
	set.Answers[4].Score = f(0.6) // wrong but unsure: not worth a second look
	a := Analyze(set, rowsFor(set), Options{})
	if a.ReviewTotal != 24 || len(a.Review) != 24 || a.Review[0].ID != "r3" {
		t.Fatalf("%d listed, first %s; want 24 and r3", a.ReviewTotal, a.Review[0].ID)
	}
	var out bytes.Buffer
	WriteReport(&out, a)
	if n := strings.Count(out.String(), "you said"); n != ShownInText {
		t.Errorf("the text lists %d rows, want %d", n, ShownInText)
	}
	if !strings.Contains(out.String(), "and 14 more (all of them with --json)") {
		t.Errorf("the text must say how many more:\n%s", out.String())
	}
	b, _ := json.Marshal(a)
	var back struct {
		Review []ReviewRow `json:"confident_disagreements"`
	}
	if json.Unmarshal(b, &back) != nil || len(back.Review) != 24 {
		t.Errorf("the JSON holds %d of the 24", len(back.Review))
	}
}

func pair(n, onlyFirst, onlySecond, bothWrong int) (*data.AnswerSet, *data.AnswerSet) {
	a, b := answers(n, 0, f(0.9)), answers(n, 0, f(0.9))
	a.Header.Name, b.Header.Name = "one", "two"
	flip := func(s *data.AnswerSet, i int) {
		s.Answers[i].Answer = map[string]string{"yes": "no", "no": "yes"}[s.Answers[i].Label]
	}
	i := 0
	for ; i < onlyFirst; i++ {
		flip(b, i)
	}
	for ; i < onlyFirst+onlySecond; i++ {
		flip(a, i)
	}
	for ; i < onlyFirst+onlySecond+bothWrong; i++ {
		flip(a, i)
		flip(b, i)
	}
	return a, b
}

func TestCompare(t *testing.T) {
	cases := []struct {
		name                   string
		n, first, second, both int
		finding                string
	}{
		{"a clear gap", 400, 30, 8, 5, FirstBetter},
		{"the other way", 400, 8, 30, 5, SecondBetter},
		// 12 against 9 is what chance does to two equal models.
		{"a gap chance explains", 400, 12, 9, 5, NoDifference},
		{"identical answers", 400, 0, 0, 20, NoDifference},
		{"too few rows to say", 25, 6, 0, 0, CannotTell},
	}
	for _, c := range cases {
		a, b := pair(c.n, c.first, c.second, c.both)
		cmp := Compare(a, b, nil, Options{})
		if cmp.Finding != c.finding || cmp.OnlyFirst != c.first || cmp.OnlySecond != c.second || cmp.BothWrong != c.both {
			t.Errorf("%s: %s (only first %d, only second %d, both wrong %d, p %.3f), want %s", c.name, cmp.Finding, cmp.OnlyFirst, cmp.OnlySecond, cmp.BothWrong, cmp.P, c.finding)
		}
		if cmp.ReviewTotal != c.both {
			t.Errorf("%s: %d rows where both disagree with the label, want %d", c.name, cmp.ReviewTotal, c.both)
		}
		var out bytes.Buffer
		WriteComparison(&out, cmp)
		if out.Len() == 0 {
			t.Errorf("%s: nothing written", c.name)
		}
	}
}

// Two equal models must rarely be told apart.
func TestCompare_EqualModelsAreRarelyCalledDifferent(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	const runs = 2000
	called := 0
	for i := 0; i < runs; i++ {
		a, b := answers(400, 0, f(0.9)), answers(400, 0, f(0.9))
		for j := range a.Answers {
			if r.Float64() < 0.1 {
				a.Answers[j].Answer = "x"
			}
			if r.Float64() < 0.1 {
				b.Answers[j].Answer = "x"
			}
		}
		if f := Compare(a, b, nil, Options{}).Finding; f == FirstBetter || f == SecondBetter {
			called++
		}
	}
	t.Logf("two equal models were called different in %.2f%% of runs", 100*float64(called)/runs)
	if float64(called)/runs > 0.0646 { // 3 standard errors above 5%
		t.Errorf("%d of %d runs", called, runs)
	}
}

// No line of a report may be wider than a terminal.
func TestReports_FitInEightyColumns(t *testing.T) {
	set := answers(300, 25, f(0.95))
	rows := rowsFor(set)
	for i := range rows.Rows {
		rows.Rows[i].Text = strings.Repeat("a rather long piece of text about an invoice ", 6)
	}
	rows.Rows[9].RawLabel = "maybe"
	a, b := pair(300, 20, 5, 12)
	var out bytes.Buffer
	WriteReport(&out, Analyze(set, rows, Options{}))
	WriteComparison(&out, Compare(a, b, rows, Options{}))
	WriteLabels(&out, "rows.csv", yesNo, Analyze(set, rows, Options{}).Labels)
	for _, line := range strings.Split(out.String(), "\n") {
		if n := len([]rune(line)); n > 80 {
			t.Errorf("%d columns: %s", n, line)
		}
	}
}
