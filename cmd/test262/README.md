# Test262 baseline

From the repository root:

```sh
mise run test262-sync    # download missing inputs and verify checksums
mise run test262         # run all selected files offline
mise run test262-report  # summarize .test262/report.json without rerunning
```

Only sync needs network access. The Go tool reads the archive in memory.
It keeps the inputs and report under the ignored `.test262/` directory.
The regular `mise run check` uses the 11 local samples and small harness
tests. It needs no downloads from Test262.

## Why two selections?

Both snapshots pin [Test262 250f204f](https://github.com/tc39/test262/tree/250f204f23a9249ff204be2baec29600faae7b75).
Psychoscript's README quotes the older split. Its later manifest includes
more buffer and typed array cases and three source harness files.

| Psychoscript manifest and skip list | Passing | Skipped | Total |
| --- | ---: | ---: | ---: |
| [bf492e12](https://github.com/anomalyco/psychoscript/tree/bf492e12017fb25621080676ddb8cd4fa60b7a9d/test/test262) | 19,802 | 2,667 | 22,469 |
| [3700e707](https://github.com/anomalyco/psychoscript/tree/3700e7070d82b3d4db6e609486fdd5f214ba9133/test/test262) | 20,711 | 3,103 | 23,814 |

"Passing" means selected and absent from that revision's `skipped.txt`.
These are reference labels, not a fresh run of Psychoscript. The Go runner
executes each unique path once, including every skipped file, and reports
its result under each applicable reference. The two totals overlap.

`sync.go` pins SHA-256 hashes for the archive, manifests, skip lists and
selected paths. The path hashes come from the upstream `script/sync-test262.ts`
selection with the full harness available: sort paths relative to `test/`
bytewise, one per line including a final LF. This checks the small YAML
reader and Go regex translations against the exact upstream file sets.

## Reading the results

`.test262/report.json` contains every path, group by Psychoscript commit,
async flag and expected negative where applicable, status and diagnostic.
The command exits successfully after a complete measurement even if cases
fail. Missing inputs or incomplete selections stop the run.

The adapter follows [run.ts](https://github.com/anomalyco/psychoscript/blob/3700e7070d82b3d4db6e609486fdd5f214ba9133/test/test262/run.ts).
It prepends strict mode and the requested source includes, runs each file in
a fresh VM and ends with `void 0`. Async tests drain 100 awaits and use the
first `$DONE` call. Assertions run in JavaScript so object identity, NaN and
signed zero stay inside the VM. Unlike the upstream host helpers, they
depend on Gongoscript's own built-ins and class semantics. The runner
registers no host capabilities.

Parse negatives require parser rejection. A generic compiler failure counts
as a failure even if execution never starts. As upstream, runtime negatives
accept any language error, including parser rejection, without verifying the
exception name. The report retains the observed error on those passes.
Resource limits and internal failures count as failures. Each VM gets five
seconds, 150 million instructions, 256 MiB cumulative allocation and 10,000
call frames. These scores cover the selected strict-mode subset only.
