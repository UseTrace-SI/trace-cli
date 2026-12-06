# Remote jobs (`trace cloud-run`)

**Status: Experimental.** `trace cloud-run` submits explicitly selected files
and one command to a remote job executor. Running a job on that executor has
not been verified end to end, so treat the command as not yet usable for real
work. The local checks described here, including `--dry-run`, work today
without credentials or network access.

The CLI's help text and one error message still call the executor an "isolated
NUC job". That is an older internal name for the same remote executor.

## What a job needs

Running a job requires all of the following:

1. a personal connection to the hosted dashboard (see [sync](sync.md));
2. a separate, expiring execution grant for this device, approved in the
   dashboard. History sync alone does not grant execution;
3. an executor that accepts the job.

Without the grant the command fails with
`execution permission denied; approve this device for isolated NUC jobs in the dashboard`.

## Preview a submission

```sh
trace cloud-run --project PROJECT_ID --include example.js --dry-run -- node example.js
```

`--dry-run` lists the selected paths and byte counts without submitting data,
reading credentials or using the network. `PROJECT_ID` is the dashboard
project ID, a UUID.

## Commands

| Command | Purpose |
| --- | --- |
| `trace cloud-run --project PROJECT_ID --include FILE -- COMMAND [ARGS...]` | Submit a job. `--include` is repeatable; nothing is uploaded implicitly |
| `trace cloud-run status JOB_ID` | Show a job's state |
| `trace cloud-run cancel JOB_ID` | Cancel a job |
| `trace cloud-run list --project PROJECT_ID` | List the project's jobs |
| `trace cloud-run forget JOB_ID` | Delete the hosted job inputs and results and revoke an active lease. Download needed results first |

`--timeout SECONDS` sets the job's time budget (1 to 600, default 120). If a
submission fails, retry it with the reported `--request-id UUID` and identical
inputs to avoid a duplicate job.

## Limits and safety checks

- Uploads are explicit and bounded: at most 128 files, 128 KiB per file and
  512 KiB in total. Paths must be repository-relative regular files.
- Secret paths, paths excluded by `.traceignore`, Git-ignored files and
  symlinks are rejected.
- The command takes at most 32 arguments. Arguments that look like
  credentials are refused.
- Results do not automatically change local files.
