# Overnight state

Updated by the overnight worker after every task. Do not ask the owner.

- [x] T1 P0 — `verify --expect-fingerprint` / `--expect-public-key` + tests + docs (9bdc6da)
- [x] T2 P0 — stale-signature dashboard hint with the exact re-sign command (c368025)
- [x] T3 P1 — CI quality gate: macOS race-test job added and green (6f0d768)
- [x] T4 P1 — 2026-12-06 market/positioning doc + README comparison rows (e8f074a)
- [x] T5 P0 — release 0.2.18: tag `v0.2.18` (commit b989954), 7-asset GitHub Release, npm latest 0.2.18 ×2, MCP registry 0.2.18 active, local binary 0.2.18 (checksum-matched)

## Follow-ups (not blocking release)

- [x] P1: per-operator approval signatures (`--operator-key` / `MAGPIE_COUNCIL_OPERATOR_KEY`; `verify` summarizes)
- P1: `council_verify` MCP tool or a `signature_status` health check in CI
- P2: GitHub Action PR comment / Magpie marketplace listing
- P2: URL source fetching for evidence (security-sensitive; do not rush)
- P3: GitHub Actions pins still target Node 20 (runner deprecation annotation on
  `checkout@v4` / `setup-go@v5` / `setup-node@v4`); bump action majors when time permits.

## Post-night batch (2026-12-06 afternoon)

- Per-operator approval signatures: each ClaimApproval can carry an Ed25519
  signature bound to the claim content hash (judge claim + evidence, not operator
  fields), so later notes/decisions stay valid while content edits fail.
- `verify` reports approval-signature coverage and exits non-zero on any invalid
  approval; `--json` returns `session_signature` + `approvals`.
- Dashboard shows an approval pill (`✓ 1/1 已签`), per-entry signed/unsigned marks,
  and detail API returns `approval_status`.
- ADR + transcript list each approval with signed/unsigned status.

## Post-night batch 2 (2026-12-06 13:10)

- [x] `magpie-council audit` — CI gate for signature/pin, approval signatures, per-claim
  evidence, sign-off, rubric completeness; `--json` + exit code.
- [x] `council_audit` MCP tool — same policy, structured `ok` + human-readable Markdown.

## Post-night batch 3 (2026-12-06 13:20)

- [x] `verify` / `audit` `--session-file` — run on an exported session.json without
  the local data directory (CI/artifact mode).
- [x] Reusable `.github/workflows/council-audit.yml` + `docs/ci/README.md` — artifact
  download, audit gate, PR comment, non-zero exit.

## Post-night batch 4 (2026-12-06 13:35)

- [x] Operator key pins (`audit --expect-operator alice=SHA256:...`) and minimum
  distinct signers (`--require-distinct-operators N`); surfaced in MCP `operator_pins`
  / `require_distinct_operators` and the reusable CI workflow.
- [x] Audit report exposes distinct/pinned operator counts and `operator_key_mismatch`
  / `operator_unpinned` findings.

## Release 0.2.19 (2026-12-06 13:25)

- Shipped `v0.2.19` with the audit gate, `council_audit`, per-operator approval
  signatures, operator pins/quorum, `--session-file`, and the reusable CI workflow.
  GitHub Release 7 assets; npm both packages latest; MCP registry active; local
  binary 0.2.19 checksum-verified.

## Post-release (0.2.20-dev)

- [x] Dashboard audit panel + API.
- [x] Offline-verifiable receipt bundle (`bundle` / `bundle verify`) with hash
  manifest, signature/pin checks, zip-slip guard, and tests.

## Post-release (0.2.20-dev) — URL evidence

- [x] Opt-in, bounded URL fetching with SSRF guards, per-session cache, audit/bundle
  integration, MCP flags, and dashboard chips.

## Release 0.2.20 (2026-12-06 16:50)

- Shipped `v0.2.20`: archive health overlay, batch-audit baselines, opt-in URL
  evidence checks with SSRF guards, sealed receipt bundles, archive-audit and
  release-verify CI workflows.
- Two release blockers found by a read-only audit were fixed before tagging:
  URL quotes vouching for each other, and `--fail-on-new` swallowing every other
  gate (plus signature pins being ignored in batch mode).
- Release verify now actually runs (workflow_run + dispatch); dispatched run green.

## Status notes

- 2026-12-06 00:40 — worker loop initialized. Latest release: 0.2.17. Main: 0.2.18-dev.
- Tests at start: 104 passed (10 packages), race + vet clean.
- 2026-12-06 00:47 — T1 done in 9bdc6da. `verify` now requires an out-of-band pin
  when `--expect-fingerprint`/`--expect-public-key` is given; ADR prints the pinned
  command. 108 tests pass, race + vet clean. Next: T2.
- 2026-12-06 00:51 — T2 done in c368025. The dashboard keeps the invalid badge and
  adds a localized inline `magpie-council sign <session_id>` hint (with a copy button
  and the `--key`/`--data-dir` caveat) only when `present && !valid`. Verified in
  headless Chrome on a real stale signature (zh + en), no console errors; a valid
  signature shows no hint. 110 tests pass, race + vet clean. Next: T3.
- 2026-12-06 00:57 — T3 done in 6f0d768. New `macos` CI job (macos-latest,
  `timeout-minutes: 15`) runs `go vet ./...` + `go test -race -count=1 ./...`.
  Local equivalent (this macOS arm64 machine) 110 tests pass, race + vet clean;
  the real GitHub Actions run for 6f0d768 is green (`macOS (race tests)` 1m46s,
  `verify` green). Chose macOS over govulncheck/staticcheck: no new toolchain,
  no pre-existing backlog risk, and it covers a platform we ship to. Next: T4.
- 2026-12-06 01:02 — T4 done in e8f074a. Added `docs/research/2026-12-06-market.md`
  (GitHub metadata re-verified via `gh api`, both READMEs of the two focus competitors
  read, X scan + reply draft marked owner-approval-only). README EN/ZH each gained an
  "Other open-source councils" table with `hex/claude-council` and `the-ai-counsel`,
  plus the distribution fact: no hosted mode. 110 tests pass, race + vet clean.
  Next: T5 release 0.2.18.
- X/HN were not posted; X draft was closed without publishing.

ALL_DONE
