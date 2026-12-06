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
