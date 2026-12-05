# Overnight state

Updated by the overnight worker after every task. Do not ask the owner.

- [x] T1 P0 — `verify --expect-fingerprint` / `--expect-public-key` + tests + docs (9bdc6da)
- [x] T2 P0 — stale-signature dashboard hint with the exact re-sign command (c368025)
- [ ] T3 P1 — CI quality gate (one reliable new job; no guaranteed-red job)
- [ ] T4 P1 — 2026-12-06 market/positioning doc + README table accuracy
- [ ] T5 P0 — release 0.2.18 (only after T1–T4 + full gate)

## Follow-ups (not blocking release)

- P1: per-operator signatures / authenticated approval identity
- P1: `council_verify` MCP tool or a `signature_status` health check in CI
- P2: GitHub Action PR comment / Magpie marketplace listing
- P2: URL source fetching for evidence (security-sensitive; do not rush)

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
- X/HN were not posted; X draft was closed without publishing.
