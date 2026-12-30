# Security

## What counts

decidecheck sends rows you chose to a model you named, with your API key. Its
promises are below. A way to break any of them is a security problem:

- the key reaching anything but the `Authorization` header of a request to the
  endpoint you named: a report, an error message, the answers file, `--json`
  output, another host;
- a request being sent anywhere but the endpoint you named, including by
  following a redirect;
- a request leaving this computer over plain `http`;
- `demo`, `plan`, `labels`, `scan`, `compare`, `pack list` or `pack rows`
  opening a network connection at all;
- the text of a row being written to the answers file, or the answers file
  being readable by other users of the computer;
- the tool changing or overwriting a file it did not write;
- input that makes the tool report `MEETS` for answers it did not judge.

A result that is wrong because the arithmetic is wrong is not a security
problem, though it matters as much. Open an ordinary issue for it; see
[CONTRIBUTING.md](CONTRIBUTING.md).

## Reporting

Report it privately: on this repository's **Security** tab, choose **Report a
vulnerability**. Please do not open a public issue for it.

Do not attach real rows or an API key. A made-up input that shows the problem
is enough, and the tests in this repository show how to build one.

This is maintained by one person. Expect an acknowledgement within a week.

## Supported versions

Fixes go into the latest release only.
