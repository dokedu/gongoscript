# Test data

## Psychoscript

The 447 unmodified `.js` / `.json` pairs under `psychoscript/cases` come from
[anomalyco/psychoscript at 3700e707](https://github.com/anomalyco/psychoscript/tree/3700e7070d82b3d4db6e609486fdd5f214ba9133/rust/conformance/cases).
The upstream MIT license is in `psychoscript/LICENSE`. Psychoscript's
[`generate.ts`](https://github.com/anomalyco/psychoscript/blob/3700e7070d82b3d4db6e609486fdd5f214ba9133/rust/conformance/generate.ts)
records the TypeScript reference results. Gongoscript never generates the oracle.

`TestPsychoscript` verifies the corpus size and digest, then runs each program
in a fresh VM. It compares JSON values structurally, including array order,
and checks log lines in order. All recorded metadata is null. Expected parse
errors require parser rejection. A generic runtime error cannot verify a
specific error kind, so those cases are reported as `unverified-error`.
Resource limits, unsupported options, compilation failures and unexpected
successes have separate statuses. Only `@platform` exclusions leave the
denominator.

The adapter supplies JSON bindings as `const` declarations and registers
`tools.echo`, `tools.fail`, `tools.git.status` and `tools.upload`. The upload
handler sums the bytes of a typed view or the float32 representation of a
numeric array. The runtime uses `WithStandardGlobals` and applies the host
translation settings recorded in each fixture.

The corpus includes long-running benchmarks and checks the exact recursion
limit. Each case gets 150 million instructions, a cumulative 2 GiB allocation
budget, 10,000 call frames and a 30-second timeout. The embedding API uses
smaller defaults. A match describes the observed output for that program.

`psychoscript/passing.txt` is a sorted list of case names protected by the
default tests. Review each `new match` before adding it. Don't remove a case
to turn a failed regression green. For an upstream update, replace the paired
files and license together, update the revision and counts, and review the
diff against the prior report. Recompute the digest from the cases directory:

```sh
export LC_ALL=C
cat *.js *.json | shasum -a 256
```

## Test262

The 11 files under `test262` are unmodified examples from
[tc39/test262 at 37ebebb1](https://github.com/tc39/test262/tree/37ebebb1dc65040f1bdb3279c698bd6ed06bf5d1/test/language/expressions).
See `test262/LICENSE`. They cover template literals, unary plus and minus,
and signed zero in multiplication. `TestTest262Expressions` supplies a small
`assert.sameValue` harness and checks that every assertion ran. This sample
is separate from the Psychoscript score and is not a full Test262 run.
