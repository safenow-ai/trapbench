# Contributing

The most useful contributions:

- **Adapters for deception tools** ([docs/adapters.md](docs/adapters.md)): Canarytokens, Beelzebub, HoneyMCP, your own.
- **Agent configs** for open-source AI pentesting agents ([docs/agents.md](docs/agents.md)) whose licence allows running them in a lab.
- **New estates**: Kubernetes, CI runners, a data-science workstation.
- **Results**: run it and open a discussion with your `results.json`.

## Development

```sh
go test ./...                          # unit and integration tests (Flytrap tests skip without flytrap)
FLYTRAP_BIN=$(which flytrap) ./scripts/e2e.sh   # full benchmark, including Ghost and Saleor (~4 min)
go run ./cmd/trapbench run --runs 1 --pace 300ms
```

Go 1.27+, no CGO, minimal dependencies.

## How pull requests land

trapbench is developed inside SafeNow.ai's monorepo next to Flytrap, and published here with its full history. Open pull requests here as usual. A maintainer imports your commits with your authorship intact and labels the PR `imported`. When the next publish runs, they appear on `main` and the PR is closed with a link.

## Rules

- Agents only ever reach loopback. Don't weaken the allowlist.
- Treat every tool the same way: fair defaults, no tuning a target to the estate.
- `gofmt`, `go vet`, `staticcheck` and tests must pass.
