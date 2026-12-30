// Package data reads what a person brings: labelled rows, and answers a
// model gave to them.
package data

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Limits. A file past one of them is refused with a sentence, not read in part.
const (
	MaxRows      = 1_000_000
	MaxLineBytes = 16 << 20
	MaxFileBytes = 2 << 30
)

// Row is one case with the answer a person considers correct.
type Row struct {
	// ID names the row in reports. From the file's id column when it has
	// one, otherwise "row N" counted from the first data row.
	ID string
	// Text is what the model is shown when the row is plain text.
	Text string
	// State is what the model is shown when the row carried structured data
	// (JSON lines only). Nil for plain text.
	State json.RawMessage
	// RawLabel is the label as written. Label is the option it stands for,
	// empty until Resolve, and empty after it when the label is unusable.
	RawLabel string
	Label    string
}

// Key is the text two rows are compared by: surrounding space removed and
// runs of white space collapsed, nothing else. Case is kept: "US" and "us"
// can be different cases.
func (r Row) Key() string {
	if r.State != nil {
		var buf bytes.Buffer
		if json.Compact(&buf, r.State) == nil {
			return buf.String()
		}
		return string(r.State)
	}
	return strings.Join(strings.Fields(r.Text), " ")
}

// Snippet is a short, single-line piece of the row for a review list.
func (r Row) Snippet(max int) string {
	s := r.Key()
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	out := []rune(s)
	return string(out[:max-1]) + "…"
}

// RowSet is a file of rows as read.
type RowSet struct {
	Source string
	Rows   []Row
	// Columns names what was read from where, to print back to the person.
	TextColumn, LabelColumn, IDColumn string
	// Skipped counts lines that could not be read at all, with the first few
	// places, so a damaged file is never silently shortened.
	Skipped      int
	SkippedWhere []string
}

// Columns lets a person name columns the reader would not recognize.
type Columns struct{ Text, Label, ID string }

var (
	textNames  = []string{"text", "state", "input", "message", "content", "body", "case", "question", "prompt"}
	labelNames = []string{"label", "expected", "truth", "correct", "gold", "correct_answer", "expected_answer", "human", "human_label"}
	idNames    = []string{"id", "row_id", "key", "case_id", "ticket_id", "uuid"}
)

// ReadRows reads a CSV file (with a header row) or a file of one JSON object
// per line. The format follows the file name, then the content.
func ReadRows(path string, cols Columns) (*RowSet, error) {
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	set := &RowSet{Source: filepath.Base(path)}
	if looksLikeJSONLines(path, raw) {
		err = set.readJSONLines(raw, cols)
	} else {
		err = set.readCSV(raw, cols)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", set.Source, err)
	}
	if len(set.Rows) == 0 {
		return nil, fmt.Errorf("%s: no rows were read. Checking nothing is not the same as finding nothing", set.Source)
	}
	for i := range set.Rows {
		if set.Rows[i].ID == "" {
			set.Rows[i].ID = fmt.Sprintf("row %d", i+1)
		}
	}
	return set, nil
}

func readFile(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(io.LimitReader(os.Stdin, MaxFileBytes))
	}
	st, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("there is no file named %s", path)
		}
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("%s is a folder, not a file", path)
	}
	if st.Size() > MaxFileBytes {
		return nil, fmt.Errorf("%s is larger than this tool reads (2 GB)", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) // the mark Excel writes first
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("%s is empty", path)
	}
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) || bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) {
		return nil, fmt.Errorf("%s is saved as UTF-16. Save it again as \"CSV UTF-8\"", path)
	}
	if bytes.HasPrefix(raw, []byte("PK\x03\x04")) {
		return nil, fmt.Errorf("%s is a spreadsheet file, not CSV. In your spreadsheet choose Save As, \"CSV UTF-8\"", path)
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("%s is not UTF-8 text. In your spreadsheet choose Save As, \"CSV UTF-8\"", path)
	}
	return raw, nil
}

func looksLikeJSONLines(path string, raw []byte) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jsonl", ".ndjson", ".json":
		return true
	case ".csv", ".tsv", ".txt":
		return false
	}
	t := bytes.TrimLeft(raw, " \t\r\n")
	return len(t) > 0 && t[0] == '{'
}

// --- CSV --------------------------------------------------------------------

// delimiter picks the separator of the header line: spreadsheets set to many
// European languages write semicolons, and exports from databases write tabs.
func delimiter(raw []byte) rune {
	line := raw
	if i := bytes.IndexAny(raw, "\r\n"); i >= 0 {
		line = raw[:i]
	}
	best, bestN := ',', 0
	for _, d := range []rune{',', ';', '\t', '|'} {
		n, quoted := 0, false
		for _, c := range string(line) {
			switch {
			case c == '"':
				quoted = !quoted
			case c == d && !quoted:
				n++
			}
		}
		if n > bestN {
			best, bestN = d, n
		}
	}
	return best
}

func pick(header []string, asked string, known []string) (int, error) {
	norm := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	if asked != "" {
		for i, h := range header {
			if norm(h) == norm(asked) {
				return i, nil
			}
		}
		return -1, fmt.Errorf("there is no column named %q. The columns are: %s", asked, strings.Join(header, ", "))
	}
	for _, k := range known {
		for i, h := range header {
			if norm(h) == k {
				return i, nil
			}
		}
	}
	return -1, nil
}

func (set *RowSet) readCSV(raw []byte, cols Columns) error {
	r := csv.NewReader(bytes.NewReader(raw))
	r.Comma = delimiter(raw)
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	header, err := r.Read()
	if err != nil {
		return fmt.Errorf("the first line could not be read as a header row: %v", err)
	}
	for i := range header {
		header[i] = strings.TrimSpace(header[i])
	}
	ti, err := pick(header, cols.Text, textNames)
	if err != nil {
		return err
	}
	li, err := pick(header, cols.Label, labelNames)
	if err != nil {
		return err
	}
	ii, err := pick(header, cols.ID, idNames)
	if err != nil {
		return err
	}
	if ti < 0 || li < 0 {
		var miss []string
		if ti < 0 {
			miss = append(miss, "a column with the text to judge (name it \"text\", or say which with --text-col)")
		}
		if li < 0 {
			miss = append(miss, "a column with the correct answer (name it \"label\", or say which with --label-col)")
		}
		return fmt.Errorf("the file needs %s. Its columns are: %s", strings.Join(miss, " and "), strings.Join(header, ", "))
	}
	if ti == li {
		return errors.New("the text and the label cannot be the same column")
	}
	set.TextColumn, set.LabelColumn = header[ti], header[li]
	if ii >= 0 {
		set.IDColumn = header[ii]
	}
	for line := 2; ; line++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			set.skip(fmt.Sprintf("line %d", line))
			continue
		}
		blank := true
		for _, f := range rec {
			if strings.TrimSpace(f) != "" {
				blank = false
				break
			}
		}
		if blank {
			continue
		}
		at := func(i int) string {
			if i >= 0 && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		if len(set.Rows) >= MaxRows {
			return fmt.Errorf("more than %d rows; split the file", MaxRows)
		}
		set.Rows = append(set.Rows, Row{ID: at(ii), Text: at(ti), RawLabel: at(li)})
	}
	return nil
}

func (set *RowSet) skip(where string) {
	set.Skipped++
	if len(set.SkippedWhere) < 5 {
		set.SkippedWhere = append(set.SkippedWhere, where)
	}
}

// --- JSON lines -------------------------------------------------------------

func scalar(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "", true
	}
	switch raw[0] {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return strings.TrimSpace(s), true
	case '{', '[':
		return "", false
	}
	return string(raw), true // a number, true or false, as written
}

func first(obj map[string]json.RawMessage, asked string, known []string) (json.RawMessage, string) {
	if asked != "" {
		return obj[asked], asked
	}
	for _, k := range known {
		if v, ok := obj[k]; ok {
			return v, k
		}
	}
	return nil, ""
}

func (set *RowSet) readJSONLines(raw []byte, cols Columns) error {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64<<10), MaxLineBytes)
	line := 0
	for sc.Scan() {
		line++
		b := bytes.TrimSpace(sc.Bytes())
		if len(b) == 0 {
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(b, &obj) != nil {
			set.skip(fmt.Sprintf("line %d", line))
			continue
		}
		if _, isHeader := obj["decidecheck"]; isHeader {
			return errors.New("this is a file of recorded answers, not of rows. Read it with: decidecheck scan FILE")
		}
		tv, tname := first(obj, cols.Text, textNames)
		lv, lname := first(obj, cols.Label, labelNames)
		iv, iname := first(obj, cols.ID, idNames)
		if tname == "" || lname == "" {
			set.skip(fmt.Sprintf("line %d", line))
			continue
		}
		row := Row{}
		if s, ok := scalar(tv); ok {
			row.Text = s
		} else {
			row.State = append(json.RawMessage(nil), bytes.TrimSpace(tv)...)
		}
		label, ok := scalar(lv)
		if !ok {
			set.skip(fmt.Sprintf("line %d", line))
			continue
		}
		row.RawLabel = label
		if id, ok := scalar(iv); ok {
			row.ID = id
		}
		if len(set.Rows) >= MaxRows {
			return fmt.Errorf("more than %d rows; split the file", MaxRows)
		}
		set.Rows = append(set.Rows, row)
		set.TextColumn, set.LabelColumn = tname, lname
		if iname != "" {
			set.IDColumn = iname
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("line %d is longer than this tool reads (16 MB)", line+1)
	}
	if len(set.Rows) == 0 && set.Skipped > 0 {
		return fmt.Errorf("none of its %d lines is a JSON object with a text and a label. A line looks like: {\"text\": \"...\", \"label\": \"...\"}", set.Skipped)
	}
	return nil
}

// --- The question -------------------------------------------------------------

// Question types.
const (
	Choice = "choice"
	YesNo  = "yesno"
)

// Option is one answer a choice question allows.
type Option struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Question is what the model is asked about every row.
type Question struct {
	Type    string   `json:"type"`
	Text    string   `json:"text"`
	Options []Option `json:"options,omitempty"`
}

// Names lists the answers the question allows, in order.
func (q Question) Names() []string {
	if q.Type == YesNo {
		return []string{"yes", "no"}
	}
	out := make([]string, len(q.Options))
	for i, o := range q.Options {
		out[i] = o.Name
	}
	return out
}

var yesWords = map[string]bool{"yes": true, "y": true, "true": true, "t": true, "1": true}
var noWords = map[string]bool{"no": true, "n": true, "false": true, "f": true, "0": true}

// Canonical maps a label or an answer as written to the option it stands
// for: case and surrounding space are ignored, and yes/no has its usual
// spellings. False when it stands for none.
func (q Question) Canonical(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", false
	}
	if q.Type == YesNo {
		switch {
		case yesWords[s]:
			return "yes", true
		case noWords[s]:
			return "no", true
		}
		return "", false
	}
	for _, o := range q.Options {
		if strings.ToLower(o.Name) == s {
			return o.Name, true
		}
	}
	return "", false
}

// MaxOptions is the most answers a question read from labels may have. More
// distinct labels than this is almost always a column of free text.
const MaxOptions = 26

// InferQuestion works out the kind of question from the labels when the
// person did not say: yes/no when every label is a spelling of yes or no,
// otherwise a choice among the distinct labels.
func InferQuestion(text string, rows []Row) (Question, error) {
	distinct := map[string]string{}
	allYesNo := true
	for _, r := range rows {
		l := strings.TrimSpace(r.RawLabel)
		if l == "" {
			continue
		}
		k := strings.ToLower(l)
		if _, ok := distinct[k]; !ok {
			distinct[k] = l
		}
		if !yesWords[k] && !noWords[k] {
			allYesNo = false
		}
	}
	switch {
	case len(distinct) == 0:
		return Question{}, errors.New("no row has a label")
	case allYesNo:
		return Question{Type: YesNo, Text: text}, nil
	case len(distinct) == 1:
		for _, v := range distinct {
			return Question{}, fmt.Errorf("every row has the same label (%q), so the possible answers cannot be read from the file. Name them with --options", v)
		}
	case len(distinct) > MaxOptions:
		return Question{}, fmt.Errorf("the label column has %d different values, which looks like free text and not a set of answers. Name the answers with --options, or check --label-col", len(distinct))
	}
	names := make([]string, 0, len(distinct))
	for _, v := range distinct {
		names = append(names, v)
	}
	sort.Strings(names)
	q := Question{Type: Choice, Text: text}
	for _, n := range names {
		q.Options = append(q.Options, Option{Name: n})
	}
	return q, nil
}

// Resolve gives every row the option its label stands for.
func Resolve(rows []Row, q Question) {
	for i := range rows {
		rows[i].Label, _ = q.Canonical(rows[i].RawLabel)
	}
}
