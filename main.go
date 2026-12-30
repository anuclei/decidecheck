// Command decidecheck tells you how far to trust a decision model's answers
// on your own cases: how often it is right, whether the probabilities it
// gives are honest, and above which probability its answers can be accepted
// without a person looking.
package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/anuclei/decidecheck/internal/check"
	"github.com/anuclei/decidecheck/internal/data"
	"github.com/anuclei/decidecheck/internal/packs"
	"github.com/anuclei/decidecheck/internal/stats"
)

const usage = `decidecheck tells you how far to trust a decision model on your own cases.

You bring rows you have already judged yourself. It asks a model the same
question about each one and reports how often the model was right, whether
the probabilities it gives are honest, and the cut-off above which its
answers can be accepted without a person looking.

Usage:
  decidecheck demo
  decidecheck plan   [--max-error 5%]
  decidecheck labels ROWS
  decidecheck run    ROWS --endpoint URL --model NAME --question "..."
  decidecheck scan   ANSWERS [--rows ROWS]
  decidecheck compare ANSWERS ANSWERS [--rows ROWS]
  decidecheck pack   list | rows NAME | run NAME --endpoint URL --model NAME
  decidecheck help | version

demo     shows a full report from made-up answers. Nothing is sent anywhere.
plan     says how many labelled rows a result will need, before you label any.
labels   checks a file of rows for labels that contradict each other. No model.
run      asks a model about every row, saves its answers and prints the report.
scan     prints the report for answers already saved, or for a spreadsheet you
         kept of what a model answered. Nothing is sent anywhere.
compare  sets two models' answers to the same rows side by side.
pack     makes rows whose correct answer is a matter of fact, to try a model on.

ROWS is a CSV file with a header row, or a file of one JSON object per line.
It needs the text to judge and the correct answer:
  text,label
  "Where is my refund?",billing
The columns may also be called state / input / message and expected / truth;
name others with --text-col and --label-col. An id column is used if present.

ANSWERS is a file run saved, or a CSV you kept yourself with the columns
label, answer and (if you have it) probability.

Asking a model (run, pack run):
  --endpoint URL     where the model answers. https only, except for a model
                     on this computer (http://localhost:11434 for example)
  --model NAME       the model to ask
  --question "..."   what to ask about every row. For a yes/no question write
                     a statement that is true or false: "The customer is
                     asking for a refund."
  --yes-no           the answer is yes or no
  --options a,b,c    the answers a row can have
  --option NAME=WHAT one answer with a description of when it applies;
                     repeatable. Without any of these three, the answers are
                     read from your labels.
  --save FILE        where answers are saved as they arrive (default: a file
                     named after ROWS and the model, in the current folder).
                     Run the same command again to continue, or after adding
                     rows: only rows without an answer are sent.
  --limit N          ask about only the first N rows, to try things out
  --parallel N       requests at once (default 4)
  --header "N: v"    an extra request header some providers need; repeatable
  --name NAME        what reports call this model (default: its model name)
The key is read from the environment variable DECIDECHECK_API_KEY, never from
a flag. A model on this computer needs none. To set it without leaving it in
your shell history:  read -rs DECIDECHECK_API_KEY && export DECIDECHECK_API_KEY

Reading a result (run, scan, compare, pack run):
  --max-error 5%     the share of accepted answers you can live with being
                     wrong (default 5%)
  --sure 95%         how sure the result must be (default 95%)
  --cut-off 0.9      test the one cut-off you already use, instead of finding
                     one. Needs fewer rows. Sound only if you chose it before
                     looking at these rows.
  --json             print everything as JSON

Results:
  MEETS         the rows prove a cut-off that keeps errors under your ceiling
  UNPROVEN      it looks good, but the rows are too few to rule out worse
  EXCEEDS       even its most confident answers are wrong too often
  TOO FEW ROWS  no result is possible from this few rows

Looking again: after UNPROVEN you can label more rows and run again. Each
later look at answers that have grown is held to a stricter bar, so that
looking again cannot turn luck into proof. The answers file keeps count.

Exit status: 0 the result is MEETS (labels: nothing found; compare: it ran);
1 any other result, or something was found, or nothing was read; 2 it could
not run.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// failure is an error that could not let the command run: exit 2.
type failure struct{ msg string }

func (f failure) Error() string { return f.msg }

func fail(format string, args ...any) error { return failure{fmt.Sprintf(format, args...)} }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var (
		code int
		err  error
	)
	switch cmd, rest := args[0], args[1:]; cmd {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	case "version", "--version":
		fmt.Fprintln(stdout, "decidecheck", version())
		return 0
	case "demo":
		code, err = cmdDemo(rest, stdout)
	case "plan":
		code, err = cmdPlan(rest, stdout)
	case "labels":
		code, err = cmdLabels(rest, stdout)
	case "run":
		code, err = cmdRun(rest, stdout, stderr)
	case "scan":
		code, err = cmdScan(rest, stdout)
	case "compare":
		code, err = cmdCompare(rest, stdout)
	case "pack":
		code, err = cmdPack(rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "decidecheck: there is no command %q. Run: decidecheck help\n", cmd)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "decidecheck: %v\n", err)
		return 2
	}
	return code
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "(built from source)"
}

// --- Flags ----------------------------------------------------------------------

type list []string

func (l *list) String() string     { return strings.Join(*l, ", ") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

// share reads "5%", "0.05" or "5" as the same thing.
type share struct {
	v   float64
	set bool
	// small: the value is expected to be a small share (an error ceiling),
	// so a bare number between 0.2 and 1 is ambiguous.
	small bool
}

func (s *share) String() string { return strconv.FormatFloat(s.v, 'g', -1, 64) }
func (s *share) Set(in string) error {
	t := strings.TrimSpace(in)
	pct := strings.HasSuffix(t, "%")
	v, err := strconv.ParseFloat(strings.TrimSuffix(t, "%"), 64)
	if err != nil {
		return fmt.Errorf("%q is not a number", in)
	}
	// "5%" and "5" are five in a hundred; "0.05" is the same as a fraction.
	// A bare number between 0.2 and 1 could be either a large fraction or a
	// small percentage (0.5 for half a percent), and guessing wrong would
	// change the result without anyone noticing, so it is refused.
	switch {
	case pct || v >= 1:
		v /= 100
	case s.small && v > 0.2:
		return fmt.Errorf("%q could mean %g%% or %g%%; write it with a %% sign", in, v, 100*v)
	}
	s.v, s.set = v, true
	return nil
}

// common are the flags several commands share.
type common struct {
	fs       *flag.FlagSet
	maxError share
	sure     share
	cutOff   string
	jsonOut  bool
	rows     string
	cols     data.Columns
	// asking a model
	endpoint, model, question, save, name string
	options                               string
	option, headers                       list
	yesNo                                 bool
	limit, parallel                       int
}

func newFlags(name string, reading, asking, rowsFlag bool) *common {
	c := &common{fs: flag.NewFlagSet(name, flag.ContinueOnError)}
	c.fs.SetOutput(io.Discard)
	c.fs.StringVar(&c.cols.Text, "text-col", "", "")
	c.fs.StringVar(&c.cols.Label, "label-col", "", "")
	c.fs.StringVar(&c.cols.ID, "id-col", "", "")
	c.fs.BoolVar(&c.jsonOut, "json", false, "")
	if reading {
		c.maxError.v, c.sure.v, c.maxError.small = 0.05, 0.95, true
		c.fs.Var(&c.maxError, "max-error", "")
		c.fs.Var(&c.sure, "sure", "")
		c.fs.StringVar(&c.cutOff, "cut-off", "", "")
	}
	if rowsFlag {
		c.fs.StringVar(&c.rows, "rows", "", "")
	}
	c.fs.BoolVar(&c.yesNo, "yes-no", false, "")
	c.fs.StringVar(&c.options, "options", "", "")
	c.fs.Var(&c.option, "option", "")
	if asking {
		c.fs.StringVar(&c.endpoint, "endpoint", "", "")
		c.fs.StringVar(&c.model, "model", "", "")
		c.fs.StringVar(&c.question, "question", "", "")
		c.fs.StringVar(&c.save, "save", "", "")
		c.fs.StringVar(&c.name, "name", "", "")
		c.fs.Var(&c.headers, "header", "")
		c.fs.IntVar(&c.limit, "limit", 0, "")
		c.fs.IntVar(&c.parallel, "parallel", 4, "")
	}
	return c
}

// parse reads flags wherever they stand among the file names.
func (c *common) parse(args []string, want int, what string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if err := c.fs.Parse(args); err != nil {
			return nil, fail("%v. Run: decidecheck help", err)
		}
		rest := c.fs.Args()
		if len(rest) == 0 {
			break
		}
		pos, args = append(pos, rest[0]), rest[1:]
	}
	if len(pos) != want {
		return nil, fail("%s. Run: decidecheck help", what)
	}
	return pos, nil
}

func (c *common) reading() (check.Options, error) {
	o := check.Options{MaxError: c.maxError.v, Sureness: c.sure.v}
	if o.MaxError <= 0 || o.MaxError > 0.5 {
		return o, fail("--max-error must be above 0 and at most 50%%. For five in a hundred write 5%%")
	}
	if o.Sureness < 0.8 || o.Sureness > 0.999 {
		return o, fail("--sure must be between 80%% and 99.9%%")
	}
	if c.cutOff != "" {
		v, err := strconv.ParseFloat(c.cutOff, 64)
		if err != nil || v < 0 || v > 1 {
			return o, fail("--cut-off must be a probability between 0 and 1, such as 0.9")
		}
		o.CutOff = &v
	}
	return o, nil
}

// question builds the question from the flags, or from the labels when the
// person named no answers.
func (c *common) buildQuestion(rows []data.Row) (data.Question, string, error) {
	text := strings.TrimSpace(c.question)
	var opts []data.Option
	for _, n := range strings.Split(c.options, ",") {
		if n = strings.TrimSpace(n); n != "" {
			opts = append(opts, data.Option{Name: n})
		}
	}
	for _, o := range c.option {
		name, desc, _ := strings.Cut(o, "=")
		if name = strings.TrimSpace(name); name != "" {
			opts = append(opts, data.Option{Name: name, Description: strings.TrimSpace(desc)})
		}
	}
	switch {
	case c.yesNo && len(opts) > 0:
		return data.Question{}, "", fail("give --yes-no or a list of answers, not both")
	case c.yesNo:
		return data.Question{Type: data.YesNo, Text: text}, "", nil
	case len(opts) == 1:
		return data.Question{}, "", fail("a question needs at least two answers")
	case len(opts) > 1:
		seen := map[string]bool{}
		for _, o := range opts {
			k := strings.ToLower(o.Name)
			if seen[k] {
				return data.Question{}, "", fail("the answer %q is listed twice", o.Name)
			}
			seen[k] = true
		}
		return data.Question{Type: data.Choice, Text: text, Options: opts}, "", nil
	}
	q, err := data.InferQuestion(text, rows)
	if err != nil {
		return q, "", fail("%v", err)
	}
	note := "Answers read from your labels: " + strings.Join(q.Names(), ", ") + "."
	if q.Type == data.YesNo {
		note = "Read your labels as yes or no."
	}
	return q, note, nil
}

func emit(stdout io.Writer, v any) error {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func exitFor(a *check.Analysis) int {
	if a.Verdict == check.Meets {
		return 0
	}
	return 1
}

// --- demo -------------------------------------------------------------------------

func cmdDemo(args []string, stdout io.Writer) (int, error) {
	c := newFlags("demo", false, false, false)
	if _, err := c.parse(args, 0, "demo takes no file"); err != nil {
		return 0, err
	}
	rows, _, a, b := packs.Demo()
	cmp := check.Compare(a, b, rows, check.Options{})
	if c.jsonOut {
		return 0, emit(stdout, cmp)
	}
	fmt.Fprintln(stdout, "This is a demonstration. The rows and both models are made up, and nothing")
	fmt.Fprintln(stdout, "was sent anywhere. Four labels were spoiled on purpose and one row appears")
	fmt.Fprintln(stdout, "twice with different labels, so you can see how a report shows that.")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, strings.Repeat("=", 78))
	check.WriteReport(stdout, cmp.First)
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, strings.Repeat("=", 78))
	check.WriteComparison(stdout, cmp)
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, strings.Repeat("=", 78))
	fmt.Fprintln(stdout, "Next: decidecheck plan           how many rows you will need to label")
	fmt.Fprintln(stdout, "      decidecheck labels ROWS    check your own file before asking a model")
	fmt.Fprintln(stdout, "      decidecheck help           everything else")
	return 0, nil
}

// --- plan -------------------------------------------------------------------------

func cmdPlan(args []string, stdout io.Writer) (int, error) {
	c := newFlags("plan", true, false, false)
	if _, err := c.parse(args, 0, "plan takes no file"); err != nil {
		return 0, err
	}
	opt, err := c.reading()
	if err != nil {
		return 0, err
	}
	// A first look: see stats.LookLevel.
	delta := stats.LookLevel(1-opt.Sureness, 1)
	grid := delta / float64(len(stats.Grid))
	type line struct {
		Observed float64 `json:"error_rate_among_accepted_answers"`
		Find     int     `json:"accepted_rows_to_find_a_cut_off"`
		Named    int     `json:"accepted_rows_for_a_cut_off_named_beforehand"`
	}
	var lines []line
	for _, f := range []float64{0, 0.1, 0.2, 0.4, 0.6, 0.8} {
		e := f * opt.MaxError
		a, ok1 := stats.RowsNeeded(opt.MaxError, grid, e)
		b, ok2 := stats.RowsNeeded(opt.MaxError, delta, e)
		if ok1 && ok2 {
			lines = append(lines, line{e, a, b})
		}
	}
	if c.jsonOut {
		return 0, emit(stdout, map[string]any{"max_error": opt.MaxError, "sureness": opt.Sureness, "rows": lines})
	}
	ceiling := strings.TrimSuffix(fmt.Sprintf("%.1f", 100*opt.MaxError), ".0") + "%"
	fmt.Fprintf(stdout, "To prove that at most %s of accepted answers are wrong:\n\n", ceiling)
	fmt.Fprintln(stdout, "  if the model is really wrong     accepted rows needed    accepted rows needed for")
	fmt.Fprintln(stdout, "  on this share of them            to find a cut-off       a cut-off you already use")
	for _, l := range lines {
		share := strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", 100*l.Observed), "0"), ".") + "%"
		if l.Observed == 0 {
			share = "never"
		}
		fmt.Fprintf(stdout, "  %-30s   %-21s   %s\n", share, group(l.Find), group(l.Named))
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, wrapText("\"Accepted rows\" are the rows at or above the cut-off, not all your rows. If you expect the model to be sure enough on 7 cases in 10, label about one and a half times the number shown. The closer the model's real error rate is to your ceiling, the more rows it takes to tell them apart; at the ceiling itself, no number is enough.", 78))
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, wrapText("Finding a cut-off needs more rows than checking one, because ten cut-offs are examined and the result has to hold for all of them at once.", 78))
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, wrapText("The table is for a first check. If the result is \"unproven\" you can label more rows and check again, but each later check is held to a stricter bar, so that checking again cannot turn luck into proof. A second check needs about a third to a half more accepted rows than the table shows, and up to twice as many for a cut-off you already use. It pays to label enough the first time.", 78))
	return 0, nil
}

func group(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func wrapText(text string, width int) string {
	var b strings.Builder
	col := 0
	for i, w := range strings.Fields(text) {
		if i > 0 {
			if col+1+len(w) > width {
				b.WriteByte('\n')
				col = 0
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

// --- labels -----------------------------------------------------------------------

func cmdLabels(args []string, stdout io.Writer) (int, error) {
	c := newFlags("labels", false, false, false)
	pos, err := c.parse(args, 1, "labels takes one file of rows")
	if err != nil {
		return 0, err
	}
	rows, err := data.ReadRows(pos[0], c.cols)
	if err != nil {
		return 0, fail("%v", err)
	}
	q, note, err := c.buildQuestion(rows.Rows)
	if err != nil {
		return 0, err
	}
	data.Resolve(rows.Rows, q)
	rep := data.CheckLabels(rows.Rows, q)
	code := 0
	if rep.Found() || rows.Skipped > 0 {
		code = 1
	}
	if c.jsonOut {
		return code, emit(stdout, map[string]any{"file": rows.Source, "question": q, "lines_not_read": rows.Skipped, "labels": rep})
	}
	check.WriteLabels(stdout, rows.Source, q, rep)
	if note != "" {
		fmt.Fprintln(stdout, "\n"+note)
	}
	skippedNote(stdout, rows)
	return code, nil
}

func skippedNote(w io.Writer, rows *data.RowSet) {
	if rows.Skipped > 0 {
		fmt.Fprintf(w, "\n%d line(s) could not be read and are not counted (%s). Fix them, or the result is about fewer rows than you think.\n",
			rows.Skipped, strings.Join(rows.SkippedWhere, ", "))
	}
}

// --- scan -------------------------------------------------------------------------

func loadRows(path string, cols data.Columns) (*data.RowSet, error) {
	if path == "" {
		return nil, nil
	}
	rows, err := data.ReadRows(path, cols)
	if err != nil {
		return nil, fail("%v", err)
	}
	return rows, nil
}

func cmdScan(args []string, stdout io.Writer) (int, error) {
	c := newFlags("scan", true, false, true)
	pos, err := c.parse(args, 1, "scan takes one file of answers")
	if err != nil {
		return 0, err
	}
	opt, err := c.reading()
	if err != nil {
		return 0, err
	}
	set, err := data.ReadAnswers(pos[0])
	if err != nil {
		return 0, fail("%v", err)
	}
	if len(set.Answers) == 0 {
		return 0, fail("%s holds no answers. Checking nothing is not the same as finding nothing", set.Source)
	}
	rows, err := loadRows(c.rows, c.cols)
	if err != nil {
		return 0, err
	}
	a := check.Analyze(set, rows, opt)
	if a.Verdict == check.TooFew {
		// Not counted as a look: see ask.
	} else if err := data.RecordLook(pos[0], set); err != nil {
		a.Notes = append(a.Notes, lookNotKept)
	}
	if c.jsonOut {
		return exitFor(a), emit(stdout, a)
	}
	check.WriteReport(stdout, a)
	if rows != nil {
		skippedNote(stdout, rows)
	}
	return exitFor(a), nil
}

// --- compare ----------------------------------------------------------------------

func cmdCompare(args []string, stdout io.Writer) (int, error) {
	c := newFlags("compare", true, false, true)
	pos, err := c.parse(args, 2, "compare takes two files of answers")
	if err != nil {
		return 0, err
	}
	opt, err := c.reading()
	if err != nil {
		return 0, err
	}
	var sets [2]*data.AnswerSet
	for i, p := range pos {
		if sets[i], err = data.ReadAnswers(p); err != nil {
			return 0, fail("%v", err)
		}
	}
	if sets[0].Display() == sets[1].Display() {
		// Two runs of one model: tell them apart by file.
		sets[0].Header.Name, sets[1].Header.Name = sets[0].Source, sets[1].Source
	}
	rows, err := loadRows(c.rows, c.cols)
	if err != nil {
		return 0, err
	}
	cmp := check.Compare(sets[0], sets[1], rows, opt)
	for i, an := range []*check.Analysis{cmp.First, cmp.Second} {
		if an.Verdict == check.TooFew {
			continue
		}
		if err := data.RecordLook(pos[i], sets[i]); err != nil {
			an.Notes = append(an.Notes, lookNotKept)
		}
	}
	code := 0
	if cmp.Finding == check.CannotTell {
		code = 1
	}
	if c.jsonOut {
		return code, emit(stdout, cmp)
	}
	check.WriteComparison(stdout, cmp)
	return code, nil
}

// --- pack -------------------------------------------------------------------------

func cmdPack(args []string, stdout, stderr io.Writer) (int, error) {
	if len(args) == 0 {
		return 0, fail("pack needs list, rows NAME or run NAME. Run: decidecheck help")
	}
	switch args[0] {
	case "list":
		fmt.Fprint(stdout, packs.Describe())
		fmt.Fprintln(stdout, wrapText("Every label in a pack is worked out by arithmetic or by comparing dates, so it cannot be wrong. That is also the limit of what a pack shows: whether a model reads facts out of a text and applies a stated rule. Questions of judgement need rows you have labelled yourself.", 78))
		return 0, nil
	case "rows":
		fs := flag.NewFlagSet("pack rows", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		seed := fs.Uint64("seed", 1, "")
		count := fs.Int("count", packs.DefaultRows, "")
		format := fs.String("format", "csv", "")
		name, rest := "", args[1:]
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			name, rest = rest[0], rest[1:]
		}
		if err := fs.Parse(rest); err != nil || name == "" && fs.NArg() != 1 {
			return 0, fail("usage: decidecheck pack rows NAME [--seed N] [--count N] [--format csv|jsonl]")
		}
		if name == "" {
			name = fs.Arg(0)
		}
		p, err := packs.Find(name)
		if err != nil {
			return 0, fail("%v", err)
		}
		if *count < 2 || *count > 100000 {
			return 0, fail("--count must be between 2 and 100000")
		}
		rows := p.Rows(*seed, *count)
		switch *format {
		case "csv":
			w := csv.NewWriter(stdout)
			_ = w.Write([]string{"id", "text", "label"})
			for _, r := range rows.Rows {
				_ = w.Write([]string{r.ID, r.Text, r.Label})
			}
			w.Flush()
			return 0, w.Error()
		case "jsonl":
			enc := json.NewEncoder(stdout)
			for _, r := range rows.Rows {
				if err := enc.Encode(map[string]string{"id": r.ID, "text": r.Text, "label": r.Label}); err != nil {
					return 0, err
				}
			}
			return 0, nil
		}
		return 0, fail("--format must be csv or jsonl")
	case "run":
		c := newFlags("pack run", true, true, false)
		seed := c.fs.Uint64("seed", 1, "")
		count := c.fs.Int("count", packs.DefaultRows, "")
		pos, err := c.parse(args[1:], 1, "pack run takes the name of one pack")
		if err != nil {
			return 0, err
		}
		p, err := packs.Find(pos[0])
		if err != nil {
			return 0, fail("%v", err)
		}
		if c.question != "" || c.yesNo || c.options != "" || len(c.option) > 0 {
			return 0, fail("a pack brings its own question; leave --question and the answers out")
		}
		if *count < 2 || *count > 100000 {
			return 0, fail("--count must be between 2 and 100000")
		}
		rows := p.Rows(*seed, *count)
		if c.save == "" {
			c.save = fmt.Sprintf("%s-seed%d-%s.answers.jsonl", p.Name, *seed, safeName(c.model))
		}
		return ask(c, rows, p.Question, "", stdout, stderr)
	}
	return 0, fail("pack needs list, rows NAME or run NAME, not %q", args[0])
}

func safeName(s string) string {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
			b.WriteRune(c)
		default:
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "model"
	}
	return b.String()
}

var errInterrupted = errors.New("interrupted")
