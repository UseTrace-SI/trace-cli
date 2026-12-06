# Security policy

## Supported versions

| Version | Supported |
| --- | --- |
| 0.0.x | Yes |
| Older tags (for example `v1.0.0`, a standalone build that predates the 0.0.x line) | No |

Security fixes are made on `main` and shipped in the next 0.0.x release.

## Reporting a vulnerability

Please do **not** describe a security vulnerability in a public GitHub issue.

Report privately through GitHub Security Advisories on this repository:
<https://github.com/UseTrace-SI/trace-cli/security/advisories/new> (the
"Report a vulnerability" button on the repository's Security tab). For a
problem in another Trace component, use the advisories of the affected
repository under [`UseTrace-SI`](https://github.com/UseTrace-SI).

If that form or button is not available to you, open a
[public issue](https://github.com/UseTrace-SI/trace-cli/issues/new) that says
only that you have a security report and asks for a private contact channel.
Put no description of the problem, no reproduction steps and no affected code
in that issue.

Include:

- the affected version (`trace version`) and operating system;
- reproduction steps or a proof of concept;
- the impact you expect.

Do not include real credentials, private source code or unredacted
`.trace/` data in a report.

## Scope

Reports about the following are especially useful:

- a secret that reaches `.trace/`, an export, a handoff or an upload without
  being redacted or excluded;
- a way for a repository's content to make Trace read or write outside that
  repository's `.trace/` directory, or to run a program the user did not ask
  for;
- access to the local daemon socket, the local dashboard or the MCP server by
  another user or origin;
- a flaw in release verification (checksums, signatures, the installer);
- an escape from the sandboxing applied to `trace review` reviewers.

## Local-first and privacy guarantees

- Trace redacts recognized secrets and `<private>...</private>` blocks using a
  per-install HMAC key (`~/.trace/redaction.key`) before writing to the spool,
  SQLite or cloud sync.
- Built-in secret-path exclusions (`.env*`, `.aws/`, `.ssh/`, keys, kubeconfig
  and others) and `.traceignore` apply across the CLI, Brain and Graph.

Redaction is pattern-based and best effort; it is not a guarantee that stored
text contains no secrets. [Privacy](docs/privacy.md) describes exactly what is
masked, what is never read and what leaves the machine.

## Verifying releases

Release checksums are signed with keyless cosign by this repository's release
workflow. See [verify a download](docs/install.md#verify-a-download).
