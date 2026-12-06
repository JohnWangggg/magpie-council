# CI audit gate

`magpie-council audit` can gate a verdict from a **session.json** artifact, without
the local data directory. Use it when a decision needs to pass review before a
merge or release.

## Local

```bash
magpie-council audit --session-file ./session.json \
  --require-signature --require-sign-off --require-evidence \
  --expect-fingerprint SHA256:...
```

Exit code is non-zero when the gate fails; `--json` returns the same report for
machines.

## Policy file

Repeating the same `--require-*` flags in every job is easy to get wrong, and a
typo silently weakens the gate. Put the policy in the repository instead:

```bash
magpie-council audit --all --policy .magpie-policy.json --write-policy effective.json
```

- `--policy` reads a JSON file (see `audit-policy.example.json`). **Unknown fields
  are rejected**, so a misspelled key fails loudly instead of being ignored.
- An explicit flag always overrides the file (e.g. `--require-signature=false`).
- `--write-policy` records the gates this run actually applied; attach it to the
  CI run so a reviewer can see what was enforced, not just what is in the repo.
- Malformed fingerprints and out-of-range values are rejected at load time, before
  any session is audited.

## Explaining a failure

```bash
magpie-council audit <session_id> --explain
```

Each distinct error code gets one line naming the command or edit that clears it.
The batch form prints one remedy per code across the whole scan, not one per
session.

## Whole-archive gate

```bash
magpie-council audit --all --require-signature --require-evidence --require-sign-off
```

This scans every stored session and fails if any of them fails the policy. Use
`--limit N` to bound the scan to the newest N sessions.

## GitHub Actions

Copy `.github/workflows/council-audit.yml` into a workflow that already uploads
the session as an artifact:

```yaml
jobs:
  produce:
    # ... run the council, write session.json ...
    steps:
      - uses: actions/upload-artifact@v4
        with:
          name: council-session
          path: path/to/session.json

  audit:
    needs: produce
    uses: JohnWangggg/magpie-council/.github/workflows/council-audit.yml@main
    with:
      session-artifact: council-session
      expect-fingerprint: SHA256:...
    permissions:
      contents: read
      pull-requests: write
```

The reusable workflow builds the CLI from the called ref, downloads the artifact,
runs the gate, posts the Markdown report to the PR (when `comment` is true), and
fails the job when the audit fails.

## What it checks

- session signature valid (and matches the optional pin)
- every approval signature valid (and optionally every approval signed)
- each operator's signing key matches the pinned fingerprint (when pinned)
- the number of distinct signed approvers meets the quorum (optional)
- every claim has a verified quote from the transcript
- a cited `file:line` source resolves to one context file
- a cited URL contains the quote (only with `--check-urls`; otherwise a warning,
  and an error with `--require-url-sources`)
- every claim has an operator decision (optional)
- every declared rubric criterion has a score
- verified-evidence ratio meets the threshold (optional)

`--strict` also treats warnings as failures; unsigned sessions are warnings by
default, errors when `--require-signature` is set.

## Archive audit

`.github/workflows/council-archive-audit.yml` gates a whole session archive
instead of one session. It runs every Monday at 01:00 UTC and can also be
dispatched by hand.

It builds the CLI from the checked-out ref, downloads an artifact holding a
`.tar.gz` of the session data directory, unpacks it, runs
`audit --all --json`, and writes a Markdown summary to the job summary:

- session / passed / failed / error / warning counts
- a table of the failing sessions with their error issue codes

The job fails when any session fails the policy, so a scheduled run that goes
red means the archive needs attention.

Inputs on `workflow_dispatch`:

| Input | Default | Meaning |
| --- | --- | --- |
| `data-dir-artifact` | (empty) | Artifact name holding a `.tar.gz` of the sessions. Empty audits the runner's own data directory. |
| `artifact-run-id` | (empty) | Run id that owns the artifact; empty means the current run. |
| `require-signature` | `true` | Pass `--require-signature`. |
| `require-sign-off` | `true` | Pass `--require-sign-off`. |
| `require-evidence` | `true` | Pass `--require-evidence`. |
| `limit` | `0` | Audit only the newest N sessions; `0` audits all. |

The archive may be rooted at `sessions/` or hold the session directories
directly; the workflow picks whichever level contains them. To produce one:

```bash
tar -czf sessions.tar.gz -C ~/.local/share/magpie-council sessions
gh workflow run council-archive-audit.yml -f data-dir-artifact=sessions-archive
```

The scheduled run has no artifact input, so it audits the runner's own data
directory — on a hosted runner that is empty, and the summary says so rather
than reporting a pass. Attach a real archive through a self-hosted runner or a
manual dispatch to get a meaningful weekly result.

The workflow only uses `ubuntu-latest` and references no secrets.

## Release verification

`.github/workflows/release-verify.yml` runs when a release is published and
checks the artifacts that were actually attached to it:

1. download `magpie-council_darwin_arm64.tar.gz` and `checksums.txt` with
   `gh release download`
2. verify the archive with `shasum -a 256 -c`
3. unpack it and run `./magpie-council version`, requiring the printed version
   to equal the tag with its leading `v` removed
4. run `./magpie-council --help` and require `audit` and `bundle` to be listed

Any mismatch fails the job, so a release that ships a corrupted archive, a stale
version stamp, or a binary missing those subcommands is caught instead of
reaching users.

The job runs on `macos-15`, an arm64 image, because the verified artifact *is*
the darwin/arm64 build — that is the only way to execute it for real. (Do not
swap it for a `-intel` or `-large` label; those are x64 and cannot run the
binary.) It uses the workflow's own token and no secrets.

## Manifest check

`ci.yml` also has a small `manifest` job that runs
`node scripts/sync-root-manifest.mjs --check` on Node 20, failing when the
repository-root `package.json` has drifted from `magpie-plugin/package.json`.
