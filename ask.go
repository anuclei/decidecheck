package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/anuclei/decidecheck/internal/check"
	"github.com/anuclei/decidecheck/internal/data"
	"github.com/anuclei/decidecheck/internal/provider"
)

// keyVar is the only place a key is read from. A flag would leave it in the
// shell's history and in the process list.
const keyVar = "DECIDECHECK_API_KEY"

func cmdRun(args []string, stdout, stderr io.Writer) (int, error) {
	c := newFlags("run", true, true, false)
	pos, err := c.parse(args, 1, "run takes one file of rows")
	if err != nil {
		return 0, err
	}
	rows, err := data.ReadRows(pos[0], c.cols)
	if err != nil {
		return 0, fail("%v", err)
	}
	if strings.TrimSpace(c.question) == "" {
		return 0, fail("say what to ask with --question. For example: --question \"The customer is asking for a refund.\" --yes-no")
	}
	q, note, err := c.buildQuestion(rows.Rows)
	if err != nil {
		return 0, err
	}
	if c.save == "" {
		base := strings.TrimSuffix(filepath.Base(pos[0]), filepath.Ext(pos[0]))
		if pos[0] == "-" {
			base = "rows"
		}
		c.save = fmt.Sprintf("%s-%s.answers.jsonl", base, safeName(c.model))
	}
	return ask(c, rows, q, note, stdout, stderr)
}

// lookNotKept is said when the answers file could not take the note that a
// result was shown.
const lookNotKept = "This look could not be noted in the answers file (it could not be written). If you add rows and check again, that check will not know about this one, and its result is less sure than it says."

// tune lets a test adjust the client. Nil outside tests.
var tune func(*provider.Client)

// stopAfter is how many rows in a row may fail, from the start, before the
// run gives up: a run where nothing works should not go through every row.
const stopAfter = 10

// ask sends the rows that have no answer yet, saves each answer as it
// arrives, and prints the report.
func ask(c *common, rows *data.RowSet, q data.Question, note string, stdout, stderr io.Writer) (int, error) {
	opt, err := c.reading()
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(c.model) == "" {
		return 0, fail("name the model to ask with --model")
	}
	if why := provider.Placeholder(c.model); why != "" {
		if provider.Placeholder(c.endpoint) != "" {
			return 0, fail("--endpoint %s and --model %s are the stand-ins from the instructions, not real values. Put your provider's address and the name it gives its model there. For example: --endpoint https://api.your-provider.com --model its-model-name, with both taken from the provider's documentation", c.endpoint, c.model)
		}
		return 0, fail("--model %s %s. Put the name your provider gives its model there", c.model, why)
	}
	if c.parallel < 1 || c.parallel > 32 {
		return 0, fail("--parallel must be between 1 and 32")
	}
	if c.limit < 0 {
		return 0, fail("--limit cannot be negative")
	}
	client, err := provider.New(c.endpoint, os.Getenv(keyVar), c.headers)
	if err != nil {
		return 0, fail("%v", err)
	}
	if tune != nil {
		tune(client)
	}
	data.Resolve(rows.Rows, q)
	var usable []data.Row
	seen := map[string]bool{}
	for _, r := range rows.Rows {
		// A second row with an id already used cannot be told from the
		// first in the answers; the labels section reports it.
		if data.Usable(r) && !seen[r.ID] {
			seen[r.ID] = true
			usable = append(usable, r)
		}
	}
	if len(usable) == 0 {
		return 0, fail("%s has no row with both a text and a label that is one of the answers (%s)", rows.Source, strings.Join(q.Names(), ", "))
	}
	head := data.Header{
		Version: data.FormatVersion, Question: q, Host: client.Host(), Model: c.model, Name: c.name,
		RowsFile: rows.Source,
	}
	w, have, err := data.OpenWriter(c.save, head)
	if err != nil {
		return 0, fail("%v", err)
	}
	// An answer still applies to a row when the row's text is what the model
	// was asked about. A changed label does not need a new answer; a changed
	// text does.
	text := map[string]string{}
	for _, r := range usable {
		text[r.ID] = data.TextDigest(r)
	}
	done := map[string]bool{}
	for _, a := range have {
		if !a.Failed && (a.Text == "" || a.Text == text[a.ID]) {
			if _, ok := text[a.ID]; ok {
				done[a.ID] = true
			}
		}
	}
	var todo []data.Row
	for _, r := range usable {
		if !done[r.ID] {
			todo = append(todo, r)
		}
	}
	if c.limit > 0 && len(todo) > c.limit {
		todo = todo[:c.limit]
	}

	if note != "" {
		fmt.Fprintln(stderr, note)
	}
	if len(done) > 0 {
		fmt.Fprintf(stderr, "Continuing: %d of %d rows already have an answer in %s.\n", len(done), len(usable), c.save)
	}
	interrupted := false
	firstFailure := ""
	if len(todo) > 0 {
		where := client.Host()
		if client.Local() {
			where += " (this computer)"
		} else if os.Getenv(keyVar) == "" {
			fmt.Fprintf(stderr, "Note: %s is not set, so no key is sent.\n", keyVar)
		}
		fmt.Fprintf(stderr, "Sending %d rows to %s, model %s, one request each. Answers are saved to %s as they arrive.\n", len(todo), where, c.model, c.save)
		var fatal error
		fatal, firstFailure = send(client, c, q, todo, w, stderr)
		switch {
		case errors.Is(fatal, errInterrupted):
			interrupted = true
		case fatal != nil:
			_ = w.Close()
			saved := "No row was answered."
			if set, err := data.ReadAnswers(c.save); err == nil && set.Answered() > 0 {
				saved = fmt.Sprintf("The %d answers that did arrive are in %s.", set.Answered(), c.save)
			}
			return 0, fail("%v\n%s Run the same command again once this is fixed.", fatal, saved)
		}
	}
	if err := w.Close(); err != nil {
		return 0, fail("%s could not be written: %v", c.save, err)
	}

	set, err := data.ReadAnswers(c.save)
	if err != nil {
		return 0, fail("%v", err)
	}
	if set.Answered() == 0 && !interrupted {
		why := "every request failed"
		if firstFailure != "" {
			why = firstFailure
		}
		return 0, fail("no row got an answer (%s), so there is nothing to report. Check the endpoint and the model name, then run the same command again", why)
	}
	a := check.Analyze(set, rows, opt)
	if a.Verdict == check.TooFew {
		// A look that could not have proven anything, whatever the answers,
		// uses up none of the allowance and is not counted.
	} else if err := data.RecordLook(c.save, set); err != nil {
		a.Notes = append(a.Notes, lookNotKept)
	}
	if c.jsonOut {
		if err := emit(stdout, a); err != nil {
			return 0, err
		}
	} else {
		check.WriteReport(stdout, a)
		skippedNote(stdout, rows)
	}
	if interrupted {
		return 0, fail("stopped before every row was asked. The report above is about the answers so far. Run the same command again to continue")
	}
	if a.NotAsked > 0 {
		// A --limit run: the result is real but about part of the file.
		return 1, nil
	}
	return exitFor(a), nil
}

// send asks about every row in todo. It returns a non-nil error only when
// the run could not go on: the provider refuses every request the same way,
// or the person stopped it.
func send(client *provider.Client, c *common, q data.Question, todo []data.Row, w *data.Writer, stderr io.Writer) (stopped error, firstFailure string) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var (
		mu                sync.Mutex
		answered, failed  int
		streak            = 0 // failures since the start with no success
		anySuccess        bool
		fatal             error
		firstFailureShown bool
		lastProgress      = time.Now()
		jobs              = make(chan data.Row)
		wg                sync.WaitGroup
		total             = len(todo)
	)
	stop := func(err error) {
		if fatal == nil {
			fatal = err
		}
		cancel()
	}
	for i := 0; i < c.parallel; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for row := range jobs {
				res, err := client.Ask(ctx, c.model, q, row)
				mu.Lock()
				if ctx.Err() != nil && err != nil {
					mu.Unlock()
					continue // stopped: this row was not answered and is not recorded
				}
				ans := data.Answer{ID: row.ID, Text: data.TextDigest(row), Label: row.Label}
				var pe *provider.Error
				switch {
				case err == nil:
					ans.Answer, ans.Score, ans.Kind, ans.Probs, ans.Model = res.Answer, res.Score, res.Kind, res.Probs, res.Model
					answered++
					anySuccess = true
				case errors.As(err, &pe):
					ans.Failed, ans.Status, ans.Code = true, pe.Status, pe.Code
					failed++
					if !anySuccess {
						streak++
					}
					if !firstFailureShown {
						firstFailureShown = true
						firstFailure = pe.Error()
						if !pe.Fatal {
							fmt.Fprintf(stderr, "  a row failed: %v\n", pe)
						}
					}
					switch {
					case pe.Fatal && pe.Status == 0:
						stop(fmt.Errorf("%s", pe.Detail))
					case pe.Fatal:
						stop(fmt.Errorf("the provider refused the request (%v). Every row would fail the same way, so the run stopped", pe))
					case !anySuccess && streak >= stopAfter:
						stop(fmt.Errorf("the first %d rows all failed (%v), so the run stopped", stopAfter, pe))
					}
				default:
					ans.Failed, ans.Code = true, "failed"
					failed++
				}
				// A refusal that stops the run is not a fact about the row.
				if !(pe != nil && pe.Fatal) {
					if werr := w.Append(ans); werr != nil {
						stop(fmt.Errorf("the answers file could not be written: %v", werr))
					}
				}
				if n := answered + failed; time.Since(lastProgress) > 2*time.Second || n == total {
					lastProgress = time.Now()
					fmt.Fprintf(stderr, "  %d of %d asked", n, total)
					if failed > 0 {
						fmt.Fprintf(stderr, " (%d failed)", failed)
					}
					fmt.Fprintln(stderr)
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, row := range todo {
		select {
		case <-ctx.Done():
			break feed
		case jobs <- row:
		}
	}
	close(jobs)
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if fatal != nil {
		return fatal, firstFailure
	}
	if ctx.Err() != nil {
		return errInterrupted, firstFailure
	}
	return nil, firstFailure
}
