package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anuclei/decidecheck/internal/data"
)

var yesNo = data.Question{Type: data.YesNo, Text: "The payment was late."}
var choice = data.Question{Type: data.Choice, Text: "Which team?", Options: []data.Option{
	{Name: "billing", Description: "money questions"}, {Name: "technical"}, {Name: "Shipping"}}}

func TestNew_WhereRowsAndKeyMayGo(t *testing.T) {
	ok := map[string]string{
		"https://api.acme-models.com":               "https://api.acme-models.com/v1/systemone",
		"api.acme-models.com":                       "https://api.acme-models.com/v1/systemone",
		"https://api.acme-models.com/v1":            "https://api.acme-models.com/v1/systemone",
		"https://api.acme-models.com/v1/systemone/": "https://api.acme-models.com/v1/systemone",
		"https://gw.acme-models.com/ai/typesafe":    "https://gw.acme-models.com/ai/typesafe/v1/systemone",
		"http://localhost:11434":                    "http://localhost:11434/v1/systemone",
		"http://127.0.0.1:8080/v1":                  "http://127.0.0.1:8080/v1/systemone",
		"http://[::1]:8080":                         "http://[::1]:8080/v1/systemone",
	}
	for in, want := range ok {
		c, err := New(in, "k", nil)
		if err != nil || c.url != want {
			t.Errorf("New(%q) = %v, %v; want %q", in, c, err, want)
		}
	}
	bad := map[string]string{
		"http://api.acme-models.com":          "without encryption",
		"http://localhost.acme-models.com":    "without encryption",
		"https://user:pw@api.acme-models.com": "user name or password",
		"https://api.acme-models.com?key=abc": "query string",
		"ftp://api.acme-models.com":           "must start with https://",
		"":                                    "no endpoint",
	}
	for in, want := range bad {
		if _, err := New(in, "k", nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("New(%q): %v, want an error saying %q", in, err, want)
		}
	}
	for _, h := range []string{"Authorization: Bearer x", "no-colon", "Bad Name: x", "X: a\r\nb"} {
		if _, err := New("https://api.acme-models.com", "k", []string{h}); err == nil {
			t.Errorf("header %q was accepted", h)
		}
	}
	c, err := New("https://api.acme-models.com", "k", []string{"S1-Region: eu"})
	if err != nil || c.headers["S1-Region"] != "eu" {
		t.Errorf("an ordinary header: %v %v", c, err)
	}
}

// The request must be exactly the shape the three references agree on.
func TestBody_IsTheSystemOneRequest(t *testing.T) {
	got, err := Body("jev-1.13.0", choice, data.Row{Text: "I was charged twice"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"jev-1.13.0","state":"I was charged twice","questions":{"q":{"type":"choice","instructions":"Which team?","criteria":{"Shipping":"Shipping","billing":"money questions","technical":"technical"}}}}`
	if string(got) != want {
		t.Errorf("choice body\n got %s\nwant %s", got, want)
	}
	got, _ = Body("m", yesNo, data.Row{State: json.RawMessage(`{"due":"2026-03-01","paid":"2026-03-04"}`)})
	want = `{"model":"m","state":{"due":"2026-03-01","paid":"2026-03-04"},"questions":{"q":{"type":"noul","instructions":"The payment was late."}}}`
	if string(got) != want {
		t.Errorf("yes/no body with a structured row\n got %s\nwant %s", got, want)
	}
}

// liveShaped is the answer shape recorded from TypeSafe's live API on
// 2026-09-18 by the client this one was written from. Note that
// "confidence" (0.85) is not the probability of the chosen answer (0.9).
const liveShaped = `{"model":"jev-1.13.0","answers":{"q":{"type":"choice","choice":"technical","confidence":0.85,"probabilities":{"billing":0.1,"technical":0.9,"Shipping":0.0}}},"usage":{"input_tokens":710,"output_tokens":112}}`

func TestParse_AnswerShapes(t *testing.T) {
	r, err := parse([]byte(liveShaped), choice)
	if err != nil {
		t.Fatal(err)
	}
	if r.Answer != "technical" || r.Score == nil || *r.Score != 0.9 || r.Kind != data.Probability || r.Model != "jev-1.13.0" {
		t.Errorf("choice = %+v (score %v): the score must be the probability of the answer, 0.9, never the confidence figure 0.85", r, r.Score)
	}
	r, err = parse([]byte(`{"model":"jev-1.13.0","answers":{"q":{"type":"noul","noul":0.94}}}`), yesNo)
	if err != nil || r.Answer != "yes" || *r.Score != 0.94 {
		t.Errorf("yes = %+v %v", r, err)
	}
	r, err = parse([]byte(`{"model":"m","model_version":"s1-fast-7","answers":{"q":{"type":"noul","noul":0.2}}}`), yesNo)
	if err != nil || r.Answer != "no" || *r.Score != 0.8 || r.Model != "s1-fast-7" {
		t.Errorf("no = %+v %v: a probability of 0.2 for yes is an answer of no at 0.8, and model_version names the model", r, err)
	}
	// No probabilities: the confidence figure is kept, marked as what it is.
	r, err = parse([]byte(`{"answers":{"other":{"type":"choice","choice":"BILLING","confidence":0.7}}}`), choice)
	if err != nil || r.Answer != "billing" || r.Kind != data.Confidence || *r.Score != 0.7 {
		t.Errorf("confidence only = %+v %v", r, err)
	}
	r, err = parse([]byte(`{"answers":{"q":{"type":"choice","choice":"billing"}}}`), choice)
	if err != nil || r.Score != nil {
		t.Errorf("no score at all = %+v %v", r, err)
	}
	for name, body := range map[string]string{
		"not JSON":                      `<html>`,
		"an answer outside the options": `{"answers":{"q":{"type":"choice","choice":"sales"}}}`,
		"a yes/no with no probability":  `{"answers":{"q":{"type":"choice","choice":"yes"}}}`,
		"a probability above 1":         `{"answers":{"q":{"type":"noul","noul":94}}}`,
		"two answers, neither ours":     `{"answers":{"a":{"type":"noul","noul":0.5},"b":{"type":"noul","noul":0.5}}}`,
		"no answers":                    `{"answers":{}}`,
	} {
		q := choice
		if strings.Contains(body, "noul") || strings.Contains(name, "yes/no") {
			q = yesNo
		}
		if _, err := parse([]byte(body), q); err == nil {
			t.Errorf("%s was read as an answer", name)
		}
	}
}

func server(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c, err := New(s.URL, "sk-secret-key", []string{"S1-Region: eu"})
	if err != nil {
		t.Fatal(err)
	}
	c.sleep = func(context.Context, time.Duration) error { return nil }
	return c
}

func TestAsk_SendsTheKeyAsABearerAndTheExtraHeader(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer sk-secret-key" || r.Header.Get("S1-Region") != "eu" {
			t.Errorf("request %s %s %v", r.Method, r.URL.Path, r.Header)
		}
		_, _ = io.WriteString(w, `{"model":"m","answers":{"q":{"type":"noul","noul":0.7}}}`)
	})
	if _, err := c.Ask(context.Background(), "m", yesNo, data.Row{Text: "x"}); err != nil {
		t.Fatal(err)
	}
}

// The error bodies servers of this format are documented or recorded to send.
func TestAsk_FailuresAreReadAndNeverLeakTheKey(t *testing.T) {
	cases := []struct {
		name            string
		status          int
		body            string
		code            string
		fatal, tempered bool
	}{
		{"TypeSafe 400 object", 400, `{"detail":{"error_type":"max_tokens_exceeded"}}`, "max_tokens_exceeded", false, false},
		{"TypeSafe 422 list", 422, `{"detail":[{"loc":["body","questions","q","criteria"],"msg":"Field required","type":"missing"}]}`, "validation_error", false, false},
		{"Ollama 404 string", 404, `{"error":"model 'nimble' not found"}`, "refused", true, false},
		{"OpenAI-style 401", 401, `{"error":{"message":"Incorrect API key provided: sk-secret-key","type":"invalid_request_error","code":"invalid_api_key"}}`, "invalid_api_key", true, false},
		{"429", 429, `{}`, "refused", false, true},
		{"a page of HTML", 502, `<html>bad gateway</html>`, "refused", false, true},
	}
	for _, tc := range cases {
		calls := 0
		c := server(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		})
		_, err := c.Ask(context.Background(), "m", yesNo, data.Row{Text: "x"})
		var pe *Error
		if !errors.As(err, &pe) {
			t.Fatalf("%s: error %v is not a provider error", tc.name, err)
		}
		if pe.Status != tc.status || pe.Code != tc.code || pe.Fatal != tc.fatal || pe.Temporary != tc.tempered {
			t.Errorf("%s: %+v", tc.name, pe)
		}
		if strings.Contains(pe.Error(), "sk-secret-key") {
			t.Errorf("%s: the key is in the message: %s", tc.name, pe.Error())
		}
		if want := map[bool]int{true: c.Attempts, false: 1}[tc.tempered]; calls != want {
			t.Errorf("%s: %d requests, want %d", tc.name, calls, want)
		}
	}
}

func TestAsk_TriesAgainWhenTheServerIsBusy(t *testing.T) {
	var calls atomic.Int32
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(503)
			return
		}
		_, _ = io.WriteString(w, `{"model":"m","answers":{"q":{"type":"noul","noul":0.9}}}`)
	})
	var waited []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error { waited = append(waited, d); return nil }
	r, err := c.Ask(context.Background(), "m", yesNo, data.Row{Text: "x"})
	if err != nil || r.Answer != "yes" || calls.Load() != 3 {
		t.Fatalf("%+v %v after %d requests", r, err, calls.Load())
	}
	if len(waited) != 2 || waited[0] != time.Second {
		t.Errorf("waited %v, want the server's own 1 s twice", waited)
	}
}

// A redirect is refused: following it would hand the key to another host.
func TestAsk_DoesNotFollowARedirectWithTheKey(t *testing.T) {
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere++ }))
	defer other.Close()
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/v1/systemone", http.StatusTemporaryRedirect)
	})
	_, err := c.Ask(context.Background(), "m", yesNo, data.Row{Text: "x"})
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != "redirected" || !pe.Fatal {
		t.Fatalf("error = %v", err)
	}
	if elsewhere != 0 {
		t.Error("the request, with its key, was sent to the redirect's address")
	}
}

func TestAsk_StopsWhenToldTo(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		w.WriteHeader(503)
	})
	c.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	if _, err := c.Ask(ctx, "m", yesNo, data.Row{Text: "x"}); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want cancelled", err)
	}
}

// The instructions say --endpoint URL --model MODEL. A person who copies that
// as it stands must be told so, not have "URL" looked up on the network with
// their key ready to send.
func TestNew_RefusesTheStandInsFromTheInstructions(t *testing.T) {
	for _, in := range []string{"URL", "url", "<URL>", "https://URL", "ENDPOINT", "https://api.example.com", "example.com", "https://api.your-provider.com", "https://models.example/v1"} {
		if _, err := New(in, "k", nil); err == nil || !strings.Contains(err.Error(), "your provider's own address") {
			t.Errorf("New(%q): %v, want it refused as a stand-in", in, err)
		}
	}
	for _, name := range []string{"MODEL", "model", "<MODEL>", "NAME"} {
		if Placeholder(name) == "" {
			t.Errorf("%q is a stand-in", name)
		}
	}
	for _, name := range []string{"jev-latest", "s1-fast", "nimble", "my-model", "urlclassifier"} {
		if why := Placeholder(name); why != "" {
			t.Errorf("%q is a real name, refused as: %s", name, why)
		}
	}
}

// A name no computer has, and an address where nothing listens, fail the
// same way for every row: one attempt, and the run is told to stop.
func TestAsk_AnAddressThatCannotWorkStopsAtOnce(t *testing.T) {
	// .invalid is reserved: it never resolves.
	c, err := New("https://no-such-provider.invalid", "sk-secret-key", nil)
	if err != nil {
		t.Fatal(err)
	}
	// The lookup is answered here, so the test does not depend on the
	// network it runs on: this is what a resolver says for an unknown name.
	c.http.Transport = &http.Transport{DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
		return nil, &net.DNSError{Err: "no such host", Name: addr, IsNotFound: true}
	}}
	waits := 0
	c.sleep = func(context.Context, time.Duration) error { waits++; return nil }
	_, err = c.Ask(context.Background(), "m", yesNo, data.Row{Text: "x"})
	var pe *Error
	if !errors.As(err, &pe) || !pe.Fatal || waits != 0 || pe.Code != "no_such_host" {
		t.Fatalf("a name that does not exist: %v (waited %d times)", err, waits)
	}
	if !strings.Contains(pe.Detail, "no computer named no-such-provider.invalid") || strings.Contains(pe.Error(), "sk-secret-key") {
		t.Errorf("detail = %q", pe.Detail)
	}

	// A local port with nothing behind it.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	_ = l.Close()
	c, _ = New("http://"+addr, "", nil)
	c.sleep = func(context.Context, time.Duration) error { waits++; return nil }
	_, err = c.Ask(context.Background(), "m", yesNo, data.Row{Text: "x"})
	if !errors.As(err, &pe) || !pe.Fatal || pe.Code != "nothing_listening" || waits != 0 || !strings.Contains(pe.Detail, "Is the model running") {
		t.Errorf("nothing listening: %+v, waited %d times", pe, waits)
	}
}
