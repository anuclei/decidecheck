package check

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/anuclei/decidecheck/internal/data"
	"github.com/anuclei/decidecheck/internal/stats"
)

func pct(x float64) string {
	s := fmt.Sprintf("%.1f", 100*x)
	return strings.TrimSuffix(s, ".0") + "%"
}

// pct1 always shows one decimal, so a column of them lines up.
func pct1(x float64) string { return fmt.Sprintf("%.1f%%", 100*x) }

// pctUp writes a "not ruled out" figure, rounded up to a tenth of a percent.
// Rounded to the nearest, 5.04% reads "5.0%" beside a 5% ceiling it does not
// meet. A bound may be overstated by a hair; it may not be understated.
func pctUp(x float64) string {
	return fmt.Sprintf("%.1f%%", math.Ceil(1000*x-1e-9)/10)
}

func cut(t float64) string { return fmt.Sprintf("%.2f", t) }

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%s %s", comma(n), many)
}

func comma(n int) string {
	s := fmt.Sprint(n)
	if n < 0 {
		return s
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	return string(out)
}

// wrap breaks text into lines no wider than width. The first line starts at
// column first (what is already printed before it); later lines are indented
// by indent.
func wrap(text string, first, indent, width int) string {
	var b strings.Builder
	col := first
	pad := strings.Repeat(" ", indent)
	for i, w := range strings.Fields(text) {
		n := len([]rune(w))
		switch {
		case i == 0:
		case col+1+n > width:
			b.WriteString("\n" + pad)
			col = indent
		default:
			b.WriteByte(' ')
			col++
		}
		b.WriteString(w)
		col += n
	}
	return b.String()
}

type printer struct {
	w io.Writer
}

func (p printer) line(format string, args ...any) { fmt.Fprintf(p.w, format+"\n", args...) }
func (p printer) blank()                          { fmt.Fprintln(p.w) }
func (p printer) para(indent int, text string) {
	fmt.Fprintln(p.w, strings.Repeat(" ", indent)+wrap(text, indent, indent, 78))
}
func (p printer) item(label, text string) {
	const col = 17
	fmt.Fprintln(p.w, "  "+label+strings.Repeat(" ", col-2-len(label))+wrap(text, col, col, 78))
}

func scoreWord(a *Analysis) string {
	if a.ScoreKind == data.Confidence {
		return "confidence figure"
	}
	return "probability"
}

func questionLine(q data.Question) string {
	kind := "yes or no"
	if q.Type == data.Choice {
		kind = "one of: " + strings.Join(q.Names(), ", ")
	}
	if q.Text == "" {
		return "Answers:  " + kind
	}
	return "Question: " + q.Text + "  (" + kind + ")"
}

// ShownInText is how many rows of a review list the text report prints. The
// JSON holds all of them.
const ShownInText = 10

// WriteReport prints a report in plain words.
func WriteReport(w io.Writer, a *Analysis) {
	p := printer{w}
	who := a.Name
	if a.Host != "" {
		who += " at " + a.Host
	}
	head := fmt.Sprintf("%s: %s, %s answered", a.Source, plural(a.Rows, "row", "rows"), comma(a.Scored))
	if a.Failed > 0 {
		head += fmt.Sprintf(", %s failed", comma(a.Failed))
	}
	if a.Unlabelled > 0 {
		head += fmt.Sprintf(", %s left out for their label", comma(a.Unlabelled))
	}
	if a.Stale > 0 {
		head += fmt.Sprintf(", %s left out because the row's text has changed since the model was asked", comma(a.Stale))
	}
	if a.Unmatched > 0 {
		head += fmt.Sprintf(", %s left out because the file of rows has no row with that id", comma(a.Unmatched))
	}
	p.para(0, head)
	if who != a.Source {
		p.line("Model:    %s", who)
	}
	p.para(0, questionLine(a.Question))
	if a.MadeUp {
		p.para(0, "These answers are made up for the demonstration. No provider was asked.")
	}
	p.blank()

	ceiling := pct(a.MaxError)
	oneIn := fmt.Sprintf("%.0f", 1/(1-a.Sureness))
	asked := a.Scored + a.Failed
	switch a.Verdict {
	case Meets:
		c := a.Proven
		if c.Threshold > 0 {
			p.line("RESULT: MEETS your %s error ceiling at cut-off %s", ceiling, cut(c.Threshold))
			p.blank()
			p.item("What to do", fmt.Sprintf("Accept the model's answer when the %s it gives that answer is %s or higher. Send every other case to a person.", scoreWord(a), cut(c.Threshold)))
		} else {
			p.line("RESULT: MEETS your %s error ceiling with every answer accepted", ceiling)
			p.blank()
			p.item("What to do", "Every answer can be accepted. No cut-off is needed.")
		}
		p.item("What you get", fmt.Sprintf("%s of cases decided without a person (%s of %s). Of those, %s wrong (%s).",
			pct(float64(c.Accepted)/float64(asked)), comma(c.Accepted), comma(asked), wereWrong(c.Wrong), pct(c.ErrorRate)))
		sure := fmt.Sprintf("If the cases to come are like these rows, the share of accepted answers that are wrong stays at or under %s. The method behind that statement is wrong at most 1 time in %s. These rows rule out an error rate above %s.", ceiling, oneIn, pctUp(c.Upper))
		p.item("How sure", sure)
		if a.Look > 1 {
			p.item("Look "+strconv.Itoa(a.Look), "A result was shown for these answers before, when there were fewer. Each look after the first is held to a stricter bar, so the statement above holds however many times you add rows and look again.")
		}
		if a.Named {
			p.item("Caution", fmt.Sprintf("You named the cut-off, so it was tested alone. That is sound only if %s was chosen before anyone looked at these rows.", cut(c.Threshold)))
		}
	case Unproven:
		p.line("RESULT: UNPROVEN at a %s error ceiling", ceiling)
		p.blank()
		c := a.Looks
		where := "With every answer accepted"
		if c.Threshold > 0 {
			where = "At cut-off " + cut(c.Threshold)
		}
		p.item("What it means", fmt.Sprintf("%s the model was wrong on %s of %s accepted answers (%s), which is under your ceiling. But this few rows cannot rule out an error rate up to %s.",
			where, comma(c.Wrong), comma(c.Accepted), pct(c.ErrorRate), pctUp(c.Upper)))
		if a.RowsNeeded > 0 {
			p.item("What to do", fmt.Sprintf("Label more rows: about %s in total would settle it, if the model keeps performing as it did here. That number is an estimate.", comma(a.RowsNeeded)))
		} else {
			p.item("What to do", "Label more rows, though it may take a great many: the error rate seen is close to your ceiling, and the closer the two are the more rows it takes to tell them apart.")
		}
	case Exceeds:
		p.line("RESULT: EXCEEDS your %s error ceiling", ceiling)
		p.blank()
		msg := fmt.Sprintf("At no cut-off with at least %d accepted answers was the error rate at or under %s.", LooksMinRows, ceiling)
		if top := mostConfident(a.Points); top != nil {
			where := "With every answer accepted"
			if top.Threshold > 0 {
				where = fmt.Sprintf("Even at %s or above", cut(top.Threshold))
			}
			msg += fmt.Sprintf(" %s, %s of %s answers were wrong (%s).", where, comma(top.Wrong), comma(top.Accepted), pct(top.ErrorRate))
		}
		p.item("What it means", msg)
		p.item("What to do", "More rows will not change this. A different model, a clearer question or a higher ceiling might.")
	case TooFew:
		p.line("RESULT: TOO FEW ROWS to prove a %s error ceiling", ceiling)
		p.blank()
		p.item("What it means", fmt.Sprintf("A %s ceiling cannot be proven from fewer than %s accepted answers, even if none of them is wrong. This file has %s.", ceiling, comma(a.MinRows), comma(a.Scored)))
		p.item("What to do", "Label more rows and run this again. The sections below are still worth reading.")
	}
	if a.Changed != nil {
		p.item("Caution", fmt.Sprintf("%s changed after the model answered, %s of them to the model's own answer. Labels corrected with the model's help make the model look better than it is. See below.",
			plural(a.Changed.Count, "label was", "labels were"), comma(a.Changed.NowAgree)))
	}
	if a.Failed > 0 {
		var why []string
		for code, n := range a.FailedWhy {
			why = append(why, fmt.Sprintf("%s: %d", code, n))
		}
		sort.Strings(why)
		p.item("Failures", fmt.Sprintf("%s got no usable answer (%s). They are counted as sent to a person, never as accepted.", plural(a.Failed, "row", "rows"), strings.Join(why, ", ")))
	}
	if a.NotAsked > 0 {
		p.item("Not asked", fmt.Sprintf("%s in the file have no answer yet. Run again to continue.", plural(a.NotAsked, "row", "rows")))
	}

	// --- All answers ---------------------------------------------------------
	p.blank()
	p.line("All answers")
	if a.Scored == 0 {
		p.para(2, "No row was answered and scored.")
	} else {
		p.para(2, fmt.Sprintf("%s of %s right (%s; the true rate is between %s and %s).",
			comma(a.Accuracy.Count), comma(a.Accuracy.Of), pct(a.Accuracy.Rate), pct(a.Accuracy.Low), pct(a.Accuracy.High)))
		base := fmt.Sprintf("Answering \"%s\" every time would be right on %s of these rows.", a.BaselineLabel, pct(a.BaselineShare))
		if a.Accuracy.Low <= a.BaselineShare {
			base += " These rows do not show the model doing better than that."
		}
		p.para(2, base)
	}

	// --- Confidence ----------------------------------------------------------
	p.blank()
	p.line("Is its probability honest?")
	c := a.Calibration
	if c.Why != "" {
		p.para(2, "Not assessed: "+c.Why+".")
	} else {
		say := fmt.Sprintf("On average it gave its answers a probability of %s and was right %s of the time (%s of %s).", pct(c.Claimed), pct(c.Right.Rate), comma(c.Right.Count), comma(c.Right.Of))
		switch c.Finding {
		case "over":
			say += fmt.Sprintf(" It is overconfident: the rows put its real rate between %s and %s.", pct(c.Right.Low), pct(c.Right.High))
		case "under":
			say += fmt.Sprintf(" It is underconfident: the rows put its real rate between %s and %s.", pct(c.Right.Low), pct(c.Right.High))
		default:
			say += " The rows fit that claim."
		}
		p.para(2, say)
		flagged := false
		for _, b := range c.Bins {
			mark := ""
			switch b.Off {
			case "over":
				mark, flagged = "  * claims too much", true
			case "under":
				mark, flagged = "  * claims too little", true
			}
			p.line("    said %s to %s  %7s %-4s  %6s right%s", cut(b.From), cut(b.To), comma(b.Rows), rowWord(b.Rows), pct1(float64(b.Right)/float64(b.Rows)), mark)
		}
		if flagged {
			p.para(2, "* In this band the share it got right cannot be squared with the probabilities it gave.")
		}
	}

	// --- Cut-offs --------------------------------------------------------------
	if len(a.Points) > 1 {
		p.blank()
		p.line("Cut-offs examined")
		p.line("    cut-off  accepted  wrong  error rate  not ruled out  proven")
		for _, pt := range a.Points {
			name := cut(pt.Threshold)
			if pt.Threshold == 0 {
				name = " all"
			}
			proven, mark := "no", ""
			if pt.Proven {
				proven = "yes"
			}
			if a.Proven != nil && pt.Threshold == a.Proven.Threshold {
				mark = "  <"
			}
			if pt.Accepted == 0 {
				p.line("    %7s  %8s  %5s  %10s  %13s  %s", name, "0", "-", "-", "-", proven)
				continue
			}
			p.line("    %7s  %8s  %5s  %10s  %13s  %s%s", name, comma(pt.Accepted), comma(pt.Wrong), pct1(pt.ErrorRate), pctUp(pt.Upper), proven, mark)
		}
		note := fmt.Sprintf("\"Not ruled out\" is the highest error rate these rows leave open. A cut-off is proven when that is at or under %s. %s cut-offs are examined together, so each is held to a stricter bar than one examined alone.", ceiling, strings.ToUpper(numberWord(len(a.Points))[:1])+numberWord(len(a.Points))[1:])
		if a.Look > 1 {
			note += fmt.Sprintf(" This is look %d at these answers, which raises the bar again.", a.Look)
		}
		p.para(2, note)
	}

	// --- Labels ----------------------------------------------------------------
	if a.Labels != nil && a.Labels.Found() {
		p.blank()
		p.line("Your labels")
		writeLabelFindings(p, a.Labels)
	}
	if a.Changed != nil {
		p.blank()
		p.line("Labels changed since the model answered")
		p.para(2, fmt.Sprintf("%s. With the labels as they were, the model was right on %s of %s (%s).",
			plural(a.Changed.Count, "label is different now", "labels are different now"), comma(a.Changed.Before.Count), comma(a.Changed.Before.Of), pct(a.Changed.Before.Rate)))
		p.para(2, "Rows: "+ids(a.Changed.IDs, 2*ShownInText))
	}
	if a.ReviewTotal > 0 {
		p.blank()
		p.line("Worth a second look")
		p.para(2, fmt.Sprintf("On %s the model gave a different answer than your label, with a probability of %s or higher. This does not mean the label is wrong. It is where to look first.",
			plural(a.ReviewTotal, "row", "rows"), cut(a.ReviewAt)))
		for i, r := range a.Review {
			if i == ShownInText {
				break
			}
			p.line("%s", clip(fmt.Sprintf("    %s: you said %s, it said %s (%s)", r.ID, r.Label, r.Answer, cut(r.Score)), 78))
			if r.Snippet != "" {
				p.line("%s", clip("      "+r.Snippet, 78))
			}
		}
		if a.ReviewTotal > ShownInText {
			p.line("    and %s more (all of them with --json)", comma(a.ReviewTotal-ShownInText))
		}
	}
	if len(a.Notes) > 0 {
		p.blank()
		p.line("Read this file as")
		for _, n := range a.Notes {
			p.para(2, n)
		}
	}
}

func numberWord(n int) string {
	words := []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"}
	if n >= 0 && n < len(words) {
		return words[n]
	}
	return strconv.Itoa(n)
}

func rowWord(n int) string {
	if n == 1 {
		return "row"
	}
	return "rows"
}

func wereWrong(n int) string {
	if n == 1 {
		return "1 was"
	}
	return comma(n) + " were"
}

func clip(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// mostConfident is the highest cut-off that still accepts enough rows to
// speak about.
func mostConfident(points []stats.CutPoint) *stats.CutPoint {
	var top *stats.CutPoint
	for i := range points {
		if points[i].Accepted >= LooksMinRows && (top == nil || points[i].Threshold > top.Threshold) {
			top = &points[i]
		}
	}
	return top
}

func ids(list []string, max int) string {
	if len(list) <= max {
		return strings.Join(list, ", ")
	}
	return strings.Join(list[:max], ", ") + fmt.Sprintf(" and %s more", comma(len(list)-max))
}

func writeLabelFindings(p printer, r *data.LabelReport) {
	if len(r.Conflicts) > 0 {
		p.para(2, fmt.Sprintf("%s the same text with different labels. At least one label in each is wrong, whatever any model says:",
			plural(len(r.Conflicts), "group of rows has", "groups of rows have")))
		for i, c := range r.Conflicts {
			if i == 10 {
				p.line("    and %s more", comma(len(r.Conflicts)-10))
				break
			}
			p.line("    %s  (labelled %s)", ids(c.IDs, 6), strings.Join(c.Labels, " and "))
		}
	}
	if r.Copies > 0 {
		p.para(2, fmt.Sprintf("%s an exact copy of an earlier row. Copies make a result look more certain than it is: the arithmetic treats every row as a separate case.",
			plural(r.Copies, "row is", "rows are")))
	}
	if len(r.UnknownLabel) > 0 {
		seen, list := map[string]bool{}, []string{}
		for _, u := range r.UnknownLabel {
			if !seen[u.Label] && len(list) < 5 {
				seen[u.Label] = true
				list = append(list, fmt.Sprintf("%q", u.Label))
			}
		}
		p.para(2, fmt.Sprintf("%s a label that is not one of the answers (such as %s). They are left out.",
			plural(len(r.UnknownLabel), "row has", "rows have"), strings.Join(list, ", ")))
	}
	if len(r.EmptyLabel) > 0 {
		p.para(2, fmt.Sprintf("%s: %s.", plural(len(r.EmptyLabel), "row has no label and is left out", "rows have no label and are left out"), ids(r.EmptyLabel, 8)))
	}
	if len(r.EmptyText) > 0 {
		p.para(2, fmt.Sprintf("%s: %s.", plural(len(r.EmptyText), "row has no text and is left out", "rows have no text and are left out"), ids(r.EmptyText, 8)))
	}
	if len(r.DuplicateIDs) > 0 {
		p.para(2, fmt.Sprintf("%s used on more than one row: %s. Rows are told apart by id, so give each its own.", plural(len(r.DuplicateIDs), "id is", "ids are"), ids(r.DuplicateIDs, 8)))
	}
	if len(r.Missing) > 0 {
		p.para(2, fmt.Sprintf("No row has the label %s. The result says nothing about cases where that is the right answer.", quoted(r.Missing)))
	}
}

func quoted(list []string) string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(out, " or ")
}

// WriteLabels prints what a file of rows shows without any model.
func WriteLabels(w io.Writer, source string, q data.Question, r *data.LabelReport) {
	p := printer{w}
	p.line("%s: %s, %s usable", source, plural(r.Rows, "row", "rows"), comma(r.Usable))
	p.para(0, questionLine(q))
	p.blank()
	if r.Found() {
		p.line("RESULT: SOMETHING TO FIX OR REVIEW")
		p.blank()
		writeLabelFindings(p, r)
	} else {
		p.line("RESULT: NOTHING FOUND")
		p.blank()
		p.para(2, "No row contradicts another, every label is one of the answers and every answer has rows. This does not show the labels are right: only a person who knows the cases can.")
	}
	p.blank()
	p.line("How the labels divide")
	for _, c := range r.Counts {
		share := 0.0
		if r.Usable > 0 {
			share = float64(c.Rows) / float64(r.Usable)
		}
		p.line("    %-24s %8s %-4s  %6s", c.Label, comma(c.Rows), rowWord(c.Rows), pct1(share))
	}
	if r.Usable > 0 {
		p.para(2, fmt.Sprintf("A model that answered \"%s\" every time would be right on %s of these rows. Keep that number in mind when you read an accuracy.", r.Majority, pct(r.MajorityShare)))
	}
}

// WriteComparison prints two models side by side.
func WriteComparison(w io.Writer, c *Comparison) {
	p := printer{w}
	a, b := c.First, c.Second
	p.line("%s and %s on the same rows: %s both answered", a.Name, b.Name, plural(c.Shared, "row", "rows"))
	if a.MadeUp || b.MadeUp {
		p.para(0, "These answers are made up for the demonstration. No provider was asked.")
	}
	p.blank()
	switch c.Finding {
	case CannotTell:
		p.line("RESULT: TOO FEW SHARED ROWS to compare")
		p.blank()
		p.para(2, fmt.Sprintf("The two files share %s that both models answered. A comparison needs at least %d.", plural(c.Shared, "row", "rows"), CompareMinRows))
	case NoDifference:
		p.line("RESULT: NO DETECTABLE DIFFERENCE on these rows")
	case FirstBetter:
		p.line("RESULT: %s was right more often on these rows", a.Name)
	case SecondBetter:
		p.line("RESULT: %s was right more often on these rows", b.Name)
	}
	if c.Finding != CannotTell {
		p.blank()
		p.item("The split", fmt.Sprintf("Both right on %s, both wrong on %s. Only %s right on %s; only %s right on %s.",
			comma(c.BothRight), comma(c.BothWrong), a.Name, comma(c.OnlyFirst), b.Name, comma(c.OnlySecond)))
		chance := fmt.Sprintf("Two models that are equally often right would split at least this unevenly %s of the time.", pctSmall(c.P))
		if c.Finding == NoDifference {
			chance += " That is too often to call one better."
		} else {
			chance += " That is rare enough to call the difference real, on rows like these."
		}
		p.item("By chance?", chance)
		p.item("Caution", "This is about these rows and this question. It says nothing about which model is better in general.")
	}
	if !c.SameQuestion {
		p.item("Caution", "The two files were not asked the same question in the same words. A difference may come from the wording.")
	}
	if c.LabelsDiffer > 0 {
		p.item("Left out", fmt.Sprintf("%s the two files hold different labels for.", plural(c.LabelsDiffer, "row", "rows")))
	}
	p.blank()
	p.line("Side by side")
	p.line("    %-28s %-24s %s", "", clip(a.Name, 24), clip(b.Name, 24))
	p.line("    %-28s %-24s %s", "right, of all answered", acc(a), acc(b))
	p.line("    %-28s %-24s %s", "result at a "+pct(a.MaxError)+" ceiling", a.Verdict, b.Verdict)
	p.line("    %-28s %-24s %s", "proven cut-off", provenCut(a), provenCut(b))
	p.line("    %-28s %-24s %s", "decided without a person", provenShare(a), provenShare(b))
	p.line("    %-28s %-24s %s", "probability honest?", honesty(a), honesty(b))
	if c.ReviewTotal > 0 {
		p.blank()
		p.line("Worth a second look")
		p.para(2, fmt.Sprintf("On %s both models gave the same answer and your label says otherwise. Two models agreeing does not make them right, but these are the first labels to check.",
			plural(c.ReviewTotal, "row", "rows")))
		for i, r := range c.Review {
			if i == ShownInText {
				break
			}
			p.line("%s", clip(fmt.Sprintf("    %s: you said %s, both said %s", r.ID, r.Label, r.Answer), 78))
			if r.Snippet != "" {
				p.line("%s", clip("      "+r.Snippet, 78))
			}
		}
		if c.ReviewTotal > ShownInText {
			p.line("    and %s more (all of them with --json)", comma(c.ReviewTotal-ShownInText))
		}
	}
}

func pctSmall(x float64) string {
	if x < 0.001 {
		return "less than 0.1%"
	}
	return pct(x)
}

func acc(a *Analysis) string {
	return fmt.Sprintf("%s (%s of %s)", pct1(a.Accuracy.Rate), comma(a.Accuracy.Count), comma(a.Accuracy.Of))
}

func provenCut(a *Analysis) string {
	switch {
	case a.Proven == nil:
		return "none"
	case a.Proven.Threshold == 0:
		return "none needed"
	}
	return cut(a.Proven.Threshold)
}

func provenShare(a *Analysis) string {
	if a.Proven == nil {
		return "-"
	}
	return pct1(float64(a.Proven.Accepted) / float64(a.Scored+a.Failed))
}

func honesty(a *Analysis) string {
	switch {
	case a.Calibration.Why != "":
		return "not assessed"
	case a.Calibration.Finding == "over":
		return "overconfident"
	case a.Calibration.Finding == "under":
		return "underconfident"
	}
	return "fits"
}
