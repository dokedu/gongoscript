# Commit messages

Use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/) for every commit, including squash merges.

Write the subject as `type(scope): description`. The scope is optional.
Use a lowercase type and a short imperative description without a trailing period.

- Use `feat` for new capabilities, `fix` for bug fixes, and `perf` for performance improvements.
- Use `docs`, `test`, `refactor`, `build`, `ci`, or `chore` for other changes.
- Mark breaking changes with `!` before the colon and explain the migration in a `BREAKING CHANGE:` footer.
- Keep each commit focused. Include tests with the behavior they cover.

Examples:

- `feat: add a resumable JavaScript interpreter in pure Go`
- `perf(vm): reuse uncaptured call scopes`
- `fix(snapshot): reject incompatible host bindings`
