package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anuclei/decidecheck/internal/packs"
	"github.com/anuclei/decidecheck/internal/provider"
)

const testKey = "sk-test-secret-0123456789"

func TestMain(m *testing.M) {
	// Retries wait no real time in tests.
	tune = func(c *provider.Client) { c.SetSleep(func(context.Context, time.Duration) error { return nil }) }
	os.Exit(m.Run())
}

func cli(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	for name, s := range map[string]string{"output": out.String(), "error output": errOut.String()} {
		if strings.Contains(s, testKey) {
			t.Fatalf("the key is in the %s:\n%s", name, s)
		}
	}
	return code, out.String(), errOut.String()
}

func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

// standIn is a provider that speaks the System One format over real HTTP.
// It knows the right answer to every row it was given and answers the way a
// usable model might: sure and right on most rows, unsure on one in ten and
// wrong on half of those.
type standIn struct {
	t      *testing.T
	mu     sync.Mutex
	truth  map[string]string // text -> correct answer
	seen   []string          // texts asked about, in order
	status atomic.Int32      // when not 0, every request gets this status
	body   string
	srv    *httptest.Server
}

func newStandIn(t *testing.T) *standIn {
	s := &standIn{t: t, truth: map[string]string{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *standIn) know(p packs.Pack, seed uint64, count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range p.Rows(seed, count).Rows {
		s.truth[r.Text] = r.Label
	}
}

func (s *standIn) asked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.seen)
}

func (s *standIn) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+testKey {
		s.t.Errorf("request without the key: %q", r.Header.Get("Authorization"))
	}
	if st := s.status.Load(); st != 0 {
		w.WriteHeader(int(st))
		_, _ = io.WriteString(w, s.body)
		return
	}
	var req struct {
		Model     string `json:"model"`
		State     string `json:"state"`
		Questions map[string]struct {
			Type     string            `json:"type"`
			Criteria map[string]string `json:"criteria"`
		} `json:"questions"`
	}
	raw, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(raw, &req); err != nil || len(req.Questions) != 1 {
		w.WriteHeader(422)
		_, _ = io.WriteString(w, `{"detail":[{"loc":["body"],"msg":"bad request","type":"value_error"}]}`)
		return
	}
	s.mu.Lock()
	truth, ok := s.truth[req.State]
	s.seen = append(s.seen, req.State)
	s.mu.Unlock()
	if !ok {
		s.t.Errorf("asked about a text nobody gave it: %q", req.State)
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(req.State))
	n := h.Sum32()
	sure, right := 0.97, true
	if n%10 == 0 {
		sure, right = 0.62, n%20 == 0
	}
	for name, q := range req.Questions {
		switch q.Type {
		case "noul":
			p := sure
			if (truth == "yes") != right {
				p = 1 - sure
			}
			fmt.Fprintf(w, `{"model":%q,"answers":{%q:{"type":"noul","noul":%g}},"usage":{"input_tokens":50,"output_tokens":0}}`, req.Model+"-1.0", name, p)
		case "choice":
			pick := truth
			probs := map[string]float64{}
			var others []string
			for o := range q.Criteria {
				if o != truth {
					others = append(others, o)
				}
			}
			if !right {
				pick = others[0]
				for _, o := range others {
					if o < pick {
						pick = o
					}
				}
			}
			for o := range q.Criteria {
				probs[o] = (1 - sure) / float64(len(q.Criteria)-1)
			}
			probs[pick] = sure
			pj, _ := json.Marshal(probs)
			fmt.Fprintf(w, `{"model":%q,"answers":{%q:{"type":"choice","choice":%q,"confidence":0.5,"probabilities":%s}}}`, req.Model+"-1.0", name, pick, pj)
		default:
			w.WriteHeader(422)
		}
	}
}

// rowsFile writes a pack's rows the way a person would have them: a CSV.
func rowsFile(t *testing.T, dir, name, pack string, seed, count int) string {
	t.Helper()
	code, out, errOut := cli(t, "pack", "rows", pack, "--seed", fmt.Sprint(seed), "--count", fmt.Sprint(count))
	if code != 0 {
		t.Fatalf("pack rows: %d %s", code, errOut)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDemoPlanHelp(t *testing.T) {
	code, out, _ := cli(t, "demo")
	if code != 0 {
		t.Fatalf("demo exit %d", code)
	}
	for _, want := range []string{
		"nothing was sent anywhere",
		"RESULT: MEETS your 5% error ceiling at cut-off 0.95",
		"RESULT: example-a was right more often on these rows",
		"Worth a second look",
		"the same text with different labels",
		"No provider was asked",
	} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("demo does not say %q", want)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if len([]rune(line)) > 80 {
			t.Errorf("demo line wider than 80 columns: %s", line)
		}
	}
	code, out, _ = cli(t, "demo", "--json")
	var v map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v["finding"] != "first" {
		t.Errorf("demo --json: exit %d, finding %v", code, v["finding"])
	}
	code, out, _ = cli(t, "plan", "--max-error", "2%")
	if code != 0 || !strings.Contains(out, "at most 2% of accepted answers") {
		t.Errorf("plan: %d\n%s", code, out)
	}
	if code, out, _ = cli(t, "help"); code != 0 || !strings.Contains(out, "DECIDECHECK_API_KEY") {
		t.Errorf("help: %d", code)
	}
	for _, args := range [][]string{{}, {"frobnicate"}, {"plan", "--max-error", "0.5"}, {"plan", "--max-error", "none"}, {"plan", "--sure", "50%"}, {"scan"}, {"demo", "extra"}, {"run", "x.csv", "--no-such-flag"}} {
		if code, _, errOut := cli(t, args...); code != 2 || errOut == "" {
			t.Errorf("%v: exit %d with %q, want 2 and a message", args, code, errOut)
		}
	}
	// A bare 0.5 could be half a percent or fifty: it is refused, not guessed.
	if _, _, errOut := cli(t, "plan", "--max-error", "0.5"); !strings.Contains(errOut, "0.5%") || !strings.Contains(errOut, "50%") {
		t.Errorf("an ambiguous ceiling: %s", errOut)
	}
	if code, out, _ := cli(t, "plan", "--max-error", "0.5%"); code != 0 || !strings.Contains(out, "at most 0.5%") {
		t.Errorf("0.5%% must be half a percent: %d %s", code, out)
	}
}

func TestLabelsCommand(t *testing.T) {
	dir := t.TempDir()
	clean := rowsFile(t, dir, "clean.csv", "paid-on-time", 1, 200)
	code, out, _ := cli(t, "labels", clean)
	if code != 0 || !strings.Contains(out, "RESULT: NOTHING FOUND") {
		t.Errorf("a clean file: exit %d\n%s", code, out)
	}
	bad := filepath.Join(dir, "bad.csv")
	_ = os.WriteFile(bad, []byte("id,text,label\n1,charged twice,billing\n2,Charged  twice,technical\n3,app crashes,technical\n4,where is it,\n"), 0o600)
	code, out, _ = cli(t, "labels", bad)
	if code != 1 || !strings.Contains(out, "SOMETHING TO FIX OR REVIEW") || !strings.Contains(flat(out), "1 has no label") && !strings.Contains(flat(out), "1 row has no label") {
		t.Errorf("a file with a contradiction and a missing label: exit %d\n%s", code, out)
	}
	if code, _, errOut := cli(t, "labels", filepath.Join(dir, "none.csv")); code != 2 || !strings.Contains(errOut, "no file named") {
		t.Errorf("a missing file: %d %s", code, errOut)
	}
	// An empty file is not a clean one.
	empty := filepath.Join(dir, "empty.csv")
	_ = os.WriteFile(empty, []byte("text,label\n"), 0o600)
	if code, _, _ := cli(t, "labels", empty); code != 2 {
		t.Errorf("a file with no rows: exit %d, want 2", code)
	}
}

// The whole path a person takes: make rows, ask a model, read the result,
// run again, add rows, fix a label, rewrite a row.
func TestRun_EndToEndAgainstAStandInProvider(t *testing.T) {
	t.Setenv(keyVar, testKey)
	dir := t.TempDir()
	p, _ := packs.Find("paid-on-time")
	srv := newStandIn(t)
	srv.know(p, 1, 400)
	srv.know(p, 2, 200)
	rows := rowsFile(t, dir, "rows.csv", "paid-on-time", 1, 400)
	save := filepath.Join(dir, "answers.jsonl")
	base := []string{"run", rows, "--endpoint", srv.srv.URL, "--model", "stand-in", "--question", p.Question.Text, "--yes-no", "--save", save}

	// 1. A first try on 150 rows.
	code, out, errOut := cli(t, append(base, "--limit", "150")...)
	if code != 1 || srv.asked() != 150 {
		t.Fatalf("--limit 150: exit %d, %d requests\n%s\n%s", code, srv.asked(), out, errOut)
	}
	if !strings.Contains(flat(out), "250 rows in the file have no answer yet") {
		t.Errorf("a partial run must say so:\n%s", out)
	}
	if !strings.Contains(errOut, "(this computer)") {
		t.Errorf("where the rows go must be said before they go:\n%s", errOut)
	}

	// 2. The same command without the limit asks only about the rest. The
	// result was shown once before with fewer answers, so this is look 2.
	code, out, errOut = cli(t, base...)
	if srv.asked() != 400 {
		t.Fatalf("continuing: %d requests in total, want 400", srv.asked())
	}
	if code != 0 || !strings.Contains(out, "RESULT: MEETS your 5% error ceiling at cut-off 0.70") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(errOut, "Continuing: 150 of 400 rows already have an answer") || !strings.Contains(out, "Look 2") {
		t.Errorf("a continued run must say it continued and that it is a second look:\n%s\n%s", errOut, out)
	}
	if !strings.Contains(out, "stand-in at 127.0.0.1") {
		t.Errorf("the report must name the model and the host:\n%s", out)
	}

	// 3. Again: nothing is sent, and looking at the same answers twice is
	// still look 2.
	code, again, _ := cli(t, base...)
	if code != 0 || srv.asked() != 400 || again != out {
		t.Errorf("running again must send nothing and print the same report (exit %d, %d requests)", code, srv.asked())
	}

	// The file: only its owner may read it, and it holds no key and no text.
	st, _ := os.Stat(save)
	raw, _ := os.ReadFile(save)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("answers file mode %v", st.Mode().Perm())
	}
	if bytes.Contains(raw, []byte(testKey)) || bytes.Contains(raw, []byte("Invoice")) || bytes.Contains(raw, []byte(srv.srv.URL)) {
		t.Error("the answers file holds the key, row text or the full address")
	}
	if !bytes.Contains(raw, []byte(`"model":"stand-in-1.0"`)) {
		t.Error("the answers file must record the model that answered, as the provider named it")
	}

	// 4. scan reads the saved answers and agrees with run.
	code, scanned, _ := cli(t, "scan", save, "--rows", rows)
	if code != 0 || !strings.Contains(scanned, "RESULT: MEETS your 5% error ceiling at cut-off 0.70") || srv.asked() != 400 {
		t.Errorf("scan: exit %d\n%s", code, scanned)
	}
	var js struct {
		Verdict string `json:"verdict"`
		Look    int    `json:"look"`
		Scored  int    `json:"scored"`
	}
	_, out, _ = cli(t, "scan", save, "--json")
	if json.Unmarshal([]byte(out), &js) != nil || js.Verdict != "MEETS" || js.Look != 2 || js.Scored != 400 {
		t.Errorf("scan --json: %+v", js)
	}

	// 5. More rows are labelled and added to the file. Only they are sent.
	more, _ := os.ReadFile(rowsFile(t, dir, "more.csv", "paid-on-time", 2, 200))
	f, _ := os.OpenFile(rows, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.Write(more[bytes.IndexByte(more, '\n')+1:])
	_ = f.Close()
	code, out, errOut = cli(t, base...)
	if srv.asked() != 600 || code != 0 || !strings.Contains(out, "600 rows, 600 answered") || !strings.Contains(out, "Look 3") {
		t.Fatalf("after adding 200 rows: %d requests, exit %d\n%s\n%s", srv.asked(), code, out, errOut)
	}

	// 6. A label is changed to what the model said. No request is made, and
	// the report says a label changed and what the score was before.
	text, _ := os.ReadFile(rows)
	lines := strings.Split(string(text), "\n")
	var changed string
	for i, l := range lines[1:] {
		// Find a row the stand-in gets wrong while sure of itself: none are,
		// so take one it is unsure and wrong about.
		id, rest, _ := strings.Cut(l, ",")
		if strings.HasSuffix(rest, ",yes") && wrongFor(rest[:len(rest)-4]) {
			lines[i+1] = id + "," + rest[:len(rest)-4] + ",no"
			changed = id
			break
		}
	}
	if changed == "" {
		t.Fatal("no row to change")
	}
	_ = os.WriteFile(rows, []byte(strings.Join(lines, "\n")), 0o600)
	code, out, _ = cli(t, base...)
	if srv.asked() != 600 {
		t.Errorf("a changed label needs no new answer, but %d requests were made", srv.asked()-600)
	}
	if !strings.Contains(flat(out), "1 label was changed after the model answered, 1 of them to the model's own answer") || !strings.Contains(out, changed) {
		t.Errorf("exit %d; the report must say which label changed:\n%s", code, out)
	}

	// 7. A row's text is rewritten. Its old answer no longer applies, so
	// that one row is asked again.
	srv.mu.Lock()
	srv.truth["Invoice 1 was due on 2026-03-01. The customer paid on 2026-03-09."] = "no"
	srv.mu.Unlock()
	lines[1] = strings.SplitN(lines[1], ",", 2)[0] + `,Invoice 1 was due on 2026-03-01. The customer paid on 2026-03-09.,no`
	_ = os.WriteFile(rows, []byte(strings.Join(lines, "\n")), 0o600)
	code, out, errOut = cli(t, base...)
	if srv.asked() != 601 {
		t.Errorf("a rewritten row must be asked again, and only it: %d new requests\n%s", srv.asked()-600, errOut)
	}
	if !strings.Contains(out, "600 rows, 600 answered") {
		t.Errorf("exit %d\n%s", code, out)
	}

	// 8. The same file name for another model is refused, and left alone.
	before, _ := os.ReadFile(save)
	args := append([]string{}, base...)
	args[5] = "another-model"
	code, _, errOut = cli(t, args...)
	after, _ := os.ReadFile(save)
	if code != 2 || !strings.Contains(errOut, "another model (stand-in)") || !bytes.Equal(before, after) || srv.asked() != 601 {
		t.Errorf("another model into the same file: exit %d, %s", code, errOut)
	}
}

// wrongFor says whether the stand-in answers this text wrongly. It repeats
// the stand-in's rule; the two are kept side by side.
func wrongFor(text string) bool {
	text = strings.Trim(text, `"`)
	h := fnv.New32a()
	_, _ = h.Write([]byte(text))
	n := h.Sum32()
	return n%10 == 0 && n%20 != 0
}

func TestRun_AChoiceQuestionReadFromTheLabels(t *testing.T) {
	t.Setenv(keyVar, testKey)
	dir := t.TempDir()
	p, _ := packs.Find("approval-tier")
	srv := newStandIn(t)
	srv.know(p, 4, 300)
	rows := rowsFile(t, dir, "tiers.csv", "approval-tier", 4, 300)
	t.Chdir(dir)
	code, out, errOut := cli(t, "run", rows, "--endpoint", srv.srv.URL+"/v1", "--model", "m", "--question", p.Question.Text, "--parallel", "8")
	if code != 0 || !strings.Contains(out, "MEETS") || srv.asked() != 300 {
		t.Fatalf("exit %d, %d requests\n%s\n%s", code, srv.asked(), out, errOut)
	}
	if !strings.Contains(errOut, "Answers read from your labels: director, manager, standard.") {
		t.Errorf("the answers taken from the labels must be said:\n%s", errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "tiers-m.answers.jsonl")); err != nil {
		t.Errorf("the default file name: %v", err)
	}
	// pack run brings its own rows and question.
	srv.know(p, 9, 120)
	code, out, errOut = cli(t, "pack", "run", "approval-tier", "--seed", "9", "--count", "120", "--endpoint", srv.srv.URL, "--model", "m")
	// 120 rows are too few to prove 5% with one answer in ten set aside.
	if code != 1 || srv.asked() != 420 || !strings.Contains(out, "120 rows, 120 answered") || !strings.Contains(out, "RESULT: UNPROVEN") {
		t.Errorf("pack run: exit %d, %d requests\n%s\n%s", code, srv.asked(), out, errOut)
	}
}

func TestRun_WhenTheProviderRefuses(t *testing.T) {
	t.Setenv(keyVar, testKey)
	dir := t.TempDir()
	p, _ := packs.Find("email-present")
	rows := rowsFile(t, dir, "rows.csv", "email-present", 1, 240)
	q := []string{"--model", "m", "--question", p.Question.Text, "--yes-no", "--parallel", "1"}

	// A wrong key: one request, then stop. Nothing about the rows is recorded.
	srv := newStandIn(t)
	srv.know(p, 1, 240)
	srv.status.Store(401)
	srv.body = `{"error":{"message":"Incorrect API key provided: ` + testKey + `","code":"invalid_api_key"}}`
	save := filepath.Join(dir, "a.jsonl")
	code, out, errOut := cli(t, append([]string{"run", rows, "--endpoint", srv.srv.URL, "--save", save}, q...)...)
	if code != 2 || out != "" || !strings.Contains(errOut, "401") || !strings.Contains(errOut, "Every row would fail the same way") {
		t.Errorf("a refused key: exit %d\n%s\n%s", code, out, errOut)
	}
	raw, _ := os.ReadFile(save)
	if n := bytes.Count(raw, []byte("\n")); n != 1 {
		t.Errorf("a refusal that stops the run must not be recorded against a row; the file has %d lines", n)
	}
	// With the key fixed, the same command carries on from nothing lost.
	srv.status.Store(0)
	if code, out, _ := cli(t, append([]string{"run", rows, "--endpoint", srv.srv.URL, "--save", save}, q...)...); code != 0 || !strings.Contains(out, "240 rows, 240 answered") {
		t.Errorf("after the key is fixed: exit %d\n%s", code, out)
	}

	// A server that is down: every row is tried, the first ten fail, the run
	// stops instead of going through all 240.
	down := newStandIn(t)
	down.status.Store(503)
	save2 := filepath.Join(dir, "b.jsonl")
	code, _, errOut = cli(t, append([]string{"run", rows, "--endpoint", down.srv.URL, "--save", save2}, q...)...)
	if code != 2 || !strings.Contains(errOut, "the first 10 rows all failed") {
		t.Errorf("a server that is down: exit %d\n%s", code, errOut)
	}

	// Things that stop a run before anything is sent.
	for name, args := range map[string][]string{
		"http to another computer":    {"run", rows, "--endpoint", "http://api.example.com", "--model", "m", "--question", "q", "--yes-no"},
		"no question":                 {"run", rows, "--endpoint", srv.srv.URL, "--model", "m", "--yes-no"},
		"no model":                    {"run", rows, "--endpoint", srv.srv.URL, "--question", "q", "--yes-no"},
		"no endpoint":                 {"run", rows, "--model", "m", "--question", "q", "--yes-no"},
		"a key in a header":           {"run", rows, "--endpoint", srv.srv.URL, "--model", "m", "--question", "q", "--yes-no", "--header", "Authorization: Bearer x"},
		"labels that are not answers": {"run", rows, "--endpoint", srv.srv.URL, "--model", "m", "--question", "q", "--options", "red,green"},
	} {
		asked := srv.asked()
		if code, _, errOut := cli(t, append(args, "--save", filepath.Join(dir, "c.jsonl"))...); code != 2 || errOut == "" || srv.asked() != asked {
			t.Errorf("%s: exit %d, %d requests, %q", name, code, srv.asked()-asked, errOut)
		}
	}
}

// A person who kept their own record of what a model said can use it as it
// is, and two such records can be compared.
func TestScanAndCompare_ARecordAPersonKept(t *testing.T) {
	dir := t.TempDir()
	var a, b strings.Builder
	a.WriteString("ticket,expected,model_answer,confidence\n")
	b.WriteString("ticket,expected,model_answer,confidence\n")
	for i := 0; i < 300; i++ {
		label := []string{"refund", "repair", "other"}[i%3]
		ansA, ansB := label, label
		if i%25 == 0 {
			ansA = "other"
			if label == "other" {
				ansA = "refund"
			}
		}
		if i%6 == 0 {
			ansB = "other"
			if label == "other" {
				ansB = "refund"
			}
		}
		fmt.Fprintf(&a, "T%d,%s,%s,%d\n", i, label, ansA, 90+i%10)
		fmt.Fprintf(&b, "T%d,%s,%s,%d\n", i, label, ansB, 90+i%10)
	}
	pa, pb := filepath.Join(dir, "model-a.csv"), filepath.Join(dir, "model-b.csv")
	_ = os.WriteFile(pa, []byte(a.String()), 0o600)
	_ = os.WriteFile(pb, []byte(b.String()), 0o600)
	before, _ := os.ReadFile(pa)

	code, out, _ := cli(t, "scan", pa)
	if code != 1 || !strings.Contains(out, "288 of 300 right") || !strings.Contains(flat(out), "divided by 100") {
		t.Errorf("scan of a kept record: exit %d\n%s", code, out)
	}
	if after, _ := os.ReadFile(pa); !bytes.Equal(before, after) {
		t.Error("scan changed a file it did not write")
	}
	code, out, _ = cli(t, "compare", pa, pb)
	if code != 0 || !strings.Contains(out, "RESULT: model-a.csv was right more often on these rows") {
		t.Errorf("compare: exit %d\n%s", code, out)
	}
	if code, _, errOut := cli(t, "scan", filepath.Join(dir, "missing.csv")); code != 2 || errOut == "" {
		t.Errorf("a missing file: exit %d", code)
	}
}

// Every time a result is shown for answers that have grown, the file keeps
// count, whichever command showed it. A look that could not have proven
// anything is not counted.
func TestLooks_AreCountedWhicheverCommandShowsTheResult(t *testing.T) {
	t.Setenv(keyVar, testKey)
	dir := t.TempDir()
	p, _ := packs.Find("totals-add-up")
	srv := newStandIn(t)
	srv.know(p, 1, 500)
	rows := rowsFile(t, dir, "rows.csv", "totals-add-up", 1, 500)
	save := filepath.Join(dir, "a.jsonl")
	base := []string{"run", rows, "--endpoint", srv.srv.URL, "--model", "m", "--question", p.Question.Text, "--yes-no", "--save", save}
	looks := func() string {
		raw, _ := os.ReadFile(save)
		var got []string
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(l, `{"look"`) {
				got = append(got, l)
			}
		}
		return strings.Join(got, " ")
	}

	// 60 answers cannot prove a 5% ceiling whatever they are.
	_, out, _ := cli(t, append(base, "--limit", "60")...)
	if !strings.Contains(out, "RESULT: TOO FEW ROWS") || looks() != "" {
		t.Fatalf("60 rows: looks %q\n%s", looks(), out)
	}
	if _, out, _ = cli(t, "scan", save); !strings.Contains(out, "TOO FEW ROWS") || looks() != "" {
		t.Errorf("scanning it: looks %q", looks())
	}

	// 200 answers can. This is the first look that counts.
	_, out, _ = cli(t, append(base, "--limit", "140")...)
	if looks() != `{"look":200}` || strings.Contains(out, "Look 2") {
		t.Fatalf("200 rows: looks %q\n%s", looks(), out)
	}

	// A run that died before printing its report leaves no note. Reading the
	// answers with scan is then the look, and scan notes it.
	raw, _ := os.ReadFile(save)
	_ = os.WriteFile(save, bytes.Replace(raw, []byte(`{"look":200}`+"\n"), nil, 1), 0o600)
	if looks() != "" {
		t.Fatal("the note was not removed")
	}
	if _, out, _ = cli(t, "scan", save); looks() != `{"look":200}` || strings.Contains(out, "Look 2") {
		t.Errorf("scan must note the look it shows: %q", looks())
	}
	cli(t, "scan", save, "--json")
	cli(t, "compare", save, save)
	if looks() != `{"look":200}` {
		t.Errorf("showing the same answers again is not a new look: %q", looks())
	}

	// The rest of the rows: a second look, held to the stricter bar.
	code, out, _ := cli(t, base...)
	if looks() != `{"look":200} {"look":500}` || !strings.Contains(out, "Look 2") || code != 0 {
		t.Errorf("500 rows: exit %d, looks %q\n%s", code, looks(), out)
	}
}

// The README shows the top of the demonstration and the planning table. If
// either changes, the README is wrong until it is changed too.
func TestReadme_ShowsWhatTheToolPrints(t *testing.T) {
	raw, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme := string(raw)
	_, demo, _ := cli(t, "demo")
	_, plan, _ := cli(t, "plan")
	check := func(what, printed, from, to string) {
		i := strings.Index(printed, from)
		j := strings.Index(printed, to)
		if i < 0 || j < i {
			t.Fatalf("%s: the tool no longer prints the part the README shows", what)
		}
		for _, line := range strings.Split(strings.TrimRight(printed[i:j+len(to)], "\n"), "\n") {
			if strings.TrimSpace(line) != "" && !strings.Contains(readme, strings.TrimRight(line, " ")) {
				t.Errorf("%s: the README does not have the line %q", what, line)
			}
		}
	}
	check("demo", demo, "RESULT: MEETS", "These rows rule out an error rate above 4.0%.")
	check("plan", plan, "  if the model is really wrong", "1,411")
	for _, cmd := range []string{"demo", "plan", "labels", "run", "scan", "compare", "pack list", "pack run", "pack rows"} {
		if !strings.Contains(readme, "decidecheck "+cmd) {
			t.Errorf("the README never shows: decidecheck %s", cmd)
		}
	}
	if !strings.Contains(readme, keyVar) {
		t.Errorf("the README does not name %s", keyVar)
	}
	// Every picture the README shows has to be in the repository.
	shown := regexp.MustCompile(`(?:src|srcset)="([^"]+)"`).FindAllStringSubmatch(readme, -1)
	if len(shown) < 2 {
		t.Errorf("the README shows %d pictures, want the logo for light and dark", len(shown))
	}
	for _, m := range shown {
		if st, err := os.Stat(m[1]); err != nil || st.Size() == 0 {
			t.Errorf("the README shows %s, which is not in the repository", m[1])
		}
	}
}

// An id used on two rows must not leave a run that can never finish: the
// first row has the id, the report names it, and nothing is asked twice.
func TestRun_AnIdUsedTwice(t *testing.T) {
	t.Setenv(keyVar, testKey)
	dir := t.TempDir()
	p, _ := packs.Find("email-present")
	srv := newStandIn(t)
	srv.know(p, 3, 200)
	rows := rowsFile(t, dir, "rows.csv", "email-present", 3, 200)
	raw, _ := os.ReadFile(rows)
	raw = bytes.Replace(raw, []byte("email-present-3-200,"), []byte("email-present-3-199,"), 1)
	_ = os.WriteFile(rows, raw, 0o600)
	args := []string{"run", rows, "--endpoint", srv.srv.URL, "--model", "m", "--question", p.Question.Text, "--yes-no", "--save", filepath.Join(dir, "a.jsonl")}
	code, out, errOut := cli(t, args...)
	if code != 0 || srv.asked() != 199 || strings.Contains(out, "no answer yet") || strings.Contains(out, "text has changed") {
		t.Fatalf("exit %d, %d requests\n%s\n%s", code, srv.asked(), out, errOut)
	}
	if !strings.Contains(flat(out), "1 id is used on more than one row: email-present-3-199") {
		t.Errorf("the report must name the id:\n%s", out)
	}
	if cli(t, args...); srv.asked() != 199 {
		t.Errorf("running again asked %d more", srv.asked()-199)
	}
}

// What happened on the first real use: the stand-ins from the instructions
// were run as they stood. Nothing may be sent, no file may be left behind,
// and the message has to say what to put there.
func TestRun_TheStandInsFromTheInstructions(t *testing.T) {
	t.Setenv(keyVar, testKey)
	dir := t.TempDir()
	t.Chdir(dir)
	code, out, errOut := cli(t, "pack", "run", "paid-on-time", "--endpoint", "URL", "--model", "MODEL", "--limit", "20")
	if code != 2 || out != "" || !strings.Contains(errOut, "--endpoint URL and --model MODEL are the stand-ins") {
		t.Errorf("--endpoint URL --model MODEL: exit %d\n%s", code, errOut)
	}
	if code, _, errOut := cli(t, "pack", "run", "paid-on-time", "--endpoint", "URL", "--model", "nimble"); code != 2 || !strings.Contains(errOut, "--endpoint URL is the stand-in") {
		t.Errorf("--endpoint URL: exit %d\n%s", code, errOut)
	}
	srv := newStandIn(t)
	code, _, errOut = cli(t, "pack", "run", "paid-on-time", "--endpoint", srv.srv.URL, "--model", "MODEL", "--limit", "20")
	if code != 2 || !strings.Contains(errOut, "--model MODEL") || srv.asked() != 0 {
		t.Errorf("--model MODEL: exit %d, %d requests\n%s", code, srv.asked(), errOut)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 0 {
		t.Errorf("files left behind: %v", left)
	}
}

// A run to a wrong address gets no answers. Correcting the address and
// running again must work under the same file name, and the failed run must
// not claim that answers arrived.
func TestRun_AWrongAddressThenTheRightOne(t *testing.T) {
	t.Setenv(keyVar, testKey)
	dir := t.TempDir()
	p, _ := packs.Find("paid-on-time")
	srv := newStandIn(t)
	srv.know(p, 1, 200)
	save := filepath.Join(dir, "a.jsonl")

	// Nothing listens here.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := "http://" + l.Addr().String()
	_ = l.Close()
	code, _, errOut := cli(t, "pack", "run", "paid-on-time", "--count", "200", "--endpoint", dead, "--model", "m", "--save", save)
	if code != 2 || !strings.Contains(errOut, "nothing is answering") || !strings.Contains(errOut, "No row was answered") || strings.Contains(errOut, "did arrive") {
		t.Fatalf("a dead address: exit %d\n%s", code, errOut)
	}
	if strings.Count(errOut, "nothing is answering") != 1 {
		t.Errorf("the reason is said more than once:\n%s", errOut)
	}
	code, out, errOut := cli(t, "pack", "run", "paid-on-time", "--count", "200", "--endpoint", srv.srv.URL, "--model", "m", "--save", save)
	if code != 0 || srv.asked() != 200 || !strings.Contains(out, "200 rows, 200 answered") {
		t.Errorf("the corrected run: exit %d, %d requests\n%s\n%s", code, srv.asked(), out, errOut)
	}
}
