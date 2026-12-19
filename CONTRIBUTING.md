# Contributing

Use the [development setup](README.md#development) and create a branch for your change.
Keep each pull request focused. Include a summary, the checks you ran and a regression
test for a bug fix. For interface changes, check narrow and wide screens and update
the locale strings. Use a disposable database and synthetic test data.

Run the [local checks](README.md#testing) before submitting. Review the staged diff
for credentials, hostnames and generated files. Never include a real database, log
or report. See [SECURITY.md](SECURITY.md) for private disclosures.
