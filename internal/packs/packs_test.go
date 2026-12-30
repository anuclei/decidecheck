package packs

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anuclei/decidecheck/internal/check"
	"github.com/anuclei/decidecheck/internal/data"
)

// The readers below work out each row's answer from its text alone, in a
// different way from the code that wrote the row. A pack's claim is that its
// labels cannot be wrong; this is what holds it to that.

var emailRE = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+`)

func readEmail(text string) (string, error) {
	if emailRE.MatchString(text) {
		return "yes", nil
	}
	return "no", nil
}

func cents(s string) (int, error) {
	whole, frac, ok := strings.Cut(s, ".")
	if !ok || len(frac) != 2 {
		return 0, fmt.Errorf("not an amount: %q", s)
	}
	w, err1 := strconv.Atoi(whole)
	f, err2 := strconv.Atoi(frac)
	if err1 != nil || err2 != nil {
		return 0, fmt.Errorf("not an amount: %q", s)
	}
	return w*100 + f, nil
}

func readTotals(text string) (string, error) {
	sum, total, items := 0, -1, 0
	for _, line := range strings.Split(text, "\n") {
		name, value, ok := strings.Cut(line, ": ")
		if !ok {
			continue // the "Invoice 1234" line
		}
		c, err := cents(value)
		if err != nil {
			return "", err
		}
		if name == "Total" {
			total = c
		} else {
			sum += c
			items++
		}
	}
	if total < 0 || items < 2 {
		return "", fmt.Errorf("no total or too few items in %q", text)
	}
	if sum == total {
		return "yes", nil
	}
	return "no", nil
}

var dateRE = regexp.MustCompile(`\d{4}-\d{2}-\d{2}|\d{1,2} [A-Z][a-z]+ \d{4}|[A-Z][a-z]+ \d{1,2}, \d{4}`)

func readDate(sentence string) (time.Time, error) {
	found := dateRE.FindAllString(sentence, -1)
	if len(found) != 1 {
		return time.Time{}, fmt.Errorf("%d dates in %q", len(found), sentence)
	}
	for _, layout := range []string{"2006-01-02", "2 January 2006", "2 Jan 2006", "January 2, 2006"} {
		if t, err := time.Parse(layout, found[0]); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unreadable date %q", found[0])
}

func readPaid(text string) (string, error) {
	// Two sentences. A full stop ends a sentence only when a space and a
	// capital, or the end of the text, follows it.
	parts := regexp.MustCompile(`\. `).Split(strings.TrimSuffix(text, "."), -1)
	if len(parts) != 2 {
		return "", fmt.Errorf("%d sentences in %q", len(parts), text)
	}
	var due, paid time.Time
	var haveDue, havePaid bool
	for _, s := range parts {
		d, err := readDate(s)
		if err != nil {
			return "", err
		}
		switch {
		case strings.Contains(s, "due"):
			due, haveDue = d, true
		case strings.Contains(s, "paid") || strings.Contains(s, "received"):
			paid, havePaid = d, true
		}
	}
	if !haveDue || !havePaid {
		return "", fmt.Errorf("no due date or no payment date in %q", text)
	}
	if paid.After(due) {
		return "no", nil
	}
	return "yes", nil
}

var policyRE = regexp.MustCompile(`^Policy: a purchase under ([0-9.]+) needs standard approval\. A purchase of ([0-9.]+) or more, up to and including ([0-9.]+), needs a manager's approval\. A purchase above ([0-9.]+) needs a director's approval\. Purchase: \d+ x [a-z ]+, total ([0-9.]+)\.$`)

func readTier(text string) (string, error) {
	m := policyRE.FindStringSubmatch(text)
	if m == nil {
		return "", fmt.Errorf("not the policy sentence: %q", text)
	}
	var v [5]int
	for i := range v {
		c, err := cents(m[i+1])
		if err != nil {
			return "", err
		}
		v[i] = c
	}
	under, from, upTo, above, total := v[0], v[1], v[2], v[3], v[4]
	if under != from || upTo != above || from >= upTo {
		return "", fmt.Errorf("the policy contradicts itself: %q", text)
	}
	switch {
	case total < under:
		return "standard", nil
	case total <= upTo:
		return "manager", nil
	}
	return "director", nil
}

var readers = map[string]func(string) (string, error){
	"email-present": readEmail,
	"totals-add-up": readTotals,
	"paid-on-time":  readPaid,
	"approval-tier": readTier,
}

func TestPacks_EveryLabelIsWhatTheTextSays(t *testing.T) {
	if len(All()) != len(readers) {
		t.Fatalf("%d packs and %d readers: a pack without a reader has labels nobody checked", len(All()), len(readers))
	}
	for _, p := range All() {
		read := readers[p.Name]
		if read == nil {
			t.Fatalf("pack %s has no independent reader", p.Name)
		}
		checked := 0
		for seed := uint64(1); seed <= 40; seed++ {
			for _, r := range p.Rows(seed, 600).Rows {
				got, err := read(r.Text)
				if err != nil {
					t.Fatalf("%s seed %d row %s: %v", p.Name, seed, r.ID, err)
				}
				if got != r.Label {
					t.Fatalf("%s seed %d row %s is labelled %q but its text says %q:\n%s", p.Name, seed, r.ID, r.Label, got, r.Text)
				}
				checked++
			}
		}
		t.Logf("%s: %d labels re-derived from the text, all agree", p.Name, checked)
	}
}

// The cases a pack says it tests have to be in it.
func TestPacks_HoldTheHardCasesTheyClaim(t *testing.T) {
	has := func(name string, want func(text, label string) bool) {
		p, _ := Find(name)
		for _, r := range p.Rows(1, 600).Rows {
			if want(r.Text, r.Label) {
				return
			}
		}
		t.Errorf("%s: the first 600 rows hold no such case", name)
	}
	has("email-present", func(text, label string) bool { return label == "no" && strings.Contains(text, "@") })
	has("email-present", func(text, label string) bool { return label == "no" && strings.Contains(text, "www.") })
	has("totals-add-up", func(text, label string) bool { // off by one cent
		if label != "no" {
			return false
		}
		sum, total := 0, 0
		for _, line := range strings.Split(text, "\n") {
			if name, v, ok := strings.Cut(line, ": "); ok {
				c, _ := cents(v)
				if name == "Total" {
					total = c
				} else {
					sum += c
				}
			}
		}
		return sum-total == 1 || total-sum == 1
	})
	has("paid-on-time", func(text, label string) bool { // paid on the due date itself
		d := dateRE.FindAllString(text, -1)
		if label != "yes" || len(d) != 2 {
			return false
		}
		a, _ := readDate(d[0])
		b, _ := readDate(d[1])
		return a.Equal(b)
	})
	has("approval-tier", func(text, label string) bool { // exactly on a limit
		m := policyRE.FindStringSubmatch(text)
		return m != nil && label == "manager" && (m[5] == m[2] || m[5] == m[3])
	})
}

func TestPacks_RowsAreBalancedDistinctAndRepeatable(t *testing.T) {
	for _, p := range All() {
		rows := p.Rows(7, 600)
		data.Resolve(rows.Rows, p.Question)
		rep := data.CheckLabels(rows.Rows, p.Question)
		if rep.Found() || rep.Usable != 600 {
			t.Errorf("%s: the label check finds something in a pack: %+v", p.Name, rep)
		}
		per := 600 / len(p.Question.Names())
		for _, c := range rep.Counts {
			if c.Rows != per {
				t.Errorf("%s: %d rows labelled %s, want %d", p.Name, c.Rows, c.Label, per)
			}
		}
		again := p.Rows(7, 600)
		other := p.Rows(8, 600)
		same := 0
		for i := range rows.Rows {
			if rows.Rows[i].Text != again.Rows[i].Text || rows.Rows[i].ID != again.Rows[i].ID {
				t.Fatalf("%s: the same seed gave different rows", p.Name)
			}
			if rows.Rows[i].Text == other.Rows[i].Text {
				same++
			}
		}
		if same > 30 {
			t.Errorf("%s: seeds 7 and 8 share %d of 600 rows in place", p.Name, same)
		}
		// The first rows must not give the order of the labels away.
		first := map[string]int{}
		for _, r := range rows.Rows[:60] {
			first[r.Label]++
		}
		if len(first) != len(p.Question.Names()) {
			t.Errorf("%s: the first 60 rows hold only %v", p.Name, first)
		}
	}
	if _, err := Find("no-such-pack"); err == nil || !strings.Contains(err.Error(), "email-present") {
		t.Errorf("an unknown pack must be answered with the list: %v", err)
	}
}

// The made-up models have to be what they are said to be, or the
// demonstration teaches the wrong thing: A's probabilities are honest, B's
// are not.
func TestSim_AIsHonestAndBIsNot(t *testing.T) {
	p, _ := Find("approval-tier")
	rows := p.Rows(3, 6000)
	truth := map[string]string{}
	for _, r := range rows.Rows {
		truth[r.ID] = r.Label
	}
	a := check.Analyze(ExampleA.Answers(3, p.Question, rows.Rows, truth), rows, check.Options{})
	b := check.Analyze(ExampleB.Answers(3, p.Question, rows.Rows, truth), rows, check.Options{})
	if a.Calibration.Finding != "fits" {
		t.Errorf("example-a: %+v", a.Calibration)
	}
	if b.Calibration.Finding != "over" {
		t.Errorf("example-b: %+v", b.Calibration)
	}
	for _, an := range a.Review {
		if an.Label == an.Answer {
			t.Fatal("a row listed for review where label and answer agree")
		}
	}
}

// What the demonstration prints is described in the README. If it changes,
// the README has to change with it.
func TestDemo_ShowsWhatTheReadmeSaysItShows(t *testing.T) {
	rows, q, a, b := Demo()
	cmp := check.Compare(a, b, rows, check.Options{})
	if len(rows.Rows) != DemoRows+1 || q.Type != data.YesNo {
		t.Fatalf("%d rows, question %+v", len(rows.Rows), q)
	}
	if cmp.First.Verdict != check.Meets || cmp.First.Proven.Threshold != 0.95 {
		t.Errorf("example-a: %s at %+v, want MEETS at 0.95", cmp.First.Verdict, cmp.First.Proven)
	}
	if cmp.Second.Verdict == check.Meets {
		t.Errorf("example-b: %s; the demonstration needs one model that does not pass", cmp.Second.Verdict)
	}
	if cmp.First.Calibration.Finding != "fits" || cmp.Second.Calibration.Finding != "over" {
		t.Errorf("honesty: a %s, b %s", cmp.First.Calibration.Finding, cmp.Second.Calibration.Finding)
	}
	if cmp.Finding != check.FirstBetter {
		t.Errorf("comparison: %s", cmp.Finding)
	}
	if len(cmp.First.Labels.Conflicts) != 1 {
		t.Errorf("conflicting labels: %+v", cmp.First.Labels.Conflicts)
	}
	// The four spoiled labels must be among the rows where both models
	// disagree with the label: that list is how a person would find them.
	spoiled := map[string]bool{}
	for _, i := range []int{41, 187, 302, 855} {
		spoiled[rows.Rows[i].ID] = true
	}
	found := 0
	for _, r := range cmp.Review {
		if spoiled[r.ID] {
			found++
		}
	}
	t.Logf("%d of the 4 spoiled labels are among the %d rows where both models disagree with the label", found, cmp.ReviewTotal)
	if found < 3 {
		t.Errorf("only %d of the 4 spoiled labels were surfaced", found)
	}
}

// Two people who run the same pack with the same seed must get the same
// rows, or their results cannot be set side by side. The rows depend on Go's
// random number generator; if a new Go release changed what it produces,
// this fails and the pack needs a new name, not a silent change.
func TestPacks_RowsAreTheSameEverywhere(t *testing.T) {
	want := map[string]string{
		"email-present": "9888c0b88c206457",
		"totals-add-up": "ccfd31f6e0f4f148",
		"paid-on-time":  "bab8386c6d8fd1c0",
		"approval-tier": "bd7b32437a9604a0",
	}
	for _, p := range All() {
		h := sha256.New()
		for _, r := range p.Rows(1, 200).Rows {
			fmt.Fprintf(h, "%s\x00%s\x00%s\x00", r.ID, r.Text, r.Label)
		}
		if got := hex.EncodeToString(h.Sum(nil))[:16]; got != want[p.Name] {
			t.Errorf("%s: seed 1, 200 rows digest %s, want %s", p.Name, got, want[p.Name])
		}
	}
}
