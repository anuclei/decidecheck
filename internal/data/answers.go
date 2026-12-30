package data

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// FormatVersion is the version of the answers file this build writes.
const FormatVersion = 1

// Header is the first line of an answers file: what was asked, of whom.
// It holds no key and no row text.
type Header struct {
	Version  int      `json:"decidecheck"`
	Question Question `json:"question"`
	// Host is the host name the rows were sent to. Never the full address.
	Host string `json:"host,omitempty"`
	// Model is the model that was asked for. Each answer records the one
	// that answered.
	Model string `json:"model,omitempty"`
	// Name is what reports call this set of answers.
	Name string `json:"name,omitempty"`
	// RowsFile is the name of the file the rows came from when the run began.
	RowsFile string `json:"rows_file,omitempty"`
	// MadeUp marks the built-in demonstration: no provider was asked.
	MadeUp bool `json:"made_up,omitempty"`
}

// Kinds of score.
const (
	// Probability: the chance the model itself gave its answer.
	Probability = "probability"
	// Confidence: a provider's "confidence" figure, used when it reports no
	// probabilities. It can rank answers but is not a chance of being right.
	Confidence = "confidence"
)

// Answer is what a model said about one row.
type Answer struct {
	ID string `json:"id"`
	// Text identifies the row's text when the model was asked (TextDigest),
	// so an answer is never reused for a row whose text has since changed.
	// It is a digest, never the text.
	Text string `json:"text_digest,omitempty"`
	// Label is the row's label when the model was asked, so a label changed
	// afterwards can be seen.
	Label  string `json:"label"`
	Answer string `json:"answer,omitempty"`
	// Score is the probability the model gave its own answer, when Kind is
	// Probability. Nil when the provider reported none.
	Score *float64           `json:"score,omitempty"`
	Kind  string             `json:"score_kind,omitempty"`
	Probs map[string]float64 `json:"probabilities,omitempty"`
	Model string             `json:"model,omitempty"`
	// Failed: the provider gave no usable answer. Status and Code say why,
	// in the provider's status number and our own short word; never its text.
	Failed bool   `json:"failed,omitempty"`
	Status int    `json:"status,omitempty"`
	Code   string `json:"code,omitempty"`
}

// AnswerSet is a file of answers as read.
type AnswerSet struct {
	Source  string
	Header  Header
	Answers []Answer
	// Assumed lists what the reader had to assume about a recorded file a
	// person made themselves, to print back to them.
	Assumed []string
	Skipped int
	// Looks holds the number of answered rows at each earlier time a result
	// was shown for this file. A recorded file a person kept has none.
	Looks []int
	// Own: the file was written by this tool, so looks can be recorded in it.
	Own bool
}

// Answered is the number of rows with a usable answer.
func (s *AnswerSet) Answered() int {
	n := 0
	for _, a := range s.Answers {
		if !a.Failed {
			n++
		}
	}
	return n
}

// Look says which look at these answers the present one is, counting from 1:
// one more than the number of earlier results shown when the file held fewer
// answers. Showing a result again for the same answers is the same look.
func (s *AnswerSet) Look() int {
	now, k := s.Answered(), 1
	for _, n := range s.Looks {
		if n < now {
			k++
		}
	}
	return k
}

// Display is the name reports use for the set.
func (s *AnswerSet) Display() string {
	switch {
	case s.Header.Name != "":
		return s.Header.Name
	case s.Header.Model != "":
		return s.Header.Model
	}
	return s.Source
}

// TextDigest identifies a row's text without holding it.
func TextDigest(r Row) string {
	sum := sha256.Sum256([]byte(r.Key()))
	return hex.EncodeToString(sum[:8])
}

// --- Writing ------------------------------------------------------------------

// Writer appends answers to a file one line at a time, each line written
// whole, so a run that is interrupted loses at most the answer in flight.
type Writer struct {
	mu sync.Mutex
	f  *os.File
}

// ErrOtherRun is a file that holds answers to something else.
var ErrOtherRun = errors.New("the file holds answers from another run")

// OpenWriter opens path to continue a run, or starts it. It returns the
// answers already there. A file with answers from another model, provider or
// question is refused: it is never overwritten. The rows may have changed:
// which answers still apply is decided row by row, by the caller.
func OpenWriter(path string, h Header) (*Writer, []Answer, error) {
	var have []Answer
	if _, err := os.Stat(path); err == nil {
		old, err := ReadAnswers(path)
		if err != nil {
			return nil, nil, fmt.Errorf("%s exists and is not a file this tool wrote; choose another name with --save: %w", path, err)
		}
		if !old.Own {
			return nil, nil, fmt.Errorf("%s exists and is not a file this tool wrote; choose another name with --save", path)
		}
		a, b := old.Header, h
		if old.Answered() == 0 && (a.Model != b.Model || a.Host != b.Host || !sameQuestion(a.Question, b.Question)) {
			// A run that got no answer at all, to a mistyped address say,
			// must not block the corrected run from using the same name.
			// The file holds nothing but the record of that failure.
			f, err := os.OpenFile(path, os.O_TRUNC|os.O_WRONLY, 0o600)
			if err != nil {
				return nil, nil, err
			}
			w := &Writer{f: f}
			if err := w.line(h); err != nil {
				_ = f.Close()
				return nil, nil, err
			}
			return w, nil, nil
		}
		var what string
		switch {
		case a.Model != b.Model:
			what = fmt.Sprintf("another model (%s)", a.Model)
		case a.Host != b.Host:
			what = fmt.Sprintf("another provider (%s)", a.Host)
		case !sameQuestion(a.Question, b.Question):
			what = "another question or other answers to choose from"
		}
		if what != "" {
			return nil, nil, fmt.Errorf("%s already holds answers from %s: %w. Choose another name with --save, or delete the file to start again", path, what, ErrOtherRun)
		}
		have = old.Answers
		f, err := os.OpenFile(path, os.O_APPEND|os.O_RDWR, 0o600)
		if err != nil {
			return nil, nil, err
		}
		// A run that died half way through a line leaves it without its line
		// end. Finish that line first, or the next answer would be glued to it
		// and both lost.
		if st, err := f.Stat(); err == nil && st.Size() > 0 {
			last := make([]byte, 1)
			if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
				if _, err := f.Write([]byte("\n")); err != nil {
					_ = f.Close()
					return nil, nil, err
				}
			}
		}
		return &Writer{f: f}, have, nil
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, nil, err
		}
	}
	// 0600: the answers reveal the labels and what the model said.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	w := &Writer{f: f}
	if err := w.line(h); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return w, nil, nil
}

func sameQuestion(a, b Question) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func (w *Writer) line(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = w.f.Write(append(b, '\n'))
	return err
}

// Append writes one answer.
func (w *Writer) Append(a Answer) error { return w.line(a) }

// lookLine records that a result was shown when the file held this many
// answers.
type lookLine struct {
	Look *int `json:"look"`
}

// RecordLook notes in the file that a result is being shown for the answers
// it holds now, unless that is already noted. Only a file this tool wrote
// can hold the note.
func RecordLook(path string, s *AnswerSet) error {
	now := s.Answered()
	if !s.Own || now == 0 {
		return nil
	}
	for _, n := range s.Looks {
		if n == now {
			return nil
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			_, _ = f.Write([]byte("\n"))
		}
	}
	w := &Writer{f: f}
	if err := w.line(lookLine{&now}); err != nil {
		_ = f.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	s.Looks = append(s.Looks, now)
	return nil
}

// Close finishes the file.
func (w *Writer) Close() error {
	if err := w.f.Sync(); err != nil {
		_ = w.f.Close()
		return err
	}
	return w.f.Close()
}

// --- Reading ------------------------------------------------------------------

// ReadAnswers reads a file this tool wrote, or a CSV a person kept of what a
// model answered: columns for the correct answer, the model's answer and,
// when they have it, the model's probability.
func ReadAnswers(path string) (*AnswerSet, error) {
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	set := &AnswerSet{Source: filepath.Base(path)}
	if looksLikeJSONLines(path, raw) {
		set.Own = true
		err = set.readOwn(raw)
	} else {
		err = set.readRecordedCSV(raw)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", set.Source, err)
	}
	return set, nil
}

func (s *AnswerSet) readOwn(raw []byte) error {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64<<10), MaxLineBytes)
	line, gotHeader := 0, false
	latest := map[string]int{}
	for sc.Scan() {
		line++
		b := bytes.TrimSpace(sc.Bytes())
		if len(b) == 0 {
			continue
		}
		if !gotHeader {
			if json.Unmarshal(b, &s.Header) != nil || s.Header.Version == 0 {
				return errors.New("this is not a file of answers written by decidecheck (its first line is not the header). For a file of rows use: decidecheck run or decidecheck labels")
			}
			if s.Header.Version > FormatVersion {
				return fmt.Errorf("written by a newer decidecheck (format %d); this build reads format %d", s.Header.Version, FormatVersion)
			}
			if s.Header.Question.Type != Choice && s.Header.Question.Type != YesNo {
				return fmt.Errorf("its header names a kind of question this build does not know (%q)", s.Header.Question.Type)
			}
			gotHeader = true
			continue
		}
		var l lookLine
		if json.Unmarshal(b, &l) == nil && l.Look != nil {
			if *l.Look > 0 {
				s.Looks = append(s.Looks, *l.Look)
			}
			continue
		}
		var a Answer
		if json.Unmarshal(b, &a) != nil || a.ID == "" {
			// A line cut short by an interrupted run. The row is asked again.
			s.Skipped++
			continue
		}
		if a.Score != nil && (math.IsNaN(*a.Score) || *a.Score < 0 || *a.Score > 1) {
			s.Skipped++
			continue
		}
		// A row asked again after a failure appears twice: the last line wins.
		if i, ok := latest[a.ID]; ok {
			s.Answers[i] = a
			continue
		}
		latest[a.ID] = len(s.Answers)
		s.Answers = append(s.Answers, a)
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("line %d is longer than this tool reads", line+1)
	}
	if !gotHeader {
		return errors.New("the file has no header line")
	}
	return nil
}

var (
	answerNames = []string{"answer", "predicted", "prediction", "model_answer", "model", "output", "decision", "model_label"}
	scoreNames  = []string{"probability", "confidence", "score", "p", "prob", "model_confidence", "model_probability"}
)

func (s *AnswerSet) readRecordedCSV(raw []byte) error {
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
	li, _ := pick(header, "", labelNames)
	ai, _ := pick(header, "", answerNames)
	pi, _ := pick(header, "", scoreNames)
	ii, _ := pick(header, "", idNames)
	if li < 0 || ai < 0 {
		return fmt.Errorf("a file of recorded answers needs a column \"label\" (the correct answer) and a column \"answer\" (what the model said), and may have \"probability\". Its columns are: %s. If this is a file of rows a model has not answered yet, use: decidecheck labels, or decidecheck run", strings.Join(header, ", "))
	}
	type rec struct {
		id, label, answer, score string
	}
	var recs []rec
	seen := map[string]int{}
	for line := 2; ; line++ {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			s.Skipped++
			continue
		}
		at := func(i int) string {
			if i >= 0 && i < len(row) {
				return strings.TrimSpace(row[i])
			}
			return ""
		}
		if at(li) == "" && at(ai) == "" {
			continue
		}
		id := at(ii)
		if id == "" {
			id = fmt.Sprintf("row %d", line-1)
		}
		// Every answer needs a name of its own to be counted once.
		seen[id]++
		if n := seen[id]; n > 1 {
			id = fmt.Sprintf("%s (%d)", id, n)
		}
		if len(recs) >= MaxRows {
			return fmt.Errorf("more than %d rows; split the file", MaxRows)
		}
		recs = append(recs, rec{id, at(li), at(ai), at(pi)})
	}
	if len(recs) == 0 {
		return errors.New("no rows were read. Checking nothing is not the same as finding nothing")
	}
	// The question is whatever the labels and answers show.
	rows := make([]Row, 0, 2*len(recs))
	for _, x := range recs {
		rows = append(rows, Row{RawLabel: x.label}, Row{RawLabel: x.answer})
	}
	q, err := InferQuestion("", rows)
	if err != nil {
		return fmt.Errorf("the answers a model can give could not be read from the label and answer columns: %w", err)
	}
	s.Header = Header{Version: FormatVersion, Question: q}
	s.Assumed = append(s.Assumed, fmt.Sprintf("Read column %q as the correct answer and %q as the model's answer.", header[li], header[ai]))
	// Percentages: any value above 1 means the column runs 0 to 100.
	scale := 1.0
	if pi >= 0 {
		for _, x := range recs {
			if v, err := strconv.ParseFloat(strings.TrimSuffix(x.score, "%"), 64); err == nil && v > 1 {
				scale = 100
				break
			}
		}
		how := "as given"
		if scale == 100 {
			how = "divided by 100, because some values are above 1"
		}
		s.Assumed = append(s.Assumed, fmt.Sprintf("Read column %q as the probability the model gave its own answer, %s. If it is another kind of number, the section on confidence below does not apply.", header[pi], how))
	} else {
		s.Assumed = append(s.Assumed, "The file has no column for the model's probability, so no cut-off can be worked out: only whether every answer can be accepted.")
	}
	for _, x := range recs {
		a := Answer{ID: x.id}
		a.Label, _ = q.Canonical(x.label)
		if ans, ok := q.Canonical(x.answer); ok {
			a.Answer = ans
		} else {
			a.Failed, a.Code = true, "no_answer"
		}
		if pi >= 0 && x.score != "" {
			v, err := strconv.ParseFloat(strings.TrimSuffix(x.score, "%"), 64)
			if err == nil && !math.IsNaN(v) {
				v /= scale
				if v >= 0 && v <= 1 {
					a.Score, a.Kind = &v, Probability
				}
			}
		}
		s.Answers = append(s.Answers, a)
	}
	return nil
}
