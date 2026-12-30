package data

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadRows_CSVAsSpreadsheetsWriteIt(t *testing.T) {
	// A byte-order mark, semicolons, Windows line ends, a quoted cell with a
	// line break and a separator inside it, other column names, a blank line.
	p := write(t, "rows.csv", "\xEF\xBB\xBFTicket_ID;Message;Expected\r\n"+
		"7;\"Where is my refund;\r\nit has been a week\";Billing\r\n"+
		"\r\n"+
		"8;My screen is cracked;technical\r\n")
	set, err := ReadRows(p, Columns{})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Rows) != 2 {
		t.Fatalf("read %d rows, want 2: %+v", len(set.Rows), set.Rows)
	}
	if set.Rows[0].ID != "7" || !strings.Contains(set.Rows[0].Text, "refund;") || set.Rows[0].RawLabel != "Billing" {
		t.Errorf("first row = %+v", set.Rows[0])
	}
	if set.TextColumn != "Message" || set.LabelColumn != "Expected" || set.IDColumn != "Ticket_ID" {
		t.Errorf("columns = %q %q %q", set.TextColumn, set.LabelColumn, set.IDColumn)
	}
}

func TestReadRows_SaysWhatIsWrongInWordsAPersonCanActOn(t *testing.T) {
	cases := []struct{ name, file, content, want string }{
		{"no label column", "a.csv", "text,notes\nhello,x\n", "name it \"label\""},
		{"no text column", "a.csv", "words,label\nhello,x\n", "name it \"text\""},
		{"lists the columns found", "a.csv", "words,label\nhello,x\n", "words, label"},
		{"a spreadsheet file", "a.csv", "PK\x03\x04rest", "CSV UTF-8"},
		{"UTF-16", "a.csv", "\xFF\xFEt\x00e\x00", "UTF-16"},
		{"not UTF-8", "a.csv", "text,label\ncaf\xe9,x\n", "not UTF-8"},
		{"empty", "a.csv", "  \n", "is empty"},
		{"header only", "a.csv", "text,label\n", "no rows were read"},
		{"JSON lines with nothing usable", "a.jsonl", "{\"x\":1}\nnot json\n", "none of its 2 lines"},
	}
	for _, c := range cases {
		_, err := ReadRows(write(t, c.file, c.content), Columns{})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to say %q", c.name, err, c.want)
		}
	}
	if _, err := ReadRows(filepath.Join(t.TempDir(), "missing.csv"), Columns{}); err == nil || !strings.Contains(err.Error(), "no file named") {
		t.Errorf("missing file: %v", err)
	}
	if _, err := ReadRows(write(t, "a.csv", "text,label\nx,y\n"), Columns{Label: "verdict"}); err == nil || !strings.Contains(err.Error(), "no column named \"verdict\"") {
		t.Errorf("a column that was asked for and is not there: %v", err)
	}
}

func TestReadRows_JSONLinesKeepStructureAndCountWhatTheySkip(t *testing.T) {
	p := write(t, "rows.jsonl", `{"id":"a","text":"plain","label":"yes"}
{"state":{"amount":12.5,"items":["x"]},"expected":true}

this line is damaged
{"text":"no label here"}
{"text":"numbers work","label":1}
`)
	set, err := ReadRows(p, Columns{})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Rows) != 3 || set.Skipped != 2 {
		t.Fatalf("%d rows and %d skipped, want 3 and 2", len(set.Rows), set.Skipped)
	}
	if set.Rows[1].State == nil || set.Rows[1].RawLabel != "true" || set.Rows[1].ID != "row 2" {
		t.Errorf("structured row = %+v", set.Rows[1])
	}
	if set.Rows[2].RawLabel != "1" {
		t.Errorf("a number as a label = %q", set.Rows[2].RawLabel)
	}
}

func TestQuestion_FromLabelsAndCanonical(t *testing.T) {
	rows := func(labels ...string) []Row {
		var out []Row
		for _, l := range labels {
			out = append(out, Row{RawLabel: l})
		}
		return out
	}
	q, err := InferQuestion("?", rows("Yes", "no", "TRUE", "0", ""))
	if err != nil || q.Type != YesNo {
		t.Fatalf("yes/no labels: %+v %v", q, err)
	}
	for in, want := range map[string]string{" YES ": "yes", "n": "no", "False": "no", "1": "yes"} {
		if got, ok := q.Canonical(in); !ok || got != want {
			t.Errorf("Canonical(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	if _, ok := q.Canonical("maybe"); ok {
		t.Error("maybe is not yes or no")
	}
	q, err = InferQuestion("?", rows("billing", "Technical", "billing", "BILLING"))
	if err != nil || q.Type != Choice || strings.Join(q.Names(), ",") != "Technical,billing" {
		t.Fatalf("choice labels: %+v %v", q, err)
	}
	if got, ok := q.Canonical("technical"); !ok || got != "Technical" {
		t.Errorf("case is ignored and the written form kept: %q %v", got, ok)
	}
	if _, err := InferQuestion("?", rows("same", "same")); err == nil || !strings.Contains(err.Error(), "--options") {
		t.Errorf("one label: %v", err)
	}
	var many []string
	for i := 0; i < 40; i++ {
		many = append(many, strings.Repeat("x", i+1))
	}
	if _, err := InferQuestion("?", rows(many...)); err == nil || !strings.Contains(err.Error(), "free text") {
		t.Errorf("free text: %v", err)
	}
}

func TestCheckLabels(t *testing.T) {
	q := Question{Type: Choice, Options: []Option{{Name: "billing"}, {Name: "technical"}, {Name: "shipping"}}}
	rows := []Row{
		{ID: "1", Text: "I was charged twice", RawLabel: "billing"},
		{ID: "2", Text: "I  was charged   twice ", RawLabel: "technical"}, // same text, other label
		{ID: "3", Text: "The app crashes", RawLabel: "technical"},
		{ID: "4", Text: "The app crashes", RawLabel: "Technical"}, // an exact copy
		{ID: "5", Text: "", RawLabel: "billing"},
		{ID: "6", Text: "Hello", RawLabel: ""},
		{ID: "7", Text: "Hi there", RawLabel: "sales"},
		{ID: "7", Text: "Charge me", RawLabel: "billing"},
	}
	Resolve(rows, q)
	r := CheckLabels(rows, q)
	if r.Rows != 8 || r.Usable != 5 {
		t.Errorf("rows %d usable %d, want 8 and 5", r.Rows, r.Usable)
	}
	if len(r.Conflicts) != 1 || strings.Join(r.Conflicts[0].IDs, ",") != "1,2" {
		t.Errorf("conflicts = %+v", r.Conflicts)
	}
	if r.Copies != 1 {
		t.Errorf("copies = %d", r.Copies)
	}
	if len(r.EmptyText) != 1 || len(r.EmptyLabel) != 1 || len(r.UnknownLabel) != 1 || r.UnknownLabel[0].Label != "sales" {
		t.Errorf("empty text %v, empty label %v, unknown %v", r.EmptyText, r.EmptyLabel, r.UnknownLabel)
	}
	if strings.Join(r.DuplicateIDs, ",") != "7" || strings.Join(r.Missing, ",") != "shipping" {
		t.Errorf("duplicate ids %v, missing %v", r.DuplicateIDs, r.Missing)
	}
	if r.Majority != "technical" || r.MajorityShare != 0.6 {
		t.Errorf("majority %q %g", r.Majority, r.MajorityShare)
	}
	if !r.Found() {
		t.Error("a file with all of that must report it")
	}
	clean := []Row{{ID: "a", Text: "x", RawLabel: "billing"}, {ID: "b", Text: "y", RawLabel: "technical"}, {ID: "c", Text: "z", RawLabel: "shipping"}}
	Resolve(clean, q)
	if CheckLabels(clean, q).Found() {
		t.Error("a clean file reported something")
	}
}

func TestAnswersFile_SurvivesAnInterruptedRunAndRefusesAnotherRun(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.jsonl")
	q := Question{Type: YesNo, Text: "Is it late?"}
	h := Header{Version: FormatVersion, Question: q, Host: "h.example", Model: "m1"}
	w, have, err := OpenWriter(p, h)
	if err != nil || len(have) != 0 {
		t.Fatal(err, have)
	}
	s := 0.93
	_ = w.Append(Answer{ID: "1", Label: "yes", Answer: "yes", Score: &s, Kind: Probability})
	_ = w.Append(Answer{ID: "2", Label: "no", Failed: true, Status: 503, Code: "refused"})
	_ = w.Close()
	// The process dies half way through a line.
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`{"id":"3","label":"ye`)
	_ = f.Close()

	w, have, err = OpenWriter(p, h)
	if err != nil {
		t.Fatal(err)
	}
	if len(have) != 2 {
		t.Fatalf("read back %d answers, want the 2 whole ones", len(have))
	}
	_ = w.Append(Answer{ID: "2", Label: "no", Answer: "no", Score: &s, Kind: Probability}) // asked again
	_ = w.Close()
	set, err := ReadAnswers(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Answers) != 2 || set.Answers[1].Failed || set.Skipped != 1 {
		t.Errorf("answers %+v, skipped %d: want 2 answers, the second no longer failed, 1 skipped line", set.Answers, set.Skipped)
	}

	other := h
	other.Model = "m2"
	if _, _, err := OpenWriter(p, other); err == nil || !strings.Contains(err.Error(), "another model") {
		t.Errorf("a file of another run must be refused, got %v", err)
	}
	notOurs := filepath.Join(t.TempDir(), "notes.txt")
	_ = os.WriteFile(notOurs, []byte("my notes\n"), 0o600)
	if _, _, err := OpenWriter(notOurs, h); err == nil {
		t.Error("a file this tool did not write was accepted")
	}
	if b, _ := os.ReadFile(notOurs); string(b) != "my notes\n" {
		t.Error("a file this tool did not write was changed")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("answers file mode %v, want owner only", st.Mode().Perm())
	}
}

func TestReadAnswers_ASpreadsheetAPersonKept(t *testing.T) {
	p := write(t, "log.csv", "id,label,answer,confidence\n1,approve,approve,97\n2,reject,approve,62%\n3,approve,,88\n4,approve,approve,\n")
	set, err := ReadAnswers(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Answers) != 4 || set.Header.Question.Type != Choice {
		t.Fatalf("%+v", set)
	}
	if got := *set.Answers[0].Score; got != 0.97 {
		t.Errorf("97 read as %g, want 0.97", got)
	}
	if got := *set.Answers[1].Score; got != 0.62 {
		t.Errorf("62%% read as %g", got)
	}
	if !set.Answers[2].Failed {
		t.Error("a row with no answer must count as not answered")
	}
	if set.Answers[3].Score != nil {
		t.Error("an empty probability must stay empty")
	}
	if len(set.Assumed) < 2 || !strings.Contains(strings.Join(set.Assumed, " "), "divided by 100") {
		t.Errorf("what was assumed must be said: %v", set.Assumed)
	}
	if _, err := ReadAnswers(write(t, "rows.csv", "text,label\nx,y\n")); err == nil || !strings.Contains(err.Error(), "column \"answer\"") {
		t.Errorf("a file of rows given as answers: %v", err)
	}
	if _, err := ReadRows(write(t, "a.jsonl", `{"decidecheck":1,"question":{"type":"yesno"}}`+"\n"), Columns{}); err == nil || !strings.Contains(err.Error(), "decidecheck scan") {
		t.Errorf("a file of answers given as rows: %v", err)
	}
}
