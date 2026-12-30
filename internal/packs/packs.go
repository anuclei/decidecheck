// Package packs makes sets of rows whose correct answer is a matter of fact.
//
// A pack is a generator, not a file. Every row is built from parts, and its
// label is worked out from those same parts by arithmetic or by comparing
// dates, never by anyone's judgement. So a label cannot be wrong, and a new
// seed gives rows no model has seen before.
//
// What that buys is narrow: these packs show whether a model can read facts
// out of a text and apply a stated rule. They say nothing about questions
// of judgement (is this message rude, which team should handle it), which
// need rows a person has labelled.
package packs

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"time"

	"github.com/anuclei/decidecheck/internal/data"
)

// Pack is one generator.
type Pack struct {
	Name  string
	About string
	// Tests says, in a line, what a good result on the pack shows.
	Tests    string
	Question data.Question
	// make builds row i. want is the label the row must have, so that the
	// labels come out evenly divided.
	make func(r *rand.Rand, want string) string
}

// DefaultRows is how many rows a pack makes unless told otherwise: enough
// to prove a 5% ceiling for a model that is right about 97% of the time on
// the answers it accepts.
const DefaultRows = 600

// All lists the packs.
func All() []Pack {
	return []Pack{emailPresent, totalsAddUp, paidOnTime, approvalTier}
}

// Find returns the pack with a name.
func Find(name string) (Pack, error) {
	var names []string
	for _, p := range All() {
		if p.Name == name {
			return p, nil
		}
		names = append(names, p.Name)
	}
	return Pack{}, fmt.Errorf("there is no pack named %q. The packs are: %s", name, strings.Join(names, ", "))
}

// Rows makes count rows from a seed. The same seed and count always give
// the same rows.
func (p Pack) Rows(seed uint64, count int) *data.RowSet {
	r := rand.New(rand.NewPCG(seed, hash(p.Name)))
	names := p.Question.Names()
	set := &data.RowSet{Source: fmt.Sprintf("pack %s (seed %d)", p.Name, seed), TextColumn: "text", LabelColumn: "label", IDColumn: "id"}
	seen := map[string]bool{}
	for i := 0; i < count; i++ {
		want := names[i%len(names)]
		var text string
		// A pack never repeats a text: copies would overstate the evidence.
		for try := 0; ; try++ {
			text = p.make(r, want)
			if !seen[text] || try > 50 {
				break
			}
		}
		seen[text] = true
		set.Rows = append(set.Rows, data.Row{Text: text, RawLabel: want, Label: want})
	}
	r.Shuffle(len(set.Rows), func(i, j int) { set.Rows[i], set.Rows[j] = set.Rows[j], set.Rows[i] })
	for i := range set.Rows {
		set.Rows[i].ID = fmt.Sprintf("%s-%d-%d", p.Name, seed, i+1)
	}
	return set
}

func hash(s string) uint64 {
	var h uint64 = 1469598103934665603
	for _, c := range []byte(s) {
		h = (h ^ uint64(c)) * 1099511628211
	}
	return h
}

func pick[T any](r *rand.Rand, list []T) T { return list[r.IntN(len(list))] }

var (
	firstNames = []string{"Ana", "Ben", "Chidi", "Dana", "Emeka", "Farah", "Goran", "Hana", "Ivo", "Jun", "Kira", "Lars", "Mina", "Noor", "Omar", "Priya", "Quinn", "Rosa", "Sven", "Tess"}
	lastNames  = []string{"Abara", "Brandt", "Costa", "Dimitrov", "Eze", "Fischer", "Garcia", "Haddad", "Ito", "Jensen", "Kovacs", "Lund", "Moreau", "Novak", "Okafor", "Petrov", "Quist", "Rahman", "Silva", "Tanaka"}
	domains    = []string{"northfield.example", "harbour-tools.example", "linden.example", "pinecrest.example", "mail.riverside.example", "oakline.example"}
	products   = []string{"desk lamp", "standing desk", "office chair", "monitor arm", "label printer", "paper shredder", "whiteboard", "filing cabinet", "webcam", "headset"}
)

// --- email-present --------------------------------------------------------------

var emailPresent = Pack{
	Name:  "email-present",
	About: "Customer messages. Half contain an email address, half do not.",
	Tests: "finding one kind of detail in ordinary text, without being fooled by a web address or a social-media handle",
	Question: data.Question{Type: data.YesNo,
		Text: "The message contains an email address."},
	make: func(r *rand.Rand, want string) string {
		first, last := pick(r, firstNames), pick(r, lastNames)
		order := 10000 + r.IntN(89999)
		product := pick(r, products)
		openers := []string{
			fmt.Sprintf("Hello, my order %d for a %s has not arrived.", order, product),
			fmt.Sprintf("Hi, I would like to return the %s from order %d.", product, order),
			fmt.Sprintf("Good morning. The %s I received with order %d is damaged.", product, order),
			fmt.Sprintf("I was charged twice for order %d (%s).", order, product),
			fmt.Sprintf("Could you tell me when order %d will ship? It is a %s.", order, product),
		}
		var extra string
		if want == "yes" {
			local := []string{
				strings.ToLower(first) + "." + strings.ToLower(last),
				strings.ToLower(first[:1]) + strings.ToLower(last),
				strings.ToLower(first) + fmt.Sprint(10+r.IntN(89)),
				strings.ToLower(last) + "_" + strings.ToLower(first),
			}
			addr := pick(r, local) + "@" + pick(r, domains)
			extra = pick(r, []string{
				"You can reach me at " + addr + ".",
				"Please send the label to " + addr + ".",
				"My address for the receipt is " + addr + ", thank you.",
				"Reply to " + addr + " if you need anything else.",
				"Contact: " + addr,
			})
		} else {
			handle := strings.ToLower(first) + "_" + strings.ToLower(last[:3])
			extra = pick(r, []string{
				"You can reach me on the phone number on the account.",
				"Please send the label by post to the address on the order.",
				"I am " + "@" + handle + " on social media if that is easier.",
				"I already looked at www." + pick(r, domains) + "/help and found nothing.",
				"Please email me the receipt, you have my details on file.",
				"Call me after 5 pm on 555 01" + fmt.Sprint(10+r.IntN(89)) + ".",
			})
		}
		return pick(r, openers) + " " + extra + " " + pick(r, []string{"Thanks,", "Regards,", "Best,"}) + " " + first + " " + last
	},
}

// --- totals-add-up --------------------------------------------------------------

func money(cents int) string { return fmt.Sprintf("%d.%02d", cents/100, cents%100) }

var totalsAddUp = Pack{
	Name:  "totals-add-up",
	About: "Short invoices. In half, the line items add up to the stated total; in half, they do not.",
	Tests: "adding numbers it reads, including totals that are off by a small amount",
	Question: data.Question{Type: data.YesNo,
		Text: "The line items add up to the stated total."},
	make: func(r *rand.Rand, want string) string {
		items := []string{"Parts", "Labour", "Shipping", "Packaging", "Insurance", "Handling", "Service fee", "Materials"}
		r.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })
		n := 2 + r.IntN(4)
		var b strings.Builder
		fmt.Fprintf(&b, "Invoice %d\n", 1000+r.IntN(9000))
		sum := 0
		for i := 0; i < n; i++ {
			c := 500 + r.IntN(90000)
			sum += c
			fmt.Fprintf(&b, "%s: %s\n", items[i], money(c))
		}
		total := sum
		if want == "no" {
			off := pick(r, []int{1, 10, 100, 1000, 9, 90, 900})
			if r.IntN(2) == 0 && total > off {
				total -= off
			} else {
				total += off
			}
		}
		fmt.Fprintf(&b, "Total: %s", money(total))
		return b.String()
	},
}

// --- paid-on-time ---------------------------------------------------------------

func writeDate(r *rand.Rand, t time.Time) string {
	// No format that puts day and month as two bare numbers: 03/04 means two
	// different days to two different readers.
	return t.Format(pick(r, []string{"2 January 2006", "January 2, 2006", "2006-01-02", "2 Jan 2006"}))
}

var paidOnTime = Pack{
	Name:  "paid-on-time",
	About: "A due date and a payment date in one sentence each. Half were paid on or before the due date, half after.",
	Tests: "comparing two dates written in different styles, including a payment on the due date itself and one a day late",
	Question: data.Question{Type: data.YesNo,
		Text: "The payment was received on or before the due date."},
	make: func(r *rand.Rand, want string) string {
		due := time.Date(2024+r.IntN(3), time.Month(1+r.IntN(12)), 1+r.IntN(28), 0, 0, 0, 0, time.UTC)
		var gap int
		if want == "yes" {
			gap = -pick(r, []int{0, 0, 1, 2, 5, 9, 14, 30, 45})
		} else {
			gap = pick(r, []int{1, 1, 2, 3, 7, 10, 21, 35, 60})
		}
		paid := due.AddDate(0, 0, gap)
		inv := 1000 + r.IntN(9000)
		a := fmt.Sprintf(pick(r, []string{
			"Invoice %d was due on %s.",
			"The due date for invoice %d was %s.",
			"Invoice %d: payment due %s.",
		}), inv, writeDate(r, due))
		b := fmt.Sprintf(pick(r, []string{
			"Payment was received on %s.",
			"We received the payment on %s.",
			"The customer paid on %s.",
		}), writeDate(r, paid))
		if r.IntN(2) == 0 {
			return b + " " + a
		}
		return a + " " + b
	},
}

// --- approval-tier ----------------------------------------------------------------

var approvalTier = Pack{
	Name:  "approval-tier",
	About: "A purchase and the approval policy that applies to it. The policy's limits change from row to row, so the answer has to be read from the text.",
	Tests: "applying a rule stated in the text, including amounts that sit exactly on a limit",
	Question: data.Question{Type: data.Choice,
		Text: "Under the policy stated in the text, which approval does this purchase need?",
		Options: []data.Option{
			{Name: "standard", Description: "standard approval"},
			{Name: "manager", Description: "a manager's approval"},
			{Name: "director", Description: "a director's approval"},
		}},
	make: func(r *rand.Rand, want string) string {
		low := pick(r, []int{100, 250, 500, 1000}) * 100
		high := pick(r, []int{2000, 5000, 10000}) * 100
		var amount int
		switch want {
		case "standard":
			amount = pick(r, []int{low - 1, low - 100, low/2 + r.IntN(low/4), 100 + r.IntN(low-200)})
		case "manager":
			amount = pick(r, []int{low, high, low + 1, high - 1, low + r.IntN(high-low)})
		default:
			// "+ 1": an amount of exactly the upper limit needs a manager, not
			// a director.
			amount = pick(r, []int{high + 1, high + 100, high + 1 + r.IntN(high), 2*high + r.IntN(high)})
		}
		qty := 1 + r.IntN(9)
		return fmt.Sprintf("Policy: a purchase under %s needs standard approval. A purchase of %s or more, up to and including %s, needs a manager's approval. A purchase above %s needs a director's approval. Purchase: %d x %s, total %s.",
			money(low), money(low), money(high), money(high), qty, pick(r, products), money(amount))
	},
}

// Describe lists the packs for a person.
func Describe() string {
	var b strings.Builder
	list := All()
	sort.SliceStable(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	for _, p := range list {
		kind := "yes or no"
		if p.Question.Type == data.Choice {
			kind = strings.Join(p.Question.Names(), ", ")
		}
		fmt.Fprintf(&b, "%s\n  %s\n  Asks:  %s\n         (%s)\n  Tests: %s.\n\n", p.Name, fold(p.About, 2), fold(p.Question.Text, 9), kind, fold(p.Tests, 9))
	}
	return b.String()
}

// fold wraps text at 78 columns, indenting the lines after the first.
func fold(text string, indent int) string {
	var b strings.Builder
	col := indent
	for i, w := range strings.Fields(text) {
		if i > 0 {
			if col+1+len(w) > 78 {
				b.WriteString("\n" + strings.Repeat(" ", indent))
				col = indent
			} else {
				b.WriteByte(' ')
				col++
			}
		}
		b.WriteString(w)
		col += len(w)
	}
	return b.String()
}
