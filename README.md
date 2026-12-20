# Stoga-bot

Chat bot for Stoganet users. Users ask in plain language; the bot uses the Claude API with tool use to act on Stoganet services on their behalf.

Licensed under [Apache-2.0](./LICENSE).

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

| Variable | Meaning |
| --- | --- |
| `MATRIX_HOMESERVER_URL` | Homeserver the bot logs in to, such as `https://matrix.example.org` |
| `MATRIX_USER_ID` | The bot's Matrix user ID |
| `MATRIX_PASSWORD` | The bot's password |
| `MATRIX_ADMIN_USER_ID` | The one user who can invite the bot into rooms, on the same server as the bot |
| `MATRIX_PICKLE_KEY` | Secret that encrypts the bot's keys in its database |
| `MATRIX_RECOVERY_PASSPHRASE` | Secret that unlocks the bot's cross-signing keys stored on the homeserver |
| `ANTHROPIC_API_KEY` | Claude API key the bot answers with |
| `GITHUB_APP_ID` | Optional. ID of the GitHub App the bot reads code and opens pull requests as |
| `GITHUB_APP_PRIVATE_KEY` | Optional. That App's private key, PEM; newlines may be written as `\n` |
| `GITHUB_OWNER` | Optional. GitHub organization whose public repositories the bot may read, such as `stoganet` |
| `GITHUB_TRUSTED_BOTS` | Optional. Comma-separated logins of other bots whose pull requests and reviews the bot may read, such as `coderabbitai[bot]` |
| `GITHUB_READ_ROOMS` | Optional. Comma-separated room IDs where the bot may read code and pull requests |
| `GITHUB_WRITE_ROOMS` | Optional. Comma-separated room IDs where the bot may also open and update pull requests; each must also be in `GITHUB_READ_ROOMS` |
| `LOGS_URL` | Optional. VictoriaLogs URL the bot searches logs at, such as `https://logs.example.org`, usually vmauth in front of it |
| `LOGS_USER` | Optional. Login for `LOGS_URL`; give it access to `/select/` only |
| `LOGS_PASSWORD` | Optional. That login's password |
| `LOGS_ROOMS` | Optional. Comma-separated room IDs where the bot may search the logs |
| `DATA_DIR` | Directory for the bot's database, `/data` by default |

`GITHUB_APP_ID`, `GITHUB_APP_PRIVATE_KEY` and `GITHUB_OWNER` are set together or all left out. Without them, the bot runs without its code tools.

`LOGS_URL`, `LOGS_USER` and `LOGS_PASSWORD` are set together or all left out. Logs can hold user names, IP addresses and what people watched, so list only the rooms of the people who run the servers in `LOGS_ROOMS`. Removing a room from `LOGS_ROOMS` stops new searches; log lines already in its threads stay in the bot's history, so start new threads there. In a room that is in both `LOGS_ROOMS` and `GITHUB_WRITE_ROOMS`, the bot can copy log lines into a public pull request, so give a room both only when that is acceptable. The password is sent with every request: use `https`, or `http` only over an encrypted network such as WireGuard. The search tool expects the fields `host`, `service` (container), `unit` (systemd unit) and `level`.

The bot joins only rooms the admin invites it to and answers everyone in them. Only the admin should be able to invite people into those rooms, so set the room's invite permission to admins. A room in none of the `GITHUB_*_ROOMS` and `LOGS_ROOMS` lists gets chat only.

Install the GitHub App on `GITHUB_OWNER` with read and write access to Contents and Pull requests, read access to Metadata and Checks, and no access to Actions or Workflows. The bot writes only to new branches named `stoga-bot/...`; protect the default branch so changes reach it only through a reviewed pull request.
