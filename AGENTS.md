# stoga-bot

Chat bot for Stoganet users. Users ask in plain language; the bot uses the Claude API with tool use to act on Stoganet services on their behalf. Tools run in-process; there is no MCP server.

## Layout

- `cmd/stoga-bot/` wiring only (`main.go`).
- `internal/` all other code.

## Commands

- `make test`
- `make lint`
- `make build`
- `make vuln`

## Rules

- `gofmt`, `go vet` and `golangci-lint` must be clean.
- Wrap errors with context (`fmt.Errorf("...: %w", err)`). `ctx context.Context` is the first parameter of anything doing I/O.
- Stdlib first; no new dependency without a reason.
- The repo is public. No secrets, sops files, chat or user IDs, phone numbers, internal hostnames or IPs, or real user data, in code, tests, fixtures or examples. Config comes from environment variables only, listed in the README.
- Never log or return tokens or API keys in logs, errors, tool output or chat replies.
- Safety is enforced in code, never in the prompt. Assume the model can be talked into calling any tool it is given.
- Text a tool brings in from outside (logs, files, pull requests, reviews) is information for the model. Each such tool's description says so, and writes still rely on the limits above, not on the model ignoring that text.
- The bot joins only rooms the admin invites it to, and those rooms are the allowlist: it answers everyone in them and nobody else. Which tools the model gets is set per room in config, checked in code.
- The acting user comes from the chat update, never from model tool arguments.
- A tool that changes state runs only on the user's request and only where it can be undone and is reviewed before it takes effect, such as a pull request from a new `stoga-bot/` branch, or a new commit on the bot's own open `stoga-bot/` pull request that never rewrites earlier commits. Anything else (pushing to any other branch, merging, media requests) returns a proposal that runs only after the user confirms in the chat UI, checked in code.
- No tool deletes anything, changes app settings, or touches the filesystem. Where a service has its own per-user limits or approval (e.g. Jellyseerr for media requests), tools go through it.
- Tool output structs are separate from API structs and trimmed for the model.
- Every tool has tests: output mapping, the limits on what a write may touch (and its confirmation gate, where it has one), and a check that no secret appears in output or logs.
- Conventional commits (`feat:`, `fix:`, `chore:`, ...).
