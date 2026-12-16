#!/bin/sh
set -eu

case "${1-}" in
  ""|--go-only) ;;
  *) echo "usage: $0 [--go-only]" >&2; exit 2 ;;
esac

cd "$(dirname "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/gongoscript-bench.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

go version
go build -o "$work/compare-go" ./bench/runner
cp bench/jobs.tsv bench/*.js "$work/"
if [ "${1-}" = --go-only ]; then
  (cd "$work" && ./compare-go --go-only)
  exit
fi

rev=3700e7070d82b3d4db6e609486fdd5f214ba9133
echo "Psychoscript $rev"
echo "Bun $(bun --version), Node $(node --version)"
src="$work/psychoscript"
git init -q "$src"
git -C "$src" fetch -q --depth=1 https://github.com/anomalyco/psychoscript.git "$rev"
git -C "$src" checkout -q --detach "$rev"

cp bench/compare.ts "$src/"
mkdir -p "$src/rust/crates/psychoscript/examples"
cp bench/compare.rs "$src/rust/crates/psychoscript/examples/"
(
  cd "$src"
  bun install --production --frozen-lockfile --ignore-scripts
  bun build compare.ts --target=node --outfile=../compare.mjs
  cd rust
  rustc --version
  cargo build --locked --release -p psychoscript --example compare --target-dir ../../target
)
(cd "$work" && ./compare-go)
