# Drawbit backend

- Add unit tests for new business rules and regressions. Cover access decisions, migrations, and persistence with PostgreSQL integration tests.
- Before pushing, run `gofmt`, `go vet ./...`, `go build ./...`, and both coverage commands in the README. Apply migrations to a disposable PostgreSQL database for integration tests. Keep the coverage floors at or above their current values.
- Push verified commits to the active feature branch. Use pull requests to merge into the default branch.
- Keep credentials, local environment files, and generated reports out of commits.
