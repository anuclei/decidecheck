// Package provider asks a decision model one question about one row, over
// the System One request format (POST .../v1/systemone) that TypeSafe
// defined and that other hosts and local runners also serve.
//
// The request and answer shapes here were taken from three places: a client
// that had been checked against TypeSafe's live API (September 2026), and
// the published references of two other servers of the same format. This
// package itself has not met a real provider: see the README.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/anuclei/decidecheck/internal/data"
)

// Client sends rows to one endpoint.
type Client struct {
	url     string
	host    string
	key     string
	headers map[string]string
	http    *http.Client
	// Attempts is how often one row is tried before it is recorded as failed.
	Attempts int
	sleep    func(context.Context, time.Duration) error
}

const path = "/v1/systemone"

// New checks the address and builds a client. key may be empty: a model
// running on this computer needs none.
//
// The address must be https. Plain http is taken only for this computer
// itself, because the key and the rows travel in the request.
func New(endpoint, key string, headers []string) (*Client, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil, errors.New("no endpoint given. Example: --endpoint https://api.example.com")
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%q is not an address this tool can read", endpoint)
	}
	if why := Placeholder(u.Hostname()); why != "" {
		return nil, fmt.Errorf("--endpoint %s %s. Put your provider's own address there, such as https://api.your-provider.com, or http://localhost:11434 for a model on this computer", u.Hostname(), why)
	}
	if u.User != nil {
		return nil, errors.New("the endpoint has a user name or password in it. Put the key in DECIDECHECK_API_KEY instead")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the endpoint has a query string. Give only the address; a key goes in DECIDECHECK_API_KEY and anything else in --header")
	}
	local := isLocal(u.Hostname())
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && local:
	case u.Scheme == "http":
		return nil, fmt.Errorf("refusing to send your rows and key to %s without encryption. Use https://", u.Host)
	default:
		return nil, fmt.Errorf("the endpoint must start with https:// (or http:// for a model on this computer), not %s://", u.Scheme)
	}
	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, path):
	case strings.HasSuffix(p, "/v1"):
		p += "/systemone"
	default:
		p += path
	}
	u.Path = p
	c := &Client{
		url: u.String(), host: u.Host, key: strings.TrimSpace(key), headers: map[string]string{},
		Attempts: 4,
		http: &http.Client{
			Timeout: 90 * time.Second,
			// A redirect would carry the key to an address nobody typed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		},
	}
	for _, h := range headers {
		name, value, ok := strings.Cut(h, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || strings.ContainsAny(name, " \t\r\n") || strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("--header %q is not of the form \"Name: value\"", h)
		}
		switch strings.ToLower(name) {
		case "authorization", "content-type", "content-length", "host":
			return nil, fmt.Errorf("--header cannot set %s. The key goes in DECIDECHECK_API_KEY", name)
		}
		c.headers[name] = value
	}
	return c, nil
}

// Placeholder says why a value is a stand-in copied from the documentation
// and not a real address or name, or "" when it is not one. Without this the
// stand-in is sent to the network as if it were real.
func Placeholder(v string) string {
	l := strings.ToLower(strings.Trim(strings.TrimSpace(v), "<>[]{}"))
	switch l {
	case "url", "endpoint", "host", "address", "model", "name", "model-name", "your-model", "...", "xxx":
		return "is the stand-in from the instructions, not a real value"
	}
	if l == "example.com" || l == "example.org" || l == "example.net" ||
		strings.HasSuffix(l, ".example.com") || strings.HasSuffix(l, ".example.org") || strings.HasSuffix(l, ".example.net") ||
		strings.HasSuffix(l, ".example") || strings.HasSuffix(l, ".your-provider.com") {
		return "is the example address from the documentation"
	}
	return ""
}

func isLocal(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Host is the host name rows are sent to.
func (c *Client) Host() string { return c.host }

// SetSleep replaces how the client waits between attempts. Tests use it so
// that a retry does not take real time.
func (c *Client) SetSleep(f func(context.Context, time.Duration) error) { c.sleep = f }

// Local reports whether the endpoint is this computer.
func (c *Client) Local() bool {
	h, _, err := net.SplitHostPort(c.host)
	if err != nil {
		h = c.host
	}
	return isLocal(strings.Trim(h, "[]"))
}

// Result is one usable answer.
type Result struct {
	Answer string
	// Score is the probability the model gave its own answer (Kind
	// data.Probability), or the provider's "confidence" when it reported no
	// probabilities (Kind data.Confidence). Nil when it reported neither.
	Score *float64
	Kind  string
	Probs map[string]float64
	Model string
}

// Error is a row the provider gave no usable answer to. It never carries the
// provider's own text into a file: Code is a short word of ours or a word of
// the provider's that has the shape of a code.
type Error struct {
	Status int
	Code   string
	// Detail is one line for the terminal, to help a person fix the cause.
	Detail string
	// Fatal: trying other rows will fail the same way (the key was refused,
	// the model does not exist, the address is wrong).
	Fatal bool
	// Temporary: worth trying again.
	Temporary bool
	after     time.Duration
}

func (e *Error) Error() string {
	s := e.Code
	if e.Status != 0 {
		s = fmt.Sprintf("HTTP %d %s", e.Status, e.Code)
	}
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return strings.TrimSpace(s)
}

// question is the wire form of one question.
type question struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

// qName is the name the one question is sent under.
const qName = "q"

// Body builds the request for one row. Exported for the tests and so that
// the README can show exactly what is sent.
func Body(model string, q data.Question, row data.Row) ([]byte, error) {
	wq := question{Instructions: q.Text}
	switch q.Type {
	case data.YesNo:
		wq.Type = "noul"
	case data.Choice:
		if len(q.Options) < 2 {
			return nil, errors.New("a choice needs at least two answers")
		}
		wq.Type = "choice"
		crit := map[string]string{}
		for _, o := range q.Options {
			// Every server of this format takes a description per option.
			// Whether every one takes an empty one is not known, so an
			// option with none is described by its own name.
			d := o.Description
			if d == "" {
				d = o.Name
			}
			crit[o.Name] = d
		}
		wq.Criteria = crit
	default:
		return nil, fmt.Errorf("unknown kind of question %q", q.Type)
	}
	var state any = row.Text
	if row.State != nil {
		state = row.State
	}
	return json.Marshal(struct {
		Model     string              `json:"model"`
		State     any                 `json:"state"`
		Questions map[string]question `json:"questions"`
	}{model, state, map[string]question{qName: wq}})
}

// Ask sends one row and reads the answer, trying again on a busy or failing
// server.
func (c *Client) Ask(ctx context.Context, model string, q data.Question, row data.Row) (*Result, error) {
	body, err := Body(model, q, row)
	if err != nil {
		return nil, &Error{Code: "bad_request", Detail: err.Error(), Fatal: true}
	}
	var last *Error
	for attempt := 1; attempt <= c.Attempts; attempt++ {
		res, err := c.once(ctx, body, q)
		if err == nil {
			return res, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var pe *Error
		if !errors.As(err, &pe) {
			pe = &Error{Code: "failed", Detail: c.scrub(err.Error())}
		}
		last = pe
		if !pe.Temporary || attempt == c.Attempts {
			break
		}
		wait := pe.after
		if wait <= 0 {
			wait = time.Duration(math.Pow(2, float64(attempt-1))) * 500 * time.Millisecond
		}
		if wait > 60*time.Second {
			wait = 60 * time.Second
		}
		if err := c.sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
	return nil, last
}

func (c *Client) once(ctx context.Context, body []byte, q data.Question) (*Result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, &Error{Code: "bad_request", Detail: c.scrub(err.Error()), Fatal: true}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "decidecheck")
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Two failures are the same for every row and are not worth a
		// second attempt: a name no computer answers to, and an address
		// where nothing is listening.
		var dns *net.DNSError
		if errors.As(err, &dns) && dns.IsNotFound {
			return nil, &Error{Code: "no_such_host", Fatal: true,
				Detail: "there is no computer named " + c.host + ". Check the address given with --endpoint"}
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			detail := "nothing is answering at " + c.host + ". Check the address given with --endpoint"
			if c.Local() {
				detail = "nothing is answering at " + c.host + ". Is the model running on this computer?"
			}
			return nil, &Error{Code: "nothing_listening", Fatal: true, Detail: detail}
		}
		var ne net.Error
		code := "unreachable"
		if errors.As(err, &ne) && ne.Timeout() {
			code = "timeout"
		}
		// The transport's error quotes the address; say only the host.
		return nil, &Error{Code: code, Detail: "no answer from " + c.host, Temporary: true}
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, &Error{Status: res.StatusCode, Code: "cut_short", Temporary: true}
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		to := ""
		if u, err := url.Parse(res.Header.Get("Location")); err == nil && u.Host != "" {
			to = " to " + u.Host
		}
		return nil, &Error{Status: res.StatusCode, Code: "redirected", Fatal: true,
			Detail: "the endpoint redirects" + to + ". Give the final address; this tool does not follow a redirect with your key"}
	}
	if res.StatusCode >= 400 {
		return nil, c.failure(res, raw)
	}
	return parse(raw, q)
}

var codeShape = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// failure reads the error bodies servers of this format are known to send:
// {"detail": {"error_type": ...}}, {"detail": [{"loc": ..., "msg": ...}]}
// and {"error": "..."} or {"error": {"message": ..., "type"/"code": ...}}.
func (c *Client) failure(res *http.Response, raw []byte) *Error {
	e := &Error{Status: res.StatusCode, Code: "refused"}
	var body struct {
		Detail json.RawMessage `json:"detail"`
		Error  json.RawMessage `json:"error"`
	}
	msg := ""
	if json.Unmarshal(raw, &body) == nil {
		switch {
		case len(body.Detail) > 0 && body.Detail[0] == '{':
			var d struct {
				ErrorType string `json:"error_type"`
				Message   string `json:"message"`
			}
			if json.Unmarshal(body.Detail, &d) == nil {
				if codeShape.MatchString(d.ErrorType) {
					e.Code = d.ErrorType
				}
				msg = d.Message
			}
		case len(body.Detail) > 0 && body.Detail[0] == '[':
			var list []struct {
				Loc []any  `json:"loc"`
				Msg string `json:"msg"`
			}
			if json.Unmarshal(body.Detail, &list) == nil && len(list) > 0 {
				e.Code = "validation_error"
				parts := make([]string, 0, len(list[0].Loc))
				for _, l := range list[0].Loc {
					parts = append(parts, fmt.Sprint(l))
				}
				msg = strings.Join(parts, ".") + ": " + list[0].Msg
			}
		case len(body.Detail) > 0 && body.Detail[0] == '"':
			_ = json.Unmarshal(body.Detail, &msg)
		case len(body.Error) > 0 && body.Error[0] == '"':
			_ = json.Unmarshal(body.Error, &msg)
		case len(body.Error) > 0 && body.Error[0] == '{':
			var d struct {
				Message string `json:"message"`
				Type    string `json:"type"`
				Code    any    `json:"code"`
			}
			if json.Unmarshal(body.Error, &d) == nil {
				if s, ok := d.Code.(string); ok && codeShape.MatchString(s) {
					e.Code = s
				} else if codeShape.MatchString(d.Type) {
					e.Code = d.Type
				}
				msg = d.Message
			}
		}
	}
	e.Detail = c.scrub(oneLine(msg, 200))
	switch res.StatusCode {
	case 401, 403:
		e.Fatal = true
		if e.Detail == "" {
			e.Detail = "the provider refused the key"
			if c.key == "" {
				e.Detail = "the provider wants a key and DECIDECHECK_API_KEY is not set"
			}
		}
	case 402:
		e.Fatal = true
		if e.Detail == "" {
			e.Detail = "the provider says the account cannot pay for this"
		}
	case 404, 405:
		e.Fatal = true
		if e.Detail == "" {
			e.Detail = "nothing answers at this address, or the model does not exist there"
		}
	case 408, 425, 429, 500, 502, 503, 504, 529:
		e.Temporary = true
		if s, err := strconv.Atoi(strings.TrimSpace(res.Header.Get("Retry-After"))); err == nil && s > 0 {
			e.after = time.Duration(s) * time.Second
		}
	}
	return e
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// scrub takes the key out of anything about to be shown.
func (c *Client) scrub(s string) string {
	if c.key != "" {
		s = strings.ReplaceAll(s, c.key, "[key]")
	}
	return s
}

// parse reads a 200 answer.
func parse(raw []byte, q data.Question) (*Result, error) {
	bad := func(why string) error {
		return &Error{Status: 200, Code: "unreadable_answer", Detail: why}
	}
	var out struct {
		Model        string                     `json:"model"`
		ModelVersion string                     `json:"model_version"`
		Answers      map[string]json.RawMessage `json:"answers"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, bad("the answer is not JSON")
	}
	rawAns, ok := out.Answers[qName]
	if !ok {
		if len(out.Answers) != 1 {
			return nil, bad("the answer does not hold the question that was asked")
		}
		for _, v := range out.Answers {
			rawAns = v
		}
	}
	var a struct {
		Type          string             `json:"type"`
		Choice        *string            `json:"choice"`
		Noul          *float64           `json:"noul"`
		Confidence    *float64           `json:"confidence"`
		Probabilities map[string]float64 `json:"probabilities"`
	}
	if err := json.Unmarshal(rawAns, &a); err != nil {
		return nil, bad("the answer has an unexpected shape")
	}
	res := &Result{Model: out.ModelVersion}
	if res.Model == "" {
		res.Model = out.Model
	}
	unit := func(v float64) bool { return !math.IsNaN(v) && v >= 0 && v <= 1 }
	switch q.Type {
	case data.YesNo:
		if a.Noul == nil {
			return nil, bad("a yes/no question was answered without a probability")
		}
		p := *a.Noul
		if !unit(p) {
			return nil, bad("the probability is not between 0 and 1")
		}
		res.Answer, res.Kind = "no", data.Probability
		score := 1 - p
		if p >= 0.5 {
			res.Answer, score = "yes", p
		}
		res.Score = &score
		res.Probs = map[string]float64{"yes": p, "no": 1 - p}
	case data.Choice:
		if a.Choice == nil {
			return nil, bad("a choice question was answered without a choice")
		}
		name, ok := q.Canonical(*a.Choice)
		if !ok {
			return nil, bad("the model chose something that is not one of the answers")
		}
		res.Answer = name
		if len(a.Probabilities) > 0 {
			probs := map[string]float64{}
			for k, v := range a.Probabilities {
				n, ok := q.Canonical(k)
				if !ok || !unit(v) {
					return nil, bad("the probabilities name something that is not one of the answers, or are not between 0 and 1")
				}
				probs[n] = v
			}
			res.Probs = probs
			if p, ok := probs[name]; ok {
				res.Score, res.Kind = &p, data.Probability
			}
		}
		if res.Score == nil && a.Confidence != nil && unit(*a.Confidence) {
			c := *a.Confidence
			res.Score, res.Kind = &c, data.Confidence
		}
	}
	return res, nil
}
