# Gongoscript vs. Psychoscript

Run from the repository root:

```sh
./bench/run.sh --go-only
./bench/run.sh
```

The first command needs only Go and standard Unix tools. The full comparison
also needs Git, Bun 1.4+, Node 24+, Rust 1.99.1 with Cargo, and network access.
If you installed Rust with rustup, put `$HOME/.cargo/bin` on `PATH`.
To reproduce the initial run, use Go 1.27.5, Bun 1.4.5 and Node 26.15.0.

The script fetches [Psychoscript at 3700e707](https://github.com/anomalyco/psychoscript/tree/3700e7070d82b3d4db6e609486fdd5f214ba9133),
the same revision as the conformance fixtures. It uses the upstream lockfiles,
bundles the TypeScript implementation once for both Bun and Node, and builds
the Rust example with `cargo build --release`. The checkout, installed packages
and binaries live in a temporary directory that the script removes on exit.
Toolchains can reuse their normal download caches.

## Reading the table

Each cell shows **median microseconds per execution**. Lower is faster.
The runners take turns. Each creates one runtime and calls its public execute
API with source text on every iteration. Timing includes source processing,
execution and result checks. It excludes builds, process startup, file reads
and warmup. A wrong result stops the run.

[Jobs](jobs.tsv) lists the workload, executions per batch and expected number.
Each runner warms up for `max(3, floor(batch size / 3))` executions per job,
then times five batches and reports the median of their per-execution averages.

| Workload | Script |
| --- | --- |
| `small` | Map and sum four squares using identical source each time |
| `fresh` | Same calculation with a unique comment per call to avoid exact-source cache hits |
| `objects` | Push 2,000 objects into an array and return its length |
| `numeric-loop` | Update a modular sum 300,000 times |
| `closure-recursion` | Compute Fibonacci(22) with a recursive arrow function |

Gongoscript uses its default runtime with two limits raised for the numeric
loop: 150 million instructions and a cumulative 2 GiB allocation budget per
execution. Both Psychoscript implementations use their default settings.
