# Contributing to dbtote

Thanks for helping out. This guide covers setting up, making a change and getting it merged.

## Setup

You need Go 1.26 or newer. Docker is only needed for the integration tests.

```bash
git clone https://github.com/nweber23/dbtote.git
cd dbtote
make build   # compiles ./bin/dbtote
make test    # unit tests with the race detector
```

Useful targets:

| Command | What it does |
| --- | --- |
| `make fmt` | gofmt and goimports |
| `make vet` | `go vet ./...` |
| `make lint` | golangci-lint (v2) |
| `make test-integration` | runs the tests tagged `integration` against real servers in Docker (testcontainers) |

An opt-in load test lives next to the MySQL integration tests; see the Development section of the README.

## Making a change

1. Open an issue first for anything larger than a small fix, so the approach can be agreed.
2. Branch from `main` and keep the change focused: one concern per pull request, and no unrelated clean-ups.
3. Add or update tests. Bug fixes should come with a test that fails without the fix.
4. Run `make fmt vet lint test` before pushing. New engine or storage code needs an integration test too.
5. Update the README when behaviour a user can see changes.

## Commits

Commits follow [Conventional Commits](https://www.conventionalcommits.org/): `feat:`, `fix:`, `docs:`, `test:`, `ci:` and so on, in the imperative mood. The release version is derived from them. Keep commits small and of similar size, and explain why in the body when the change is not trivial. Do not add `Co-Authored-By` trailers. Details are in [docs/COMMIT.md](docs/COMMIT.md).

## Pull requests

- CI must pass (lint, unit tests, integration tests).
- Describe what changed and how you checked it.
- Be ready for review comments; small follow-up commits are fine.

## Project layout

- `cmd/dbtote`: entry point.
- `internal/cli`: cobra commands.
- `internal/db/<engine>`: database drivers, registered through `driver.Register`.
- `internal/storage/<backend>`: storage backends, registered through `storage.Register`.
- `internal/backupjob`: the dump, compress, encrypt, store pipeline and the backup index.

## Security issues

Do not open a public issue for a vulnerability. Follow [SECURITY.md](SECURITY.md).
