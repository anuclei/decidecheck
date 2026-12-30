package packs

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/anuclei/decidecheck/internal/data"
)

// Sim is a made-up model: it knows the correct answer and gets it wrong on
// purpose, at a rate that follows from the probability it states. It exists
// for the built-in demonstration and for the tests, where the truth about a
// model has to be known to check what a report says about it. It is not a
// model of any real provider.
type Sim struct {
	Name string
	// Sharp sets how confident the model usually is: smaller is more
	// confident. 0.1 gives a model that states 0.95 or more two times in three.
	Sharp float64
	// Over is how much worse it is than it claims: its chance of being wrong
	// is Over times (1 - the probability it states). 1 is honest.
	Over float64
}

// The two models of the demonstration.
var (
	ExampleA = Sim{Name: "example-a", Sharp: 0.1, Over: 1}
	ExampleB = Sim{Name: "example-b", Sharp: 0.1, Over: 3}
)

// Answer gives the model's answer to a row whose correct answer is truth.
func (s Sim) Answer(r *rand.Rand, q data.Question, truth string) (answer string, probs map[string]float64) {
	names := q.Names()
	k := float64(len(names))
	// The probability it will state for its own answer, between 1/k and 1.
	stated := 1/k + (1-1/k)*math.Pow(r.Float64(), s.Sharp)
	if stated > 0.999 {
		stated = 0.999
	}
	wrongChance := math.Min(s.Over*(1-stated), 1-1/k)
	answer = truth
	if r.Float64() < wrongChance {
		others := make([]string, 0, len(names)-1)
		for _, n := range names {
			if n != truth {
				others = append(others, n)
			}
		}
		answer = others[r.IntN(len(others))]
	}
	probs = map[string]float64{}
	for _, n := range names {
		if n == answer {
			probs[n] = stated
		} else {
			probs[n] = (1 - stated) / (k - 1)
		}
	}
	return answer, probs
}

// Answers gives the model's answers to a whole set of rows. truth holds each
// row's correct answer by id; the row's own label is recorded beside the
// answer, as a real run does, and may differ from the truth.
func (s Sim) Answers(seed uint64, q data.Question, rows []data.Row, truth map[string]string) *data.AnswerSet {
	r := rand.New(rand.NewPCG(seed, hash(s.Name)))
	set := &data.AnswerSet{
		Source: s.Name,
		Header: data.Header{Version: data.FormatVersion, Question: q, Model: s.Name, Name: s.Name, MadeUp: true},
	}
	for _, row := range rows {
		ans, probs := s.Answer(r, q, truth[row.ID])
		p := probs[ans]
		set.Answers = append(set.Answers, data.Answer{ID: row.ID, Label: row.Label, Answer: ans, Score: &p, Kind: data.Probability, Probs: probs, Model: s.Name})
	}
	return set
}

// DemoRows is the size of the demonstration.
const DemoRows = 1000

// Demo builds the rows and the two sets of answers the demonstration shows.
// A few labels are deliberately spoiled, the way real files are, so the
// report has something to say about them: four rows carry the wrong label,
// and one row appears twice with different labels.
func Demo() (rows *data.RowSet, q data.Question, a, b *data.AnswerSet) {
	const seed = 1
	p := paidOnTime
	rows = p.Rows(seed, DemoRows)
	q = p.Question
	truth := map[string]string{}
	for _, r := range rows.Rows {
		truth[r.ID] = r.Label
	}
	flip := func(l string) string {
		if l == "yes" {
			return "no"
		}
		return "yes"
	}
	for _, i := range []int{41, 187, 302, 855} {
		rows.Rows[i].Label = flip(rows.Rows[i].Label)
		rows.Rows[i].RawLabel = rows.Rows[i].Label
	}
	twin := rows.Rows[77]
	twin.ID = fmt.Sprintf("paid-on-time-1-%d", DemoRows+1)
	truth[twin.ID] = truth[rows.Rows[77].ID]
	twin.Label = flip(twin.Label)
	twin.RawLabel = twin.Label
	rows.Rows = append(rows.Rows, twin)
	rows.Source = "demo rows"
	a = ExampleA.Answers(seed, q, rows.Rows, truth)
	b = ExampleB.Answers(seed, q, rows.Rows, truth)
	return rows, q, a, b
}
