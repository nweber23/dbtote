# Contributing to dbtote

Thanks for your interest in dbtote. Bug reports, documentation fixes, new engines and storage backends are all welcome. This guide gets you from clone to merged pull request.

- [Ways to contribute](#ways-to-contribute)
- [Development setup](#development-setup)
- [Project layout](#project-layout)
- [Making a change](#making-a-change)
- [Testing](#testing)
- [Commit messages](#commit-messages)
- [Pull requests](#pull-requests)
- [Adding an engine or storage backend](#adding-an-engine-or-storage-backend)
- [Releases](#releases)

By taking part you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.md).

## Ways to contribute

- **Report a bug or ask for a feature** with the [issue forms](https://github.com/nweber23/dbtote/issues/new/choose). Search existing issues first.
- **Improve the docs**: the README, the [wiki pages](docs/wiki) and the [design notes](docs/SPEC.md).
- **Fix a bug or build a feature.** Open an issue first for anything bigger than a small fix, so the approach is agreed before you spend time on it.
- **Report a vulnerability** privately. See [SECURITY.md](SECURITY.md); do not open a public issue.

## Development setup

You need Go 1.26 or newer, `make`, and [golangci-lint](https://golangci-lint.run/) v2. Docker is needed only for the integration tests.

```bash
git clone https://github.com/nweber23/dbtote.git
cd dbtote
make build   # writes bin/dbtote
make test    # unit tests with the race detector
```

| Command | What it does |
| --- | --- |
| `make build` | compile `./cmd/dbtote` into `bin/` |
| `make fmt` | gofmt and goimports |
| `make vet` | `go vet ./...` |
| `make lint` | golangci-lint |
| `make test` | unit tests (`-race -cover`) |
| `make test-integration` | tests tagged `integration`, against real servers in Docker |
| `make all` | fmt, vet, lint, test and build |

## Project layout

| Path | Contents |
| --- | --- |
| `cmd/dbtote` | entry point |
| `internal/cli` | cobra commands (`backup`, `restore`, `list`, `schedule`, `daemon`, ...) |
| `internal/config` | YAML config schema, loading and validation |
| `internal/db/<engine>` | database drivers: `mysql`, `postgres`, `sqlite`, `mongodb` |
| `internal/storage/<backend>` | storage backends: `local`, `s3`, `gcs`, `azure` |
| `internal/backupjob` | the dump, compress, encrypt, store pipeline and the backup index |
| `internal/scheduler` | crontab and systemd generation, the in-process daemon |
| `docs` | design notes, wiki sources and project rules |

## Making a change

1. Fork the repository and branch from `main`.
2. Keep the change focused: one concern per pull request, and no drive-by refactors.
3. Match the style of the code around you. Prefer the simplest solution that works.
4. Add or update tests, and the README when user-visible behaviour changes.
5. Run `make fmt vet lint test` before you push.

## Testing

- **Unit tests** must pass without Docker or network access.
- **Integration tests** (`//go:build integration`) start real servers with testcontainers. Run them with `make test-integration`. Any new engine, storage backend or restore behaviour needs one.
- **Bug fixes** should include a test that fails without the fix.
- **Load test:** an opt-in test dumps and restores a large MySQL table; see the Development section of the README.

## Commit messages

Commits follow [Conventional Commits](https://www.conventionalcommits.org/) in the imperative mood, for example `fix: close the reader before deleting the file`. Types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`, `style`. The next version number is derived from them (`fix` is a patch, `feat` a minor, a `!` or `BREAKING CHANGE:` footer a major).

Keep commits small and of similar size, and explain *why* in the body when the change is not trivial. Do not add `Co-Authored-By` trailers. More in [docs/COMMIT.md](docs/COMMIT.md).

## Pull requests

- Fill in the pull request template: what changed, why, and how you tested it.
- CI must be green: lint, unit tests and integration tests.
- Reviews are about the change, not the person. Push follow-up commits rather than force-pushing while a review is in progress.
- Pull requests are squash-merged, so the title must be a valid Conventional Commit.

## Adding an engine or storage backend

**Engine.** Implement `driver.Connector`, `driver.Backuper` and `driver.Restorer` in `internal/db/<engine>` and register it from `init()` with `driver.Register`. Report honestly what it supports (`SupportsIncremental`, `SupportsSelective`). Import the package in `cmd/dbtote/main.go`, add integration tests, and extend the tables in the README.

**Storage backend.** Implement the `storage.Backend` interface in `internal/storage/<backend>`, register it with `storage.Register`, and map its config keys in `config.StorageSpec`. Test it against an emulator in an integration test.

## Releases

Maintainers cut releases by pushing an annotated `vX.Y.Z` tag. The release workflow re-runs CI, then goreleaser builds the binaries, signs the checksums with cosign and publishes the Docker image.
