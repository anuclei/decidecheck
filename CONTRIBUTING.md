# Contributing

## The most useful reports

This tool has been tested against a stand-in provider, not a real one. So the
most useful thing you can tell us is what happened when you ran it against a
real one:

- an answer the tool could not read, or read wrongly. Send the shape of the
  provider's reply with the content taken out: field names and types, not
  your rows;
- an error from a provider that the tool reported badly, or treated as final
  when trying again would have worked (or the reverse);
- a file of rows it could not read, or read wrongly. A few made-up lines that
  show the problem are enough;
- a sentence in a report that you misread, or that told you something the
  numbers under it do not support.

Do not paste API keys or real rows into an issue.

## Changes

```bash
go vet ./...
go test ./...
```

The tests take about a minute: several of them run the method thousands of
times on made-up data to check that it keeps its promise.

Three rules for changes to what a report says:

1. A new claim needs a test that would fail if the claim were false. For a
   claim of the form "wrong at most 1 time in 20", that is a simulation, in
   the style of `internal/stats/stats_test.go`.
2. A report never says more than the rows support. When in doubt it says
   `UNPROVEN`.
3. Nothing in a report may need a statistics course to act on. If a term
   needs explaining, use other words.

`internal/stats/testdata/reference.json` holds values computed with SciPy,
which the Go arithmetic is checked against. `scripts/reference.py` writes it
again (it needs Python with SciPy). The tool itself uses the Go standard
library only; please keep it that way.

A pack (`internal/packs`) needs a reader in `packs_test.go` that works out
each row's answer from its text, written separately from the code that makes
the rows. A pack whose labels nobody re-derived does not go in.
