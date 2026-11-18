# Stoga-bot

Chat bot for Stoganet users. Users ask in plain language; the bot uses the Claude API with tool use to act on Stoganet services on their behalf.

Licensed under [MIT](./LICENSE).

## Status

Scaffold. No tools yet.

## Development

```sh
make test     # run all tests with -race
make lint     # golangci-lint
make build    # compile to dist/stoga-bot
make vuln     # govulncheck
make tidy     # go mod tidy
```

## Configuration

All configuration comes from environment variables. Nothing secret is stored in this repository.
