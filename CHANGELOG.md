# Changelog

All notable changes to Magpie Council are recorded here. Versions follow SemVer.

## [0.2.20-dev] — unreleased

### Added

- **Offline-verifiable receipt bundle** — `magpie-council bundle <id>` packages
  `session.json`, `adr.md`, `transcript.md`, `audit.md` (and optional
  `report.html`) with a SHA-256 manifest; `bundle verify <zip>` re-checks every
  hash and the Ed25519 signature without the original data directory, including
  fingerprint pins.
- **Sealed manifests** — `bundle --sign-key` signs the manifest itself, so derived
  files cannot be rewritten with matching hashes; verify with
  `--require-manifest-signature` and `--expect-manifest-fingerprint`.
- **Batch audit** — `audit --all [--limit N]` runs the audit policy over every stored
  session, prints a pass/fail table with per-session failures, and supports `--json`
  plus gate semantics for CI.
- **Audit baselines** — `audit --all --write-baseline audit-baseline.json` snapshots
  the archive's current findings, and `audit --all --baseline audit-baseline.json
  --fail-on-new` exits non-zero only for issues the baseline did not already
  contain. Squads can adopt a backlog of legacy defects without disabling the gate,
  and the report separates new failures, fixed sessions, still-failing sessions, and
  sessions added since the snapshot. With `--json` the output carries both `report`
  and `delta`; without `--fail-on-new` the existing gate semantics are unchanged.
- **Opt-in URL evidence checks** — `audit --check-urls` / MCP `check_urls` fetch each
  cited URL once (2 MiB cap, 10 s timeout, 3 redirects, 20 URLs), strip markup, and
  record whether the quote appears. Private/loopback/link-local addresses are
  refused after DNS resolution; a host allow list is supported. Results are cached
  in `source-check.json`; `--require-url-sources` gates on a miss.
- **Changed** — `audit --all --json` now emits `{"report": ..., "delta": ...}`
  instead of a bare batch report, so a baseline run and a plain run share one
  shape. Consumers reading the old top-level fields must read `report`.
- **Archive health overlay** — one rail entry audits the newest N completed
  sessions (`GET /api/audit/archive`), skips running ones, shows pass/fail and
  per-session counts, and jumps into a session's audit panel on click. It builds
  its policy per session so it always agrees with that panel.
- Dashboard **Audit** panel on completed sessions: claims/sign-off, verified
  evidence, session signature, approval coverage, and every audit issue.
- `GET /api/sessions/{id}/audit` returns the same auditable report as the CLI/MCP
  tools.

## [0.2.19] — 2026-12-06

### Added

- **`magpie-council audit`** — a CI-ready gate for session signature + pin,
  approval-signature coverage, per-claim verbatim evidence, `file:line` sources,
  operator sign-off, rubric completeness, and minimum approvers.
- **`council_audit` MCP tool** — the same policy as a structured agent tool.
- **Per-operator approval signatures** — `--operator-key` /
  `MAGPIE_COUNCIL_OPERATOR_KEY`; each approval binds the claim content hash,
  action, note, operator, source, and time.
- **Operator key pins and quorum** — `--expect-operator alice=SHA256:...` and
  `--require-distinct-operators N`; mismatches fail, unpinned operators warn.
- **Portable artifact audit** — `verify` / `audit --session-file ./session.json`
  without the local data directory.
- **Reusable GitHub Actions workflow** — downloads a verdict artifact, runs the
  gate, comments the Markdown report on the PR, and fails on a bad audit.
- URL evidence is kept as a citation and never fetched implicitly; unresolved
  `file:line` sources fail the audit.

### Fixed

- Dashboard signature-invalid hint now includes the exact
  `magpie-council sign <session_id>` command.
- `verify` reports approval-signature coverage and fails on tampered approvals.

## [0.2.18] — 2026-12-06

### Added

- Ed25519 signed verdicts with canonical JSON payloads.
- Out-of-band signer pinning via `--expect-fingerprint` / `--expect-public-key`.
- Append-only claim approval history with operator, timestamp, source, and note.
- Re-sign hint on the dashboard when a signed verdict changes.
- macOS CI job (`go vet` + `go test -race`).

## [0.2.17] and earlier

See the GitHub releases: <https://github.com/JohnWangggg/magpie-council/releases>.
