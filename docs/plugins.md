# Plugins

Trace can be extended with other programs in two ways:

- [Signed plugin bundles](#signed-plugin-bundles), managed with
  `trace plugin` and verified before every run;
- [programs on `PATH`](#programs-on-path) named `trace-<name>`, which the CLI
  offers as `trace <name>` without verification. The Brain and Graph
  [companions](companions.md) work this way.

## Signed plugin bundles

`trace plugin` manages signed local bundles with separately pinned Ed25519
public keys, immutable versions, revocation, bounded retention and
verification before each explicit run. Installation stays offline.

Managed bundles contain `manifest.json`, `manifest.sig` and one executable named
`plugin`. Obtain the publisher's Ed25519 **public** key through a trusted channel,
then explicitly pin its PEM `PUBLIC KEY` file:

```sh
trace plugin trust --publisher example-publisher --key publisher.pem
trace plugin install /absolute/path/to/bundle
trace plugin list --json
trace plugin run example -- --option literal-value
```

The trust command reports the SHA-256 fingerprint of the raw public key. Private
key PEM files are rejected. Publisher names are local aliases for pinned keys.
Signature verification proves the pinned publisher and exact bytes; a plugin runs
as a trusted host executable with your environment and permissions. Managed
bundles are explicitly run through `plugin run`; PATH-discovered commands use the
existing separate discovery mechanism.

Example signed manifest:

```json
{
  "format": 1,
  "name": "example",
  "publisher": "example-publisher",
  "version": "1.2.3",
  "os": "linux",
  "arch": "amd64",
  "sha256": "EXACT_LOWERCASE_SHA256_OF_EXECUTABLE",
  "bytes": 12345
}
```

`manifest.sig` contains the base64-encoded Ed25519 signature over the exact raw
`manifest.json` bytes, including whitespace. Supported versions are three numeric
components without leading zeros. Platform values must match the running CLI:
`linux`/`darwin` and `amd64`/`arm64`. Unknown or duplicate manifest fields,
symlinked input files, platform mismatches and executables larger than 32 MiB are
rejected. Installation verifies before activating and never executes the bundle.

Install a newer signed bundle to update. The publisher cannot change during an
update, and a version cannot be republished with different signed manifest or
executable bytes while any release of that version is retained, including after
removal; pruned releases are no longer compared. An explicit `--allow-downgrade`
permits an older signed bundle.
`plugin trust --replace` explicitly revokes a different previous publisher key;
installed plugins then require reinstallation under the new key. Identical
version/manifest/binary bytes can be re-signed under that newly pinned key.

Before each run, Trace rechecks the publisher key, signature, manifest, executable
hash, ownership and permissions. Private state lives in `~/.trace/plugins` (or
`$TRACE_HOME/plugins`), with immutable version directories and atomic activation
receipts. Management writes use a nonblocking lock. Keep enough free disk space
for staging; installation retains at most ten releases per plugin.

```sh
trace plugin untrust example-publisher
trace plugin remove example
trace plugin prune example
```

Revocation prevents future verified runs. Removal deactivates a plugin while
retaining releases. Pruning keeps the active and previous releases; after removal
it removes complete marked releases. Unexpected content is preserved and reported.
Managed state is bounded to 50 active plugins, 64 publisher keys and 100 retained
plugin names. An online catalog, network downloader and automatic update service
are outside this offline implementation.

## Programs on `PATH`

Any executable named `trace-<name>` on `PATH` is registered as the command
`trace <name>` and listed in `trace --help` as `plugin: <name>`. Arguments are
passed through unchanged. `trace brain` and `trace graph` are the companions
`trace-brain` and `trace-graph` found this way, and the CLI runs them in the
repository selected by `--repo`.

This discovery is by name only: nothing is verified, and the program runs with
your environment and permissions. Unrelated programs that share the prefix
also appear in the help output; for example, the Linux tracing tool
`trace-cmd` is listed as `plugin: cmd`. They are not part of Trace. A built-in
command always takes precedence over a discovered program of the same name.

Programs named `trace-agent-<name>` are additionally offered as
`trace agent <name>`, and `trace agent external list` lists them.
