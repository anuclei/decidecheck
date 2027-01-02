<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/decidecheck-on-dark.png">
    <img src="assets/decidecheck.png" alt="decidecheck" width="420">
  </picture>
</p>

# decidecheck

Tells you how far you can trust a decision model on your own cases, before
you let it decide anything without a person looking.

A decision model answers a question about a case ("is this invoice paid on
time?", "which team should get this ticket?") and gives a probability with its
answer. The plan is usually: accept the answer when the model is sure enough,
send the rest to a person. Two things decide whether that plan is safe, and
neither is in the model's reply:

- **Is the probability honest?** A model that says 0.95 and is right 80% of
  the time will pass a lot of wrong answers through.
- **Where is "sure enough"?** A cut-off picked by looking at a few dozen cases
  is a guess. Too low and errors go through. Too high and a person does the
  work anyway.

`decidecheck` answers both from rows you have already judged yourself. It asks
the model the same question about each row, compares its answers with yours,
and reports:

1. how often the model was right, and whether its probabilities are honest;
2. the cut-off above which its answers can be accepted while keeping errors
   under a ceiling you set, or that your rows are too few to tell;
3. which of your own labels to check again, because they contradict each
   other or the model disagrees with them while being very sure;
4. which of two models did better on your rows, or that the rows cannot tell
   them apart.

It runs on your computer, has no account and collects nothing. It speaks the
System One request format (`POST /v1/systemone`), which several hosted
providers and local runners accept.

## Quick start

```bash
git clone https://github.com/anuclei/decidecheck
cd decidecheck
go build -o decidecheck .

# 1. See a full report. Made-up rows and made-up models; nothing is sent.
./decidecheck demo

# 2. See how many rows you would need to label for a result.
./decidecheck plan

# 3. Check a file of your own rows before any model sees it.
./decidecheck labels my-rows.csv
```

The top of the report `demo` prints:

```text
RESULT: MEETS your 5% error ceiling at cut-off 0.95

  What to do     Accept the model's answer when the probability it gives that
                 answer is 0.95 or higher. Send every other case to a person.
  What you get   64.6% of cases decided without a person (647 of 1,001). Of
                 those, 13 were wrong (2%).
  How sure       If the cases to come are like these rows, the share of
                 accepted answers that are wrong stays at or under 5%. The
                 method behind that statement is wrong at most 1 time in 20.
                 These rows rule out an error rate above 4.0%.
```

## Requirements

- Go 1.26 or later to build it. Nothing else: it uses the Go standard library
  only.
- Rows you have judged yourself. See the next section for how many.
- To ask a model: an endpoint that accepts `POST /v1/systemone`, and its API
  key if it needs one. A model running on your own computer needs no key.
- To read a result you already have (`scan`, `compare`): nothing.

## The rows you bring

A CSV file with a header row, or a file with one JSON object per line. Each
row needs the text to judge and the answer you say is correct:

```csv
id,text,label
T-1041,"I was charged twice for my order",billing
T-1042,"The app closes when I open settings",technical
```

The text column may also be called `state`, `input` or `message`; the label
column `expected` or `truth`. Name any other column with `--text-col`,
`--label-col` and `--id-col`. Files saved by a spreadsheet as "CSV UTF-8"
work, including ones that use semicolons.

Give each row an id if you can. It is how a row keeps its answer when you
edit the file later. Without an id column, rows are known by their position,
and inserting or sorting rows means the model is asked about them again.

**The rows must be a fair sample of the cases the model will really get.**
Every statement in a report starts from that. Rows picked because they were
easy, or interesting, or old, tell you about easy, interesting or old cases.

### How many rows

More than most people expect. `decidecheck plan` prints the table for your
ceiling; for the default 5% it is:

```text
  if the model is really wrong     accepted rows needed    accepted rows needed for
  on this share of them            to find a cut-off       a cut-off you already use
  never                            108                     63
  0.5%                             108                     63
  1%                               151                     63
  2%                               285                     160
  3%                               722                     320
  4%                               3,162                   1,411
```

"Accepted rows" are the rows at or above the cut-off, not all your rows. If
the model is sure enough on 7 cases in 10, label about one and a half times
the number shown. For a 2% ceiling the first row of the table is 274 and 160;
for 1% it is 550 and 321.

Fifty rows cannot prove a 5% ceiling whatever the model does. With fifty rows
you still get the accuracy with its range, the honesty check and the label
checks, and the report says `TOO FEW ROWS` for the rest.

## Use

### 1. Check your labels

```bash
./decidecheck labels my-rows.csv
```

No model is involved and nothing is sent. It reports rows with the same text
and different labels, exact copies, rows with no text or no label, ids used
twice, and how the labels divide. Fix what it finds first: a model cannot be
measured against labels that contradict each other.

### 2. Ask a model

```bash
# Not needed for a model on this computer. This asks for the key without
# showing it and without leaving it in your shell history: paste it, press
# Enter.
read -rs DECIDECHECK_API_KEY && export DECIDECHECK_API_KEY

./decidecheck run my-rows.csv \
  --endpoint https://api.your-provider.com \
  --model MODEL \
  --question "The customer is asking for a refund." --yes-no \
  --limit 20
```

Put your provider's own address and model name in place of
`https://api.your-provider.com` and `MODEL`. The provider's documentation
gives both; the address is the part before `/v1/systemone`. The tool refuses
to run with the stand-ins left in.

The provider has to accept the System One format. A key for a provider that
only speaks another format (a chat API, or OpenAI's `/v1/decisions`) will not
work here; record that model's answers yourself and use `scan`, below.

`--limit 20` tries twenty rows first. Take it off and run the same command
again to do the rest: rows that already have an answer are not sent twice.

For a yes/no question, write a statement that is true or false. For a
question with several answers, leave `--yes-no` out and the answers are read
from your labels, or list them:

```bash
  --question "Which team should handle this ticket?" \
  --option "billing=charges, refunds, invoices" \
  --option "technical=the product does not work" \
  --option "other=anything else"
```

One request is sent per row. What a request costs is between you and the
provider. For a model on your own computer the endpoint is its local address,
for example `--endpoint http://localhost:11434`.

Answers are saved as they arrive, in a file named after your rows and the
model (`my-rows-MODEL.answers.jsonl`). If the run is interrupted, or the
provider fails part of the way, run the same command again.

### 3. Read a result again, or a record you kept

```bash
./decidecheck scan my-rows-MODEL.answers.jsonl --rows my-rows.csv
./decidecheck scan my-rows-MODEL.answers.jsonl --max-error 2%
```

Nothing is sent. `scan` also reads a CSV you kept yourself of what a model
answered, with the columns `label`, `answer` and, if you have it,
`probability`. That is the way in if your model does not speak this format:
any system whose answers you can write down next to the right ones can be
checked.

### 4. Compare two models

```bash
./decidecheck compare a.answers.jsonl b.answers.jsonl --rows my-rows.csv
```

Run the same rows and the same question through each model first. The report
says which was right more often **on these rows**, and whether the gap is
larger than chance produces between two equally good models. When it is not,
it says "no detectable difference" and does not name a winner.

### 5. Try a model on rows that cannot be mislabelled

```bash
./decidecheck pack list
./decidecheck pack run paid-on-time --endpoint https://api.your-provider.com --model MODEL
./decidecheck pack rows approval-tier --count 600 > tiers.csv
```

A pack makes rows whose correct answer is a matter of arithmetic or of
comparing two dates, so the labels cannot be wrong. Four are built in:
finding an email address, checking that an invoice adds up, comparing a
payment date with a due date, and applying an approval policy stated in the
text. Each includes the awkward cases: a total off by one cent, a payment on
the due date itself, an amount exactly on a limit.

Packs are how two people can compare models without sharing data: the same
pack, seed and count give the same rows on every computer. They show whether a model
reads facts from a text and applies a stated rule. They say nothing about
questions of judgement; for those you need your own rows.

The four packs, as `pack rows` makes them with no `--seed` or `--count`, are
also on Hugging Face:
[anuclei/decision-packs](https://huggingface.co/datasets/anuclei/decision-packs).
Use them to try a model that does not speak this format: ask it about each row
in your own way, keep what it answered, and read that with `scan`. Those rows
are public, so a model may have seen them. For rows no model has seen, make
your own with a `--seed` you have not shared.

A small model fine-tuned on three of the packs is there too, as a known
quantity to compare another model against and a worked example of reading a
model's answers with `scan`:
[anuclei/decision-packs-baseline](https://huggingface.co/anuclei/decision-packs-baseline).
It gets every published row of two of the packs right and does no better than
chance on the third, and its card shows where it fails outside the packs'
wording.

## Reading the report

| Result | Meaning |
| --- | --- |
| `MEETS` | Your rows prove a cut-off that keeps the share of wrong accepted answers at or under your ceiling. The report names the cut-off and how many cases it decides without a person. |
| `UNPROVEN` | At some cut-off the model was under your ceiling on these rows, but the rows are too few to rule out that it is really above it. The report estimates how many rows would settle it. |
| `EXCEEDS` | Even the answers the model was most sure of were wrong too often. More rows will not change that. |
| `TOO FEW ROWS` | No result is possible from this few rows, even if every answer is right. |

Below the result:

- **All answers**: how often the model was right, with the range the rows
  leave open, and what always giving the most common answer would score.
- **Is its probability honest?**: the probability it gave, on average,
  against how often it was right, overall and in bands. A band is marked only
  when the rows cannot be squared with the probabilities the model gave.
- **Cut-offs examined**: all ten, with the highest error rate the rows do not
  rule out at each.
- **Your labels**: what `labels` reports.
- **Worth a second look**: rows where the model disagreed with your label
  while giving its own answer a probability of 0.90 or more.

`--max-error 2%` sets the ceiling (default 5%). `--sure 99%` sets how sure the
result must be (default 95%). `--json` prints everything, including the full
lists the text cuts short.

If you already use a cut-off, `--cut-off 0.9` tests that one alone. It needs
fewer rows, and it is sound only if you chose it before looking at these rows.

### Exit status

| Status | Meaning |
| --- | --- |
| 0 | The result is `MEETS`. For `labels`: nothing found. For `compare`: it ran. |
| 1 | Any other result; `labels` found something; only part of the file was asked. |
| 2 | It could not run: a file could not be read, the provider refused, no row got an answer. |

A run in which no row was answered exits 2. Checking nothing is not the same
as finding nothing.

## Fixing labels, and looking again

Two things people naturally do next would quietly spoil a result. The tool
handles both, and says so in the report.

**Fixing labels the model disagreed with.** If you correct labels by going
through "Worth a second look" and then score again, the model has marked its
own exam: it will look better whether or not it is. You should still fix
labels that are wrong. When you do, run again with the same rows file. No
request is sent for a row whose text has not changed. The report then says
how many labels changed, how many of those moved to the model's own answer,
and what the score was before the changes, so both numbers are in front of
you.

**Labelling more rows after `UNPROVEN`.** Looking again after adding rows is
a second chance to get `MEETS` by luck. Held to the same bar each time, four
looks at a model that sits exactly on a 5% ceiling certify it in about 10% of
runs, not 5%. So the answers file counts how many times a result was shown as
the answers grew, and each later look is held to a stricter bar. The statement
"wrong at most 1 time in 20" then covers all your looks together. The price
is rows: a second look needs about a third to a half more accepted rows than
a first look would have. It pays to label enough the first time, and `plan`
tells you how many that is.

A look that could not have proven anything (too few rows) is not counted.
Printing a result again for the same answers is not a new look.

## Where your data goes

- `run` and `pack run` send each row's text, your question and its possible
  answers to the endpoint you name, and nowhere else. Your labels are never
  sent. The address must be `https` unless it is this computer. A redirect to
  another address is refused, not followed.
- The key is read from the environment variable `DECIDECHECK_API_KEY` and
  sent only as the `Authorization` header of those requests. There is no flag
  for it. Set it with the `read -rs` line shown under "Ask a model": typing
  `export DECIDECHECK_API_KEY=sk-...` would leave the key in your shell
  history. The tool never prints it or writes it to a file.
- The answers file holds your question, the provider's host name and the
  model's name, and per row: its id, your label, the model's answer and
  probabilities, and a short digest of the text. It does not hold the text,
  the key or the full address. It is created readable by your user only
  (on Windows it gets the permissions of its folder). It does reveal your
  labels, so treat it like the rows file.
- `demo`, `plan`, `labels`, `scan`, `compare`, `pack list` and `pack rows`
  open no network connection.
- What the provider does with the rows it receives is in its terms, not here.

## What it does not do

- It does not say which model is best in general. `compare` is about your
  rows and your question. A pack result is about that pack.
- It does not decide whether your labels are right. It finds labels that
  contradict each other and labels a model confidently disagrees with. A
  person has to look at them.
- It does not make a model better, tune a prompt, or pick a provider for you.
- It does not watch a model over time. A result is about the rows you gave
  it, on the day you ran it. Providers change models.
- It does not check "score" questions (a rating on a scale) or images. It
  handles yes/no questions and questions with a fixed list of answers, about
  text or a JSON object.
- It does not tell you what error ceiling is acceptable. That depends on what
  a wrong answer costs you.

## Limits

- **Fair sample.** Everything rests on your rows being like the cases to
  come. If next month's cases differ from the rows, the result does not cover
  them. Nothing in the arithmetic can detect this.
- **The right answer is your label.** Where a label is wrong, a correct model
  answer counts as an error and the reverse. Wrong labels usually make a good
  model look worse at high confidence. They cannot be told from model errors
  without a person.
- **Copies.** The arithmetic treats each row as a separate case. Many copies
  or near-copies make a result look surer than it is. Exact copies are
  reported; near-copies are not detected.
- **It is cautious.** In simulation the method certifies a cut-off it should
  not in at most 1.1% of runs for a promised 5%. The cost of that caution is
  that it sometimes says `UNPROVEN` where a model does meet the ceiling.
- **Ten fixed cut-offs.** "Accept everything", and nine from 0.50 to 0.99.
  The best cut-off for your case may lie between two of them.
- **A named cut-off must be named first.** `--cut-off` trusts that you did
  not pick the value after looking at these rows. Trying several values and
  keeping the one that passes breaks the result, and the tool cannot see you
  doing it.
- **Looks are counted in the answers file.** Delete it and ask again, and the
  count starts over. A record you kept yourself has no count: adding rows to
  it and scanning again is not covered.
- **The honesty check and the comparison are single statements.** Each is
  wrong at most 1 time in 20 by itself. Repeating them as rows are added is
  not adjusted for; only the result line is.
- **"Confidence" is not probability.** Some providers return a `confidence`
  figure. When probabilities are present the tool uses the probability of the
  answer and ignores that figure. When only the figure is present, a cut-off
  can still be found, because it ranks answers, but its honesty cannot be
  checked.
- **Failed rows.** A row the provider did not answer counts as sent to a
  person. If the provider fails more on some kinds of cases, the answered
  rows are no longer a fair sample.
- **Publishing numbers.** Some providers' terms restrict publishing results
  about their service. Read yours before you post a pack result.

## What has and has not been checked

Checked, by tests in this repository:

- The arithmetic matches reference values computed with SciPy.
- The promise holds in simulation: across four kinds of made-up model and
  three sizes, a cut-off was wrongly certified in 0% to 1.1% of 3,000 runs
  each, for a promised 5%. Choosing the best-looking cut-off without the
  adjustment used here does so in 18% of runs.
- Looking again four times at the full bar wrongly certifies in 9.8% of runs;
  with the adjustment used here, 2.7%.
- A model whose probabilities are honest is called dishonest in 3.6% of runs
  (promised: at most 5%). Two equally good models are called different in
  4.1%.
- Every label of every pack, re-derived from the row's text by separately
  written code: 96,000 rows, no disagreement.
- The whole path against a stand-in provider over real HTTP: asking,
  interrupting and continuing, adding rows, changing a label, rewriting a
  row, a refused key, a provider that is down, a redirect.

**Not checked: no real provider has been called by this tool.** The request
and the reading of the reply follow the published descriptions of the format
and one recorded reply. A real provider may differ in ways those do not show.
Use `--limit 20` on your first run and read the report before spending more.
If the tool misreads a reply, please open an issue: see
[CONTRIBUTING.md](CONTRIBUTING.md).

This is independent work. It is not affiliated with or endorsed by any
provider.

## Keep a history

This tool answers the question once. Models and cases change, so the honest
version of the question is "is it still true?". If you would use a version
that reruns your rows on a schedule, keeps the history and tells you when a
cut-off stops holding, open an issue and say what you would need from it.
That is how we will decide whether to build it.

## Security

See [SECURITY.md](SECURITY.md).

## License

MIT. See [LICENSE](LICENSE).
