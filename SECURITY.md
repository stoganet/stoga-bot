# Security Policy

## Reporting a vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Use GitHub's [Private Vulnerability Reporting](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/report-privately) instead:

1. Go to the [Security tab](../../security) of this repository.
2. Click **"Report a vulnerability"**.
3. Fill in the form — include reproduction steps and any proposed fix.

You will be notified through GitHub when the report is acknowledged. Expect a first response within **7 days**.

## Supported versions

Only `main` is supported. There are no released versions yet.

## Scope

In scope:
- Prompt injection or chat input that makes the bot act beyond its tools, act as another user, or skip a confirmation.
- Senders outside the allowlist getting any reply or model call.
- Token or API key leakage in logs, errors, tool output or chat replies.
- Injection into upstream API paths or queries through tool arguments.

Out of scope:
- Findings that require pre-existing access to the host running the bot or to its environment variables.
- Vulnerabilities in the upstream services the bot calls or in the chat platform (report those upstream).
- Misconfigurations in deployments that are not this repository's defaults.
