# Contributing to Gongoscript

For a bug report, include a small script, the expected and actual results,
and the output of `go version`. If the problem involves a host function,
include its registration. Report [security issues](SECURITY.md) privately.

## Local checks

Run these commands from the repository root with [mise](https://mise.jdx.dev/):

```sh
mise install
mise run check
mise run strict
```

The project pins Go 1.27.5. The interpreter and its tests use the standard
library only. The regression suite runs offline with CGO disabled.

## Pull requests

- Keep the change focused. Format Go files with `gofmt` and use
  [Conventional Commits](AGENTS.md).
- Include a regression test for behavior changes. For workflow changes,
  check that a fresh runtime can resume the saved state.
- Keep upstream fixtures and expected results intact. See the
  [fixture guide](testdata/README.md) for how to update a pinned revision.
- For performance changes, include before and after measurements using
  the same workload and machine. See the [benchmark guide](bench/README.md).
