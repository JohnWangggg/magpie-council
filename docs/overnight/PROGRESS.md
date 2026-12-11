# Overnight progress — 2026-12-06

Owner asleep. Worker loop runs until `STATE.md` says `ALL_DONE` or the time window ends.
Read this file top-to-bottom in the morning; the newest entries are at the bottom.

## 00:40 — Starting audit

Repo: `/Users/johnwang/研究/magpie-council`
Branch: `main`
Latest release: `0.2.17`
Main is `0.2.18-dev` (unreleased).

Recent commits:

- `94d3bb5` feat: Ed25519 signed verdicts
- `617d762` feat: append-only claim approval history with operator identity
- `adc8891` docs: mark landing page as 0.2.18-dev until the signature release
- `8f3e239` release: v0.2.17

Quality at start:

- `go test ./...` — 104 passed in 10 packages
- `go test -race ./...` — 104 passed
- `go vet ./...` — clean
- `git status --short` — clean

## Market scan (2026-12-06, one round)

### Direct / adjacent council products

| Product | Signal | Gap vs Magpie Council |
| --- | --- | --- |
| `karpathy/llm-council` | ~27,293★, explicitly unmaintained | no evidence ledger, no human sign-off, no budget |
| `aiwithremy/claude-skills-llm-council` | ~3,471★ | skill wrapper, no audit artifacts |
| `tenfoldmarc/llm-council-skill` | ~1,117★ | skill wrapper |
| `hex/claude-council` | ~975★, active Nov 2026 | parallel Claude agents + synthesis; no per-claim evidence, no sign-off, no signed decision record |
| `jacob-bd/the-ai-counsel` | ~167★ | council + persona advisors, web UI; API keys, no audit ledger |
| `spranab/brainstorm-mcp` | ~74★ | hosted zero-key mode, 3-bullet synthesis; no evidence/sign-off |
| `autopus-ai/autopus-adk` | ~109★ | verification harness, not a council; adjacent trust play |

### Audit-adjacent products

- Tzun — “receipt for every AI decision”; records recommendation, human decision,
  signer, and a seal. Strong validation of the category; not a multi-model council.
- CertifiedData Decision Ledger — signed, hash-chained AI decision records for
  compliance (EU AI Act framing).
- Auditant — AI agent audit trail / governance platform.
- Brain0 — passive decision graph for AI-written code.

Implication: “auditable AI decision” is a real category, but most players are either
a council **without** a ledger, or a ledger **without** a council. Magpie Council's
wedge is the combined artifact: multi-model debate → evidence ledger → human sign-off
→ signed ADR. Keep the message narrow: **council + receipts**, not “another council”.

### X scan (live search, 2026-12-06)

- `@UnusExUno` (15h): “Need to build a LLM council asap for my work.” — direct demand.
- `@Agent_Jace` (Dec 4): Hermes MCP build includes llm-council + verify-results +
  dev-pair with a non-family model; verification is top of mind.
- `@f0rgent` (22h): article on Karpathy's llm-council; 2.5k views on the thread.
- `@swapnil_1_618` repo drop: no direct council product, but agent infra noise.
- Our own Dec 3 post: 20 likes, “给 Magpie 写了个多模型议会插件”.
- “auditable AI” search is mostly enterprise governance, not dev tools.

Opportunity: reply/engage with `@UnusExUno` only after owner approval. Do not post
overnight. Draft the reply in `docs/research/2026-12-06-market.md`.

## Bugs / risks found in this audit

1. **P0 security: verify trusts the embedded key.** A JSON rewrite can be re-signed
   with a different key and still verify. Need `--expect-fingerprint` /
   `--expect-public-key` pinning. This is T1.
2. **P0 UX: stale signature is too quiet.** After a claim change, the dashboard only
   shows a badge; the operator needs the exact `magpie-council sign <id>` hint. T2.
3. **P1 release flake:** `git push` hit `HTTP2 framing layer` once tonight. Any release
   loop must retry network steps with backoff and never discard a commit. T5 runbook.
4. **P1 operator identity is self-asserted.** `--operator` / dashboard prompt records a
   name, but there is no per-operator key. Acceptable for v0.2.18; follow-up.
5. **P1 URL evidence is never “verified”.** Only `file:line` is checked. Do not claim
   otherwise in docs; URL fetching is a follow-up (security-sensitive).
6. **P2 dashboard has no re-sign button.** Browser should not hold the private key;
   show the command instead. T2.
7. **P2 Windows is not in CI.** Go builds are cross-platform, but tests only run on
   Ubuntu. T3 may add a macOS job first; Windows is a follow-up.
8. **P2 npm propagation delay** (~3 min) can make the post-publish `npx` check fail
   transiently. Retry, do not republish.
9. **P2 MCP registry JWT expires ~1h.** Use `mcp-publisher login github -token
   "$(gh auth token)"` immediately before publish; never print the token.
10. **P3 X/Draft.js under lock screen** only syncs part of the editor state; do not
    automate posting while locked. Not a code bug, but a launch risk.

## Optimizations / requirements

- **O1 (T1):** fingerprint pinning in `verify`, ADR, README, and MCP docs.
- **O2 (T2):** stale-signature inline hint + copyable re-sign command.
- **O3 (T3):** CI gate with one reliable job; don't add a red matrix.
- **O4 (T4):** update comparison table with `hex/claude-council` and AI Counsel;
  keep the “council + receipts” wedge.
- **O5 (follow-up):** per-operator signing keys or an approval chain with
  authenticated identities.
- **O6 (follow-up):** GitHub Action that posts the ADR/ledger to a PR; needs a
  reachable Magpie gateway design before implementation.
- **O7 (follow-up):** `council_verify` MCP tool / CI health check for signatures.

## Worker protocol

Each cycle:

1. Read `GOAL.md`, `STATE.md`, and the tail of this file.
2. Pick the first unchecked task (T1 → T5). Do one task only.
3. Implement minimal change; run the full gate.
4. Commit, push with 5 retries/backoff.
5. Update `STATE.md` and append a `PROGRESS.md` entry (time, commit, tests, next).
6. Stop. The outer loop dispatches the next cycle.

If blocked: write `BLOCKED: <reason>` next to the task and move to the next one.
Do not ask the owner. Do not post publicly.

## Log

<!-- Worker appends below. Keep entries short and factual. -->

## 2026-12-06 00:47 — T1 fingerprint pinning (P0)

- Commit: `9bdc6da` feat: pin verify to an expected signing key fingerprint
- Change: `magpie-council verify <id> --expect-fingerprint SHA256:...` and
  `--expect-public-key <base64|hex>` add an out-of-band trust anchor. Correct pin
  exits 0; wrong pin prints `fingerprint mismatch` / `public key mismatch`; malformed
  or blank pins print `invalid --expect-*`; all failures exit 1. Pins are rejected if
  the session is unsigned or its key is unreadable. The ADR signature block now
  prints the pinned verify command for valid signatures.
- Files: `internal/signing/signing.go` (+`ParseFingerprint`), `internal/signing/signing_test.go`,
  `cmd/magpie-council/sign.go`, `cmd/magpie-council/sign_test.go` (new),
  `cmd/magpie-council/export_test.go`, `cmd/magpie-council/main.go` (`--help`),
  `internal/report/adr.go`, `README.md`, `README.zh-CN.md`.
- Gate: `go test ./...` 108 passed / 10 packages; `go test -race ./...` 108 passed;
  `go vet ./...` clean; `gofmt -l .` empty.
- Binary check: correct fingerprint pin exit 0; wrong pin exit 1
  (`fingerprint mismatch`); malformed pin exit 1 (`invalid --expect-fingerprint`);
  correct public key pin exit 0; wrong public key exit 1 (`public key mismatch`).
- Next: T2 — stale-signature dashboard hint with the exact re-sign command.

## 2026-12-06 00:51 — T2 stale-signature dashboard hint (P0)

- Commit: `c368025` feat: show the re-sign command when a dashboard signature is stale
- Change: when `signature_status.present && !valid`, the session header keeps the
  `⚠ 签名无效` badge and adds a warn-toned inline block with the exact command
  `magpie-council sign <session_id>`, a copy button, and a muted caveat
  (`--key` / `MAGPIE_COUNCIL_SIGN_KEY`, plus `--data-dir` when sessions live
  elsewhere). Localized zh + en. The block never renders for a valid signature.
- Files: `internal/webui/dashboard.html` (CSS + i18n + render + copy handler),
  `internal/webui/session_api_test.go` (`TestSessionDetailSignatureInvalidAfterClaimChange`),
  `internal/webui/server_test.go` (`TestDashboardHasStaleSignatureResignHint`).
- Gate: `go test ./...` 110 passed / 10 packages; `go test -race ./...` 110 passed;
  `go vet ./...` clean; `gofmt -l .` empty; `node --check` on the extracted
  dashboard script clean.
- Browser check: built a temp binary, signed a fixture session, flipped C1
  approve→hold. `verify` exited 1 (`payload hash mismatch`). The UI API returned
  `present:true, valid:false`. Headless Chrome rendered the badge plus
  `<code>magpie-council sign stale-session-1</code>` in both zh and en, with no
  `ERROR:CONSOLE`/uncaught errors. A second valid-signed fixture rendered no hint.
- Next: T3 — one reliable CI quality-gate job.

## 2026-12-06 00:57 — T3 macOS CI job (P1)

- Commit: `6f0d768` ci: run vet and race tests on macOS
- Change: added a second CI job `macos` (`macos-latest`, `timeout-minutes: 15`)
  running `go vet ./...` and `go test -race -count=1 ./...`. The existing `verify`
  job is unchanged. Chose macOS over govulncheck/staticcheck: no new toolchain or
  vulnerability-DB dependency, no risk of a pre-existing red backlog, and it covers
  a platform we ship (darwin/arm64).
- Files: `.github/workflows/ci.yml` (+18 lines).
- Gate: `go test ./...` 110 passed / 10 packages; `go test -race ./...` 110 passed;
  `go vet ./...` clean; `gofmt -l .` empty. (Dashboard JS untouched.)
- CI: workflow YAML parsed locally with two jobs (`verify`, `macos`); the real
  GitHub Actions run for `6f0d768` (run `47544753945`) is green — `macOS (race
  tests)` 1m46s, `verify` green, total run well under the ~10 min budget. Only
  annotations are the pre-existing Node 20 action deprecation notices (recorded as
  a P3 follow-up).
- Next: T4 — `docs/research/2026-12-06-market.md` + README comparison accuracy.

## 2026-12-06 01:02 — T4 market scan + README comparison rows (P1)

- Commit: `e8f074a` docs: add 2026-12-06 market scan and competitor comparison rows
- Change: new `docs/research/2026-12-06-market.md` with the full scan: GitHub
  metadata re-verified via `gh api` (karpathy/llm-council 27,295★ / last push
  2025-11-22; aiwithremy 3,471★; tenfoldmarc 1,117★; hex/claude-council 975★ /
  last push 2026-11-30; jacob-bd/the-ai-counsel 167★ / 2026-11-25;
  autopus-ai/autopus-adk 109★; spranab/brainstorm-mcp 74★), both focus competitors'
  READMEs read for capability claims, audit-adjacent products, X signals, and a
  reply draft for `@UnusExUno` marked “owner approval only — do not post overnight”.
  `README.md` / `README.zh-CN.md` each gained an “Other open-source councils” table
  with `hex/claude-council` and `the-ai-counsel` rows (form / strength / gap) and a
  note that distribution is local binary + MCP + Magpie sidebar + `npx skills add`,
  with **no hosted mode**. No claim of a Claude Code marketplace listing anywhere.
- Files: `docs/research/2026-12-06-market.md` (new), `README.md`, `README.zh-CN.md`,
  `docs/overnight/STATE.md`, `docs/overnight/PROGRESS.md`.
- Gate: `go test ./...` 110 passed / 10 packages; `go test -race ./...` 110 passed;
  `go vet ./...` clean; `gofmt -l .` empty. Dashboard JS untouched, so `node --check`
  not applicable this cycle.
- Push: `dc5f8ae..e8f074a main -> main` on the first attempt.
- Next: T5 — release 0.2.18 per `docs/overnight/RELEASE.md` (T1–T4 all done).

## 2026-12-06 01:14 — T5 release 0.2.18 (P0, final gate)

- Commit: `b989954` release: v0.2.18 (9 files, 10 insertions / 10 deletions); annotated
  tag `v0.2.18` (`c2f603f`, message “v0.2.18: signed verdicts, approval history,
  fingerprint pinning”).
- Preconditions: `git status` clean; T1–T4 all `[x]`; pre-bump gate green
  (`go test ./...` 110 passed / 10 packages, `go test -race ./...` 110 passed,
  `go vet ./...` clean, `gofmt -l .` empty).
- Version bump: `cmd/magpie-council/main.go`, `server.json` (both version fields),
  `README.md` + `README.zh-CN.md` badges (2 occurrences each), `npm/package.json`,
  `magpie-plugin/package.json`, `.claude-plugin/plugin.json`, root `package.json`,
  `site/index.html` eyebrow (`0.2.18-dev` → `0.2.18`). `node
  scripts/sync-root-manifest.mjs --check` exit 0; `go build` binary prints
  `magpie-council 0.2.18`; no `0.2.17` left outside `docs/`.
- GitHub Release: https://github.com/JohnWangggg/magpie-council/releases/tag/v0.2.18
  — `isDraft:false`, 7 assets (`checksums.txt` + darwin/linux/windows ×
  amd64/arm64). Release workflow run `47545540975` green in 1m7s (vet + race tests +
  GoReleaser). Post-release CI runs on the release commit are green. Only annotation
  is the pre-existing Node 20 action deprecation notice (P3 follow-up, unchanged).
- npm: `magpie-council@0.2.18` and `magpie-council-plugin@0.2.18` published to
  `https://registry.npmjs.org/` on the first attempt; both `dist-tags.latest` are
  `0.2.18`. Plugin `latest` propagated in ~2 min, CLI `latest` in ~2.5 min (polled
  8×20s; the version list already had 0.2.18 while `latest` still read 0.2.17).
  End-to-end: `npx -y --registry=https://registry.npmjs.org/ magpie-council@0.2.18
  version` → `magpie-council 0.2.18`.
- MCP Registry: `mcp-publisher login github` (token from `gh auth token`, never
  printed) and `mcp-publisher publish` both succeeded first try; registry query
  returns `0.2.18 active` (older 0.2.9–0.2.17 still `active`).
- Local binary: downloaded `magpie-council_darwin_arm64.tar.gz` from the release,
  sha256 `3ccb6cfa7d63c6dc4005c2ec9991660cb8812dcdd88d686392428901f11b995f` matches
  `checksums.txt`; installed to `/opt/homebrew/bin/magpie-council` (0.2.17 → 0.2.18).
- Smoke on the released binary: `verify 20261205-161425-3bb4f954` → valid, fingerprint
  `SHA256:7935897c6f204348`, exit 0; `--expect-fingerprint SHA256:7935897c6f204348`
  exit 0; wrong pin exits 1 with `error: fingerprint mismatch: session is signed by
  ..., expected ...`; `export --lang en` prints a `## Signature` section whose
  “Verify with” line is the pinned command.
- Network/retry notes: `git push origin main` attempt 1 died with
  `RPC failed; curl 16 Error in the HTTP2 framing layer` / `send-pack: unexpected
  disconnect`; attempt 2 reported `Everything up-to-date`, and a `git fetch` confirmed
  `origin/main == b989954`, so the ref had landed. Tag push, all npm steps, and both
  MCP steps succeeded on the first attempt. No force-push, no tag rewrite, no secrets
  printed.
- Follow-ups: unchanged (per-operator approval identity; `council_verify` MCP tool /
  signature health check in CI; GitHub Action PR comment; URL source fetching;
  Node 20 action pins). None block this release.
- Final gate after the bump: `go test ./...` 110 passed / 10 packages;
  `go test -race ./...` 110 passed; `go vet ./...` clean; `gofmt -l .` empty.
  Dashboard JS untouched this cycle, so `node --check` not applicable.
- Next: none — `STATE.md` ends with `ALL_DONE`.

### Morning summary

0.2.18 is shipped end to end: T1 fingerprint pinning, T2 stale-signature re-sign
hint, T3 macOS CI job, T4 market/positioning doc + README comparison rows, then a
signed, checksum-verified release. GitHub Release `v0.2.18` (7 assets, not a draft)
built by a green workflow; both npm packages are `latest` at 0.2.18 and `npx`
installs 0.2.18; MCP Registry shows 0.2.18 `active`; `/opt/homebrew/bin/magpie-council`
is 0.2.18 and verifies + pins correctly on a real signed session. Suite stays at 110
tests, race and vet clean. Nothing is blocked; the only open items are the
non-blocking follow-ups listed above (top one: per-operator authenticated approval
identity).

## 2026-12-06 12:50 — Post-night: per-operator approval signatures (P1 follow-up)

- Motivation: `--operator alice` was self-asserted, so the approval history could
  not prove who acted. Now each approval can be signed by the operator's own key.
- Change:
  - `internal/debate/approval.go` — `ApprovalPayload` binds session, claim ID,
    claim content hash, action, decision, note, operator, source, and time.
    `ClaimContentHash` covers the judge claim + evidence + proposed copy, **not**
    operator fields or approvals, so later notes/decisions stay valid.
  - `ClaimApproval` gained `public_key`, `signature`, `payload_sha256`.
  - Store: `ClaimActionMeta.SigningKey`; signed approvals are written by both
    `SetClaimDecision` and `SetClaimNote`.
  - CLI: `claims --operator-key` / `MAGPIE_COUNCIL_OPERATOR_KEY`.
  - `verify` prints `approval signatures: N signed, M invalid` and exits 1 if any
    approval fails; `--json` returns `session_signature` + `approvals`.
  - Dashboard: approval pill (`✓ 1/1 已签`), per-entry `✓ 已签` / `⚠ 未签`,
    detail API `approval_status`.
  - ADR + transcript: each approval line now ends with signed/unsigned status.
- Tests: 116 passed / 10 packages, `-race` clean, `go vet` clean, `gofmt -l` empty.
- End-to-end (temp copies): alice signs an approval with her key, bob records an
  unsigned note, `verify` reports `1 signed, all valid`; editing the claim text
  makes both the session signature and the approval invalid with explicit errors;
  ADR shows `alice · adopt · 2026-12-06 04:58 · signed`; dashboard shows
  `✓ 1/1 已签` and `✓ 已签` in the expanded history.

## 2026-12-06 13:12 — Post-night batch 2: audit gate + council_audit

- Added `internal/debate/audit.go`: `AuditSession` produces an `AuditReport` with
  session signature/pin, approval-signature coverage, per-claim verified evidence,
  operator sign-off, rubric completeness, and explicit error/warning issues.
- Added `magpie-council audit <id>` with `--strict`, `--require-signature`,
  `--require-sign-off`, `--require-evidence`, `--require-signed-approvals`,
  `--require-rubric`, `--min-evidence-ratio`, `--json`, and the same
  `--expect-fingerprint` / `--expect-public-key` pins as `verify`.
- Added `council_audit` MCP tool with the same policy and a Markdown summary.
- Moved pin checking into `debate.CheckSignaturePins` so CLI, audit, and MCP share
  one implementation.
- Tests: audit policy matrix (clean, unverified evidence, missing sign-off, missing
  rubric, signed/tampered/strict, approval signatures), MCP tool output, tool count.
  Full gate: 125 passed / 10 packages, `-race` clean, `go vet` clean, `gofmt` empty.
- Real-session check: `audit 20261205-161425-3bb4f954` passes; `--require-sign-off`
  lists C1–C4 as errors and exits 1; a wrong fingerprint pin fails with
  `signature_pin_mismatch`.

## 2026-12-06 13:22 — Post-night batch 3: artifact mode + CI workflow

- `cmd/magpie-council/session_file.go`: shared loader for `--session-file`; checks
  JSON, non-empty ID, and an optional ID mismatch. Wired into `verify` and `audit`
  (store mode unchanged).
- New reusable GitHub workflow `.github/workflows/council-audit.yml`: builds the
  CLI from the called ref, downloads a `session.json` artifact, runs the audit,
  posts the Markdown report to the PR, and fails the job on a bad gate.
- `docs/ci/README.md` documents the local and GitHub usage.
- Tests: session-file loader (valid, id mismatch, bad JSON, missing file, empty
  args). Full gate: 127 passed / 10 packages, `-race` clean, `go vet` clean.
- Real-session check: `verify --session-file` and `audit --session-file` both pass
  on the signed 0.2.18 smoke session; `--json` returns `ok=true`, 4 claims,
  6 verified quotes.

## 2026-12-06 13:38 — Post-night batch 4: operator key pins + quorum

- `AuditPolicy.OperatorPins` binds an operator name to a key fingerprint; a signed
  approval from that operator with a different key is `operator_key_mismatch`.
- `RequireDistinctOperators` enforces a minimum number of signed approvers.
- `AuditReport` now reports `approval_operators` and `pinned_operators`; unpinned
  operators are warnings when at least one pin is configured (errors under strict).
- CLI: `--expect-operator alice=SHA256:...` (repeatable) and
  `--require-distinct-operators N`.
- MCP: `operator_pins` and `require_distinct_operators`; reusable workflow accepts
  `operator-pins` (one per line) and `require-distinct-operators`.
- Tests: pinned pass, wrong pin, one/two approver quorum, unpinned warning/strict.
  Full gate: 128 passed / 10 packages, `-race` clean, `go vet` clean.
- Real check: signed Alice approval + correct pin + quorum 1 passes; wrong pin emits
  `operator_key_mismatch` and exits 1.

## 2026-12-06 13:25 — Release 0.2.19 shipped

- Commit `8cf41f4` `release: v0.2.19`; tag `v0.2.19`.
- GitHub Release workflow `47612773849` green in ~1m; 7 assets, not a draft:
  `checksums.txt` + darwin/linux/windows amd64/arm64.
- npm: `magpie-council@0.2.19` and `magpie-council-plugin@0.2.19` published; latest
  propagated in ~2 min; `npx ... magpie-council@0.2.19 version` → 0.2.19.
- MCP Registry: `io.github.JohnWangggg/magpie-council@0.2.19` active.
- Local binary: downloaded `magpie-council_darwin_arm64.tar.gz`, checksum OK,
  installed to `/opt/homebrew/bin/magpie-council`; `version` → 0.2.19.
- Smoke: `audit` on the real signed session passes (4 claims, 6/6 verified quotes);
  `audit --session-file ... --require-signature --json` returns ok=true.

## 2026-12-06 13:55 — Post-release: dashboard audit panel

- API: `GET /api/sessions/{id}/audit?lang=zh|en[&strict=1]` returns the
  `AuditReport` plus Markdown; read-only, API-token protected.
- Dashboard: a new **审计 / Audit** button on completed sessions renders a panel with
  verdict status, claims/sign-off, verified evidence, session signature, approval
  coverage, and every issue code/message; close button hides it.
- Tests: API report + method guard; headless Chrome on a real signed session shows
  `审计报告 · 通过`, `4 · 0 已签核`, `6/6`, `✓`, `0/0`, `未发现问题`.
- Full gate: 130 passed / 10 packages, `-race` clean, `go vet` clean.

## 2026-12-06 14:05 — Post-release: offline receipt bundle

- `magpie-council bundle <id> --out receipt.zip` packages `session.json`, `adr.md`,
  `transcript.md` (optional `report.html`) plus `manifest.json` with per-file
  SHA-256/size and the session signature.
- `magpie-council bundle verify receipt.zip` re-hashes every file, rejects missing or
  unexpected entries, parses the signed session, checks the Ed25519 signature and
  approval signatures, and accepts the same fingerprint/public-key pins.
- Safety: zip-slip guard (`..`/absolute paths), per-entry 100 MB read cap, manifest
  session-id match, unexpected-file rejection.
- Tests: create/verify, tampered transcript, wrong pin, 132 passed / 10 packages,
  `-race` clean, `go vet` clean.
- Real check: 4-file receipt (session/adr/transcript/manifest) verifies with the
  expected fingerprint; tampering the transcript exits 1 with hash + size mismatch.

## 2026-12-06 14:09 — Sealed bundle manifests

- `bundle build --sign-key` (or `MAGPIE_COUNCIL_SIGN_KEY`) signs the manifest with
  Ed25519; the signature covers every file hash, so rewriting `adr.md`/`audit.md`
  and their hashes no longer passes.
- `bundle verify` checks the manifest signature and supports
  `--require-manifest-signature` and `--expect-manifest-fingerprint SHA256:...`;
  `--json` now includes `manifest_signature`.
- Tests: signed manifest verifies, wrong manifest pin fails, a rewritten ADR with a
  fresh hash fails as `manifest changed after signing`, unsigned + require fails.
  Full gate: 135 passed / 10 packages, `-race` clean, `go vet` clean.

## 2026-12-06 14:25 — Opt-in URL evidence checks

- New `internal/sourcecheck`: bounded fetch + HTML-to-text normalization + quote
  matching. Limits: 2 MiB body, 10 s timeout, 3 redirects, 20 URLs per run, 100 MB
  absolute read guard. Off by default.
- SSRF protection: the dialer resolves DNS itself and refuses loopback, private,
  link-local, unspecified, multicast, CGNAT, IPv4-mapped, and fc00::/7 / 6to4
  addresses; redirects are re-checked and capped; proxies are bypassed; optional
  host allow list.
- Cache: results live in `source-check.json` next to the session and store only
  status, page digest, and quote digests — never page text.
- CLI: `audit --check-urls`, `--allow-url-hosts`, `--url-timeout`, `--max-urls`,
  `--require-url-sources`, `--allow-private-urls` (tests only). `bundle --check-urls`
  seals the URL results into `audit.md` and the manifest.
- Audit policy: fetched+matched is silent; fetched+missed is `source_url_mismatch`
  (warning by default, error with `--require-url-sources`); unfetched stays the old
  `source_url_unverified` warning.
- MCP: `council_audit` accepts `check_urls` / `require_url_sources`.
- Dashboard: evidence URL chips show ✓ only when a cached check confirmed the quote,
  ? with the exact command otherwise; the audit panel repeats the URL summary. The
  dashboard never performs network requests.
- Tests: 19 new sourcecheck cases (private address, IPv4-mapped IPv6 address, scheme,
  body cap, timeout, redirect, allow list, dedupe, max URLs, normalization, host
  matching) + audit/API/store cases. Full gate: 153 passed / 11 packages, `-race`
  clean, `go vet` clean, `gofmt` clean.
- Real check: `audit --check-urls` against a live page reported
  `URL 来源：1/1 条引用在页面中找到`; a loopback URL was refused as `private_address`;
  headless Chrome showed `https://example.com/ ✓` with the confirmed tooltip and
  `?` with the "run audit --check-urls" tooltip when no cache existed.

## 2026-12-06 14:30 — Batch audit

- `internal/debate/batch.go`: `AuditBatch` runs one policy across sessions and returns
  pass/fail counts plus per-session error/warning counts; `FormatBatchMarkdown`
  renders a table with per-session failures in EN/ZH.
- CLI: `audit --all [--limit N] [--json]`; requirement flags keep gate semantics, so
  `audit --all --require-evidence` exits non-zero if any session fails.
- Store reuse: `--all` goes through the existing mtime-cached `List`, so repeated
  scans do not re-parse unchanged sessions.
- Tests: aggregation (nil entry, failed session, ordering), clean batch, EN/ZH
  formatting, and the CLI gate (no-gate pass, unknown flag, limit, failing gate).
  Full gate: 158 passed / 11 packages, `-race` clean, `go vet` clean.
- Real check: `audit --all` scanned 22 sessions → 12 pass / 10 fail with grouped
  failure details; `--limit 3 --json` reported 3 sessions / 2 pass / 1 fail.

## 2026-12-06 14:55 — Multi-agent parallel batch

Four workstreams ran concurrently; each agent owned a disjoint file set and did not commit.

**1. Baseline-diff batch audit** (`internal/debate/baseline.go`, CLI flags)
- `Baseline`/`BaselineEntry`/`BuildBaseline`/`Save`/`LoadBaseline`, `Delta`/`DiffBatch`/`FormatDeltaMarkdown`.
- Issue identity is `ClaimID+Code`, excluding severity and message text, so a reworded
  finding does not read as new; keys are sorted so unchanged runs produce identical files.
- `audit --all --baseline <p> --fail-on-new` gates only on regressions; `--write-baseline`
  records the snapshot. `--json` emits `{report, delta}`.
- Real check: write → rerun exits 0; tampering one claim → 1 new failure, exits 1.

**2. CI** (`.github/workflows/`)
- `council-archive-audit.yml`: dispatch + weekly schedule, optional archive artifact,
  summarizes `audit --all --json` into the step summary, fails the job on a bad result.
  Accepts both the bare and `{report,delta}` JSON shapes.
- `release-verify.yml`: on `release: published`, checksum-verifies the darwin/arm64
  asset, asserts the binary version matches the tag, and requires `audit`/`bundle`.
  Pinned to `macos-15` (arm64); `macos-14` is retired.
- `ci.yml` gained a `manifest` job running `sync-root-manifest.mjs --check`.
- All three YAML parse; the agent also ran them through a local harness.

**3. Read-only security review of `internal/sourcecheck`** — no files changed.
- Confirmed safe: DNS rebinding closed (dialer resolves and dials the IP literal),
  every redirect re-dials, redirect cap off-by-one absent, body cap and client timeout
  both effective, no page text on disk or in logs, opt-in gate holds, dashboard reads
  cache only.
- Found: string-sniffed error classification (spoofable by host name), missing reserved
  ranges (198.18/15, 192.0.2/24, 240/4, NAT64, Teredo, fec0::/10), HTML comments able to
  inject text, `--session-file` overwriting a same-ID store cache, custom HTTP client
  bypassing the guard, cache never expiring, MCP fetch without deadline.

**4. UI design** (`docs/design/archive-audit-ui.md`) — design only, no code.
- Three wireframes, CSS/typography spec, bilingual copy table, implementation checklist.
- Caught two real defects: `--radius` was referenced but never defined (audit panels had
  square corners), and `AuditBatch` cannot share one policy across sessions without
  disagreeing with the per-session panel.

### Fixes applied on top of the reviews

- `ErrPrivateAddress` / `ErrRedirect` sentinels replace message-text matching.
- `isBlockedIP` now uses a `netip.Prefix` table covering the full reserved set, with
  `Unmap()` so IPv4-mapped IPv6 is covered by the v4 rows.
- `NormalizeText` is now a small HTML lexer: comments/declarations dropped whole,
  script/style/template/noscript/head content skipped via explicit state, tags end only
  at an unquoted `>`, `<` that does not start a name stays literal, and
  `html.UnescapeString` replaces the 15-entity table (numeric entities work).
- A caller-supplied `HTTPClient` now requires `AllowPrivate`, so it cannot silently
  bypass the dialer guard.
- URL-check caching is skipped for `--session-file` runs (`urlCheckOptions.Persist`), so
  a crafted file cannot overwrite a same-ID store session's cache.
- `--radius: 10px` defined once in `:root`.

Gate after all fixes: **179 passed / 11 packages**, `-race` clean, `go vet` clean,
`gofmt` clean, dashboard JS `node --check` clean, three workflow YAMLs parse.

## 2026-12-06 15:20 — Archive health overlay (implements the design doc)

- `GET /api/audit/archive?limit=N[&strict=1]` (API-token, GET only):
  - lists all sessions, **skips running** ones into `skipped_running` (a running
    debate always fails "not completed"/"no verdict"), truncates to `limit` (1..200,
    default 30).
  - audits **per session** with `RequireRubric: len(sess.Criteria) > 0` and that
    session's cached URL checks. Deliberately does not use `debate.AuditBatch`,
    which takes one policy for all sessions and would disagree with the panel.
  - returns a slim projection (`session_id/topic/status/created_at/ok/errors/
    warnings/auditable`); the full `AuditReport` is dropped.
- Dashboard: `.archive-entry` in the rail (badge `passed/total`, warn tone on
  failures), `#archiveBackdrop` dialog overlay with skeleton/error/report states,
  four reused `.audit-metric` tiles, failure list + collapsed pass list, and a
  footer with the scan scope and a force-refresh button.
- Interaction: memory-only cache (never prefetched); clicking a failure closes the
  overlay, selects the session, and auto-opens its audit panel
  (`pendingAuditFor`); non-auditable rows focus the hero heading instead; Esc
  closes only the overlay (early-return before the global cleanup, so the mobile
  rail is untouched) and restores focus to the entry; Tab is trapped; the overlay
  re-renders from cache on language switch.
- Also fixed a latent bug the design doc caught: `--radius` was referenced but
  never defined, so every audit panel had square corners.
- Tests: archive endpoint (aggregate, running skipped, projection has no `issues`,
  405/401), and an agreement test asserting the archive entry and the single
  session panel reach the same verdict for a session with an unscored rubric.
- Browser checks on the real archive (21 auditable sessions, 12 pass / 9 fail):
  entry badge, failure list, click-through → session + auto audit panel, Esc
  without collapsing the rail, focus return, cached reopen with no skeleton,
  zh↔en re-render of the open overlay.
- Gate: **181 passed / 11 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  dashboard JS `node --check` clean.

## 2026-12-06 15:45 — Release-blocking audit findings, fixed

A read-only pre-release audit found two blockers; both are fixed and covered.

**B1 (security): one matched quote vouched for every claim on the same URL.**
- `matches` was keyed by URL, so a page containing one real quote made an invented
  quote on the same page read as verified. Reproduced: `2/2` verified, gate green.
- Fix: `AuditPolicy.URLSourceMatches/Failure` are now `func(url, quote)`, resolved
  from raw fetch records by `debate.URLSourceResolver`. Keyed by `(url, quoteDigest)`.
- `sourcecheck.QuoteDigest` and `debate.quoteDigest` are duplicated (no import
  cycle) with `TestQuoteDigestMatchesSourcecheck` pinning them together.
- Also fixed: MCP `checkSessionURLs` clobbered the cache; it now merges.
- Re-verified: same fixture reports `1/2` and names C2 explicitly.

**B2 (gate bypass): `--fail-on-new` swallowed every other gate, and batch never
checked signature pins.**
- `--fail-on-new` returned early; `--require-signature --fail-on-new` passed an
  entirely red archive. Fix: the regression check now runs *in addition to* the
  existing gates.
- `--expect-fingerprint` was ignored under `--all` because pins were patched into
  the report only on the single-session path. Fix: `AuditPolicy.SignaturePins`,
  enforced inside `AuditSession`, so CLI, batch, MCP, and dashboard all check it.
- Re-verified: batch with a wrong pin now exits 1 with `signature_pin_mismatch`.

**Also fixed from the same audit**
- Dashboard panel judged URL evidence by `status == "verified"` per URL, so it
  could disagree with the overlay and the evidence chips. Both now share
  `sourceCheckRefs` + `URLSourceResolver`.
- `archiveCache` never invalidated: deleting/clearing sessions left stale badges
  and dead rows. Now dropped on delete/clear and whenever the polled
  `id:status` fingerprint changes; a failed jump clears `pendingAuditFor`.
- `[hidden]` lost to `.archive-entry{display:flex}` / `.btn{display:inline-flex}`,
  so the refresh button rendered during loading and the entry rendered empty.
  Added `[hidden]{display:none !important}` (also fixes the older clear button).
- CI archive audit reported `PASS` for an empty archive, which a scheduled run on
  a hosted runner always is. `sessions == 0` now exits 1.
- `--write-baseline` wrote before the gate ran, so a failing run adopted its own
  regressions and the next run was green. Now written only after all gates pass;
  same-file read+write is refused; `LoadBaseline` rejects an unknown version
  instead of treating it as empty.

Gate: **188 passed / 11 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
dashboard JS `node --check` clean, three workflow YAMLs parse. Browser-verified:
`[hidden]` computed display, badge `1/2` → empty after deleting a session, rescan
showing only the surviving session.

## 2026-12-06 16:50 — Release 0.2.20 shipped

- Commit `f87b755` `release: v0.2.20`; tag `v0.2.20`. Pre-release gate:
  188 passed / 11 packages, `-race` clean, `go vet` clean, `gofmt` clean,
  `sync-root-manifest --check` clean, `version` → 0.2.20.
- **Blocking findings fixed before tagging** (see the 15:45 entry): URL quotes no
  longer vouch for each other, `--fail-on-new` no longer swallows the other gates,
  signature pins apply to batch/MCP/dashboard, dashboard URL judgement unified,
  archive cache invalidated, `[hidden]` restored, empty archive fails CI,
  baselines written only after gates pass.
- **Release verify never fired.** GoReleaser publishes the release with
  `GITHUB_TOKEN`, and GitHub does not start workflows from events that token
  creates — so `release: published` was dead. Added `workflow_run` on Release plus
  `workflow_dispatch`, resolve the tag from whichever trigger ran, and skip
  cleanly when the Release run did not succeed. Manually dispatched it:
  run `47629724575` green (checksum, version stamp, `audit`/`bundle` present).
- GitHub Release `v0.2.20`: 7 assets, not a draft; workflow `47629008326` green in
  ~1m27s. Release body replaced with the human-facing notes from
  `docs/release/2026-12-06-v0.2.20.md`, with the auto commit list folded into a
  `<details>` block.
- npm: both packages published; `latest` reached 0.2.20 (plugin ~1.5 min, CLI
  ~2.5 min). `npx magpie-council@0.2.20 version` → 0.2.20 (first attempt hit a
  transient `fetch failed`, second passed).
- MCP registry: first publish 400'd because npm had not propagated the version
  yet; retried after propagation and got `0.2.20 active`.
- Local binary replaced from the release, checksum verified.
- Smoke on the released binary: single `audit` passes; `audit --all --limit 3`
  reports 2 pass / 1 fail; `bundle` + `bundle verify` validate a real session.

## 2026-12-06 17:20 — 0.2.21-dev: low-priority audit items

- **Quote matching could pass on a substring.** `strings.Contains` with a 4-rune
  floor meant a citation of `test` verified against a page saying `latest`.
  Replaced with a phrase matcher: 12-rune minimum, ASCII word boundaries, CJK
  still matches without separators, and typographic quotes/dashes folded on both
  sides. Verified live: `test` now fails, `the contest was close` passes.
- **MCP URL fetching had no overall deadline** (up to 20 × 10s). Added
  `Options.TotalTimeout`; `Run` stops issuing requests once the budget is spent and
  reports the remainder as skipped. MCP uses 60s.
- **`--check-urls` / `--require-url-sources` were accepted under `--all` and
  silently ignored**, yet counted as gate flags. Now honoured per session through
  `AuditBatchWithPolicy`, which takes a `func(*Session) AuditPolicy` so each
  session's own URL cache applies.
- `/api/audit/archive` rejected negative limits but silently turned `limit=0` into
  1; 0 now means "all" like the CLI, capped at 200.
- Removed dead code: `quoteMatches` (0 references), `StatusTooMany`, and an unused
  `atStart` branch.
- Gate: **196 passed / 11 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  dashboard JS `node --check` clean.

## 2026-12-06 17:35 — 0.2.21-dev: diff trust section, CI on Node 24, archive trend

- **`diff` trust section.** Two verdicts can have identical claims while only one is
  signed and approved; the old diff showed neither. It now emits a trust block with
  signature state (`unsigned → valid · SHA256:...`, or the invalid reason), approval
  counts, newly added operators, and rubric coverage. The section is omitted when
  nothing changed, so ordinary claim diffs stay clean. Covered by three tests
  (gain, rubric change, unchanged-omitted).
- **CI on Node 24.** Verified each action's `runs.using` via the GitHub API rather
  than guessing: checkout v7, setup-go v7, setup-node v7, download-artifact v8,
  goreleaser-action v7 all run on node24. 18 references updated across five
  workflows. `download-artifact` v8 now defaults `digest-mismatch` to `error`
  (good for an audit gate) and its `path` change only affects `artifact-ids`
  downloads, which we do not use. The manifest job's own Node moved 20 → 24.
  All YAML parses; `actionlint` clean.
- **Archive health trend.** The overlay remembers the previous scan's failing ids in
  memory and reports "N new failures", "N fixed", "same as last check", or "first
  check — saved as baseline". Verified all three transitions in a browser against a
  temp archive: baseline → tampered (+1 new) → restored (+1 fixed).
- Gate: **199 passed / 11 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  dashboard JS `node --check` clean, five workflow YAMLs parse.

## 2026-12-06 17:55 — 0.2.21-dev: team audit policy file

- `audit --policy <path>` reads gates from a reviewed JSON file. Motivation: the
  same `--require-*` wall was retyped in every CI job, and a typo silently
  weakened the gate; a file shows up in review.
- Loader decodes with `DisallowUnknownFields`, so `"require_signature "` (trailing
  space) or `require_signatur` fails loudly. Version, ranges, empty operator names,
  and malformed fingerprints are validated before any session is read.
- Explicit CLI flags override the file, verified end-to-end
  (`--require-signature=false` wins over `"require_signature": true`).
- **Critical fix found while wiring it:** `gateMode` was derived from which flags
  were *typed*, so a policy file that enabled `require_signature` produced a report
  full of errors but still exited 0. It now derives from the effective settings.
- `--write-policy` records the gates a run actually applied (defaults omitted), so
  a red CI run can be reviewed with the exact policy attached.
- Deliberately did **not** let the file set `--limit`: silently auditing fewer
  sessions because a file said so is the wrong surprise for a security gate.
- Tests: parsing, unknown-field rejection, eight validation failures, flag
  override, write/load round trip, and two end-to-end CLI cases (file drives the
  exit code; written policy is loadable after a failing run).
- Gate: **206 passed / 11 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 17:50 — 0.2.21-dev: remedies and policy-carrying receipts

- **`audit --explain`** appends a "how to fix" section with one line per distinct
  error code (errors only; warnings get no advice). Covers all 21 codes the auditor
  can emit, EN/ZH, with real commands (`sign`, `claims --decide`, `--check-urls`,
  `run --follow-up`). Batch mode deduplicates across sessions, so a 200-session scan
  prints one line per code rather than 200 copies.
- **Receipts record their policy.** `bundle --policy <file>` audits under that
  policy and seals it into `manifest.json`; `bundle verify --expect-policy <file>`
  fails if the receipt was sealed under different rules (`bundle recorded no policy`
  when absent). This answers "passed what, exactly?" without reconstructing flags.
- Tests: every code has EN+ZH advice, dedup, clean-report empty section, batch
  dedup; bundle policy round trip, mismatch, and missing-policy cases.
- Gate: **212 passed / 11 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 18:05 — 0.2.21-dev: remedies in the dashboard and MCP

- `debate.RemedyList` returns one entry per distinct error code, so every consumer
  renders the same advice instead of duplicating 21 strings per UI.
- Dashboard audit panel appends a 「怎么修 / How to fix」 block under the issues,
  populated from the audit API's new `remedies` array.
- `council_audit` MCP output gains `remedies` and appends the same section to its
  Markdown; `explain: false` turns it off for callers that only want codes.
- Verified in a browser on a real failing session: the panel lists
  `evidence_unverified` with its advice, and the warning `unsigned_session` gets no
  fix line (warnings are not actionable failures).
- Gate: **214 passed / 11 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 18:20 — 0.2.21-dev: dashboard applies the team policy

- `ui --policy <file>` loads the same policy file as `audit` and hands it to the
  web server; `SetAuditPolicy` stores a copy plus the gate labels.
- Both dashboard audit paths (single session and archive overlay) now start from
  that policy instead of zero, so a session that fails in CI fails here too.
- New `GET /api/audit/policy` returns `{configured, path, gates, policy}`; the
  overlay renders "按策略文件审计：… · 启用的门禁：…" or "未指定策略文件，按内置
  默认审计（可能比 CI 宽松）".
- **Bug found while testing:** serializing `debate.AuditPolicy` directly produced an
  empty body, because it holds `func` fields that `json.Marshal` rejects, and the
  encode error was swallowed. The handler now projects to a JSON-safe struct;
  a regression test asserts the body is non-empty and pins are sorted.
- Verified in a browser: with `--policy`, the banner names the file and gates; with
  no policy, the banner warns it may be looser than CI.
- Gate: **216 passed / 11 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 18:35 — 0.2.21-dev: stdin policies and HTML receipts

- `--policy -` reads the policy from stdin (1 MiB cap, empty input is an error, not
  a silent fall back to defaults). CI can generate a policy per job without writing
  a file that later leaks into another job.
- `bundle verify --html <path>` writes a standalone receipt: verdict banner, trust
  state (session signature, fingerprint, approvals, manifest signature), findings,
  remedies, the policy gates, and every file hash.
  - Self-contained: no `<script>`, no remote URLs, no `@import`; system fonts and
    `prefers-color-scheme`, so it renders offline. A test asserts those absences.
  - Refuses to render for an unverified bundle — a receipt that looks trustworthy
    must never come out of a failed check.
  - Escapes user text (topic, issue messages) and turns `backticks` into `<code>`
    after escaping, so advice quoting a command renders as a command without
    opening an injection hole. Both behaviours are tested with hostile input.
  - English and Chinese; verified in a browser on a real passing and a real failing
    session.
- Gate: **224 passed / 11 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 18:50 — 0.2.21-dev: receipt page shared with the dashboard

- Moved the receipt template into `internal/receipt` so the CLI and the dashboard
  render the same page from one implementation; the CLI test file shrank to the
  bundle-integration case, the rendering tests now cover the shared package.
- Added `Verified` to the view: a bundle receipt says "hashes and signatures
  checked"; a dashboard receipt says "generated live, not hash-verified". Without
  that distinction a rendered page could be mistaken for a checked artifact.
- `GET /api/sessions/{id}/receipt?lang=…` renders from the store with the current
  policy; the session page has a 收据 link.
- **Bug found in verification:** the link returned 403 because a plain `<a>` cannot
  set the `X-Council-Token` header. The route now uses the report auth path (query
  token), like `report`/`events`; browser fetch of the real link returns 200.
- Gate: **227 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 18:35 — 0.2.21 pre-release audit (self-run; the agent died mid-review)

Reviewed the 11 commits since v0.2.20 by hand after the delegated auditor lost its
connection. Four real issues found and fixed:

1. **Empty archive passed the gate.** `audit --all --data-dir <wrong> --require-signature`
   printed "没有失败项" and exited 0 — the same failure mode already fixed inside the
   CI workflow, but still present in the CLI. Gate mode now fails when zero sessions
   were audited; advisory mode stays quiet.
2. **Policy pins could be silently dropped.** `--policy` file pins were ignored
   wholesale when the caller also passed `--expect-operator`. Now merged per
   operator: the flag wins only for the operator it names, other file pins survive.
3. **CJK quote floor regression.** A flat 12-rune minimum rejected ordinary Chinese
   citations; Han quotes now use an 8-rune floor, ASCII keeps 12 (ASCII needs word
   boundaries to be meaningful).
4. **`--policy -` hung on a terminal.** It now refuses a char device and explains
   that it expects a pipe.

Checked and found sound: batch URL closure captures `refs` per block (no loop-var
aliasing), `policyFor` copies the policy value, `bundleManifest` field order keeps
old manifests byte-identical (Policy is omitted when nil, before BundleSignature),
`SetAuditPolicy` runs before serving so `auditGates` has no race.

Gate: **231 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 18:40 — 0.2.21 shipped; recoverable deletes

**Release 0.2.21** — commit `6d0e0e0`, tag `v0.2.21`. Release workflow green, 7
assets; npm both packages 0.2.21; MCP registry 0.2.21 active; local binary
checksum-verified. Release verify **triggered automatically** via `workflow_run`
(run `47638506079`, green) — the trigger fix from 0.2.20 worked.

Pre-release audit found four issues, all fixed before tagging: empty archive
passing a gate, policy pins being dropped when `--expect-operator` was also given,
a CJK quote-floor regression, and `--policy -` hanging on a terminal.

**Data loss noticed during the release smoke test.** All *completed* sessions were
gone from `~/.local/share/magpie-council/sessions` (mtime 18:21:58); only
failed/running ones remained — the exact signature of the dashboard's "clear
completed" action. Cause not conclusively proven (the Magpie sidebar embeds the
same page and talks to the same store), but the root problem is that deleting was
irreversible. Fixed:

- `FSStore.Delete` now moves the session into `<data-dir>/.trash/<id>-<unixnano>`.
- `FSStore.Purge`, `ListTrash`, `RestoreTrash` (restore refuses to overwrite).
- `magpie-council trash [--restore latest|--purge <entry>|--empty]`.
- Tests: delete→list→restore round trip, restore-over-existing refusal, purge and
  path-traversal rejection.

Gate: **234 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 18:45 — prune by status

The owner confirmed the deleted sessions were their own cleanup, and that they had
meant to delete the *failed* ones too — the dashboard's "clear completed" only
touches `completed`, so `failed` survived.

- `magpie-council prune --status failed[,completed] [--older-than 48h] [--force]`
  - previews by default; nothing is deleted without `--force`
  - refuses `running` unless `--include-running` is given, because a live debate is
    not clutter
  - deletions go through `Delete`, so they land in `.trash` and are recoverable
- Ran it on the owner's store: 7 failed sessions moved to trash, 2 entries left
  (one running, one orphaned lock dir with no `session.json`).
- Tests: status required, unknown status, running refusal, preview-does-not-delete,
  force+trash round trip, `--older-than` cutoff, running survives a mixed prune.
- Gate: **239 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 19:05 — bug sweep on 0.2.22-dev

Found and fixed five issues:

1. **`trash --empty --restore latest` emptied the whole trash.** The action switch
   ran `--empty` first and ignored `--restore`. Destructive actions are now
   mutually exclusive and require `--force`. I hit this myself while testing
   against the real store, which permanently removed the seven failed sessions
   just pruned — the owner had already asked for those deleted, so no wanted data
   was lost, but the recovery window was.
2. **Receipts called a running debate "audit failed".** A live session has no
   verdict; the page now shows an in-progress banner, skips findings/fixes, and
   the dashboard only offers 收据 once a verdict exists.
3. **An empty batch printed "PASS".** It now says nothing was audited.
4. **`audit --all` silently ignored `--session-file` and stray positional ids.**
5. **`audit --all` counted running debates as failures**, turning CI red whenever a
   debate was open. It now skips them with a printed count, plus `--include-running`.

Gate: **245 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 19:20 — orphan cleanup

A killed run can leave a session directory with no `session.json` (usually just a
stale `.run.lock`). `List` skips those, so nothing ever cleaned them up and they
stayed invisible.

- `store.ListOrphans(minAge)` / `RemoveOrphan(id)`:
  - skips `.trash`, invalid ids, anything with a `session.json`, anything younger
    than the age floor, and anything whose run lock is still held
  - the lock probe is the safety property: a directory may exist for a moment
    before the first `session.json` is written, and that window belongs to a live
    run
  - `RemoveOrphan` re-checks both conditions rather than trusting the listing
- `prune --orphans [--older-than 1h] [--force]`: preview by default, refuses to
  combine with `--status`.
- Removed the one real orphan (`20261205-150021-8acb011c`, 0 B); the running
  session was untouched.
- Tests: listing excludes real/fresh/locked dirs, removal refuses real sessions,
  held locks and bad ids, and the CLI preview/force path.

Gate: **251 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 19:45 — second bug sweep

Six more issues found by hands-on testing of edge inputs:

1. **`null` policy files were accepted** and decoded to a zero policy, silently
   running with every gate off. `{"version":"1"} junk` was also accepted because
   only the first JSON value was decoded. Both are now hard parse errors.
2. **A policy that enables no gates** now prints a warning instead of silently
   auditing in advisory mode (not an error, so `--write-policy` round trips still
   work).
3. **Deleting a running session was allowed**, moving a live run's directory out
   from under it. `Delete` now refuses when the run lock is held; the dashboard
   also stops rendering the delete button for a live (non-orphaned) session.
4. **`bundle` sealed running debates** by default, producing a receipt that stops
   being true on the next round. It now refuses unless `--allow-incomplete`.
5. **`bundle --policy` with `require_url_sources` never fetched the URLs**, so the
   sealed audit failed citations the policy asked it to verify. It now fetches
   when the policy requires URL evidence.
6. **A negative `--older-than`** put the cutoff in the future and would mark the
   whole archive as old. Rejected now.

Also checked and sound: `.trash` invisible to `List`, orphan lock probe, restore
path parsing with hyphenated ids, archive/receipt handling of orphaned running
sessions, `audit --all` rejecting `--session-file`.

Gate: **256 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
dashboard JS `node --check` clean.

## 2026-12-06 20:20 — third sweep: concurrency and policy consistency

- **Store mutations were partially unlocked.** `Save` took `s.mu`, but `Delete`,
  `RestoreTrash`, `Purge`, `WriteSourceChecks`, and `RemoveOrphan` did not, so a
  save could interleave with a rename-away. All mutations now share `s.mu`; a
  stress test hammers save/delete/restore on one id under `-race` and asserts the
  survivor is always loadable.
- **Web UI policy fields were racy** if `SetAuditPolicy` ran after startup. Added
  `auditMu` (RWMutex), snapshot copies for `auditGates`, and a test that hammers
  five endpoints while toggling the policy, under `-race`.
- **`require_url_sources` downgraded to a warning** when no fetch had run, so the
  dashboard (which never fetches) could pass a session the CLI fails. It is now an
  error in that case too.
- **`bundle --policy` ignored `url_hosts` / timeouts / caps**, fetching any host
  while the file claimed a restriction. Now applied, with `--allow-url-hosts` as an
  explicit override; covered by a test that a host outside the allow list is not
  verified.
- **`prune` aborted mid-way** when a session started running between listing and
  deleting. It now skips that session with a message and finishes the rest.
- **`RemoveOrphan` didn't re-check the age floor**; a directory created after the
  scan could be swept. It now refuses anything younger than the floor.
- Removed dead code (`pruneTargets`, `OrphanPath`).

Gate: **262 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean.

## 2026-12-06 20:45 — scoped link tokens

The receipt and report links carried the full API token in the query string, so a
forwarded link handed over control of the whole local API, not just that page.

- `internal/webui/scoped.go`: HMAC-SHA256 over `<scope>\n<session>\n<exp>`, encoded
  as `v1.<exp>.<sig>`, verified with `hmac.Equal`. Tokens are bound to one action
  and one session and live 30 minutes.
- `withScopedAuth(scope)` accepts either the scoped token (`?st=`) or the plain API
  token (`?token=`, kept for older links). Report, receipt, and SSE now use it.
- `/api/sessions/{id}` returns `report_url` / `receipt_url` / `events_url` with
  scoped tokens, so the payload itself never contains the API token.
- The dashboard opens a fresh link on click (the href's token may be 30 minutes
  old), and falls back to the href if the refresh fails.
- Tests: round trip, scope/session binding, wrong secret, expiry, garbage, a
  receipt token rejected for report/another session, legacy `?token=` still works,
  and the detail payload does not contain the API token.

Verified in a real browser: both links carry `st=`, no `token=`, the receipt returns
200, and the SSE stream opens with a scoped token.

Gate: **267 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
dashboard JS `node --check` clean.

## 2026-12-06 19:20 — v0.2.22 released

- Tag `v0.2.22` → Release run `47642417240`: goreleaser built 7 assets, Release
  verify `47642560802` green.
- npm `magpie-council@0.2.22` published; `npx -y magpie-council@0.2.22 --version`
  downloads the release binary and prints `0.2.22`.
- MCP registry: the stored JWT had expired and the device flow needs a browser, so
  publishing now runs from `.github/workflows/mcp-registry.yml` using GitHub OIDC
  (`workflow_run` on Release + `workflow_dispatch`). It verifies `server.json`
  matches the tag, publishes, and the registry reports
  `io.github.JohnWangggg/magpie-council 0.2.22 isLatest=True`.
- `magpie-council-plugin@0.2.22` published. It failed the first time with ENEEDAUTH
  because the machine's user-level registry is a Tencent mirror and the plugin
  package had no `publishConfig`; pinning `publishConfig.registry` to npmjs fixes it.
- Local `/opt/homebrew/bin/magpie-council` rebuilt: `0.2.22`.
- Fixed `--help` exiting 1 (scripts saw usage as a failure).

## 2026-12-10 16:15 — v0.2.23: the page plugin's daemon lifecycle

Symptom: the Magpie sidebar page intermittently said `暂未连上 127.0.0.1:3493`
while the service was in fact running.

Evidence from `~/Library/Logs/magpie/app.log`:

```
plugin: [magpie-council ui] UI listening on http://127.0.0.1:3493
plugin: [magpie-council ui] error: listen tcp 127.0.0.1:3493: bind: address already in use
plugin: [magpie-council] could not start UI service: ... failed to start
```

Two plugin hosts probed "down" simultaneously and both spawned a daemon. The loser
got `EADDRINUSE`, only waited on its *own* child's health, then reported a failure
even though the winner was serving.

- `startService` now re-probes after a failed wait and adopts the winner; the same
  applies when the child exits but health answers.
- The daemon is spawned `detached` + `unref()` and is no longer killed on host
  teardown — closing one Magpie window used to take the UI away from every other
  window that had adopted it.
- `ensureStarted` re-checks the cached handle on every page open, so a daemon that
  died is restarted instead of silently reused.
- `ui --idle-timeout` (plus `MAGPIE_COUNCIL_IDLE_TIMEOUT`) lets a daemon exit after
  20m with no request and no open stream; an SSE stream counts as activity. Env, not
  a flag, so an older binary ignores it instead of refusing to start.
- `node --test magpie-plugin/index.test.mjs` covers start / reopen / restart and
  runs in CI. Fixed the Chinese README documenting the plugin port as 3497.
- Release `v0.2.23`: goreleaser 7 assets, Release verify green, npm CLI + plugin
  `0.2.23`, MCP registry latest `0.2.23`, local binary + installed plugin `0.2.23`.
- The MCP workflow now waits for the npm version and retries: the registry rejects
  a version npm has not indexed yet, which is what failed the first run.

## 2026-12-10 — post-v0.2.23 audit and roadmap

- Added `docs/roadmap/2026-12.md` with P0/P1/P2 follow-up work for daemon ownership,
  scoped-token boundaries, orphan/prune concurrency, bundle/policy integrity, and
  the multi-channel release chain.
- Review found no immediate regression requiring code changes: the existing v0.2.23
  lifecycle tests and the Go lock/scoped/bundle/policy suites pass locally.
- High-value remaining risk is validation coverage rather than a confirmed defect:
  there is no real multi-process orphan/prune race test, no versioned health ownership
  contract, and no complete bundle policy-digest/repeated-entry matrix.
- The plugin package has no `test` script; CI currently invokes `node --test
  magpie-plugin/index.test.mjs` directly. Normalize that entry point before the next
  package release.

## 2026-12-10 17:30 — P0.1 and P0.3

- **P0.1 daemon contract.** `/api/health` now returns `protocol` (`council.ui/v1`),
  `instance`, `pid`, `started_at`, and `address`. The plugin adopts only a matching
  service with a known protocol; a missing protocol is accepted for older binaries,
  while a foreign service or unknown protocol is reported with the reason instead
  of being adopted. Verified end to end: a python server answering
  `service=someone-else` on the port produced
  `already used by another local service (service someone-else)` and was not
  replaced; the real daemon answers with `protocol: council.ui/v1`.
- **P0.3 cross-process orphan proof.** `internal/store/orphans_process_test.go`
  re-executes the test binary to hold a real flock: while it lives, repeated
  `ListOrphans` scans never see the directory and `RemoveOrphan` refuses; after the
  process is killed the same directory becomes collectable. A clean-exit stale lock
  is covered separately.
- P0.2 partially closed: a scoped share token is rejected by `POST /api/debates`
  and by header auth.
- Gate: **275 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  7 plugin host tests pass.

## 2026-12-10 17:45 — P0.4 bundle immutability

- Manifest now records `policy_sha256` over the normalized policy struct. Verify
  recomputes it, so an unsigned bundle whose policy block was edited fails with
  "policy digest mismatch" instead of quietly proving weaker gates. `--expect-policy`
  compares the digest too, and formatting (key order, explicit `false`) does not
  change it — tested.
- `readBundle` rejects duplicate entries (two entries with one name let a reader and
  a verifier hash different bytes), backslash traversal that `filepath.ToSlash`
  leaves intact on Unix, and entries/archives over a size limit. It reads one byte
  past the limit so a truncated read is reported as oversize rather than hashing a
  prefix. Limits are variables (<4 MiB manifest, <64 MiB entry, <256 MiB total) so
  tests can lower them.
- `--allow-incomplete` warns that the sealed verdict may change.
- Gate: **282 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  7 plugin host tests pass.

## 2026-12-10 18:00 — P0.2 closed, P1.1 version single-source

- P0.2: added the expiry boundary (valid at exp-1s, rejected at exp itself) and a
  test that a bogus scoped token answers identically for an existing and a missing
  session, so the endpoint is not an id oracle.
- P1.1: `scripts/version.mjs` reads the canonical version from
  `cmd/magpie-council/main.go` and checks or rewrites `server.json` (both fields),
  root and plugin `package.json`, `npm/package.json`, `.claude-plugin/plugin.json`,
  both README badges, and the CHANGELOG header — 9 files, one input.
  - CI runs `--check`; the release job also refuses `tag != version` and any
    `-dev`/`-rc` suffix before building.
  - Verified both directions: editing `server.json` makes `--check` fail loudly, and
    `--set 0.2.24-dev` restores it byte-for-byte.
- Plugin now has `npm test` (`node --test index.test.mjs`); the root manifest drops
  `scripts` because its paths are relative to `magpie-plugin/`.
- Gate: **284 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  7 plugin tests pass.

## 2026-12-10 18:20 — P1.3 cancelled terminal state

Stopping a debate recorded it as `failed`, so `audit --all` failed the archive
gate, the receipt listed "not completed / no verdict" as findings, and the badge
called a deliberate stop a broken debate.

- Added `debate.SessionCancelled`. `failAndPersist` distinguishes
  `context.Canceled` (cancelled) from `context.DeadlineExceeded` (still failed —
  a timeout is the system giving up, not the operator stopping).
- `audit --all` and the archive overlay skip cancelled sessions and count them
  separately (`skipped_cancelled` in the API, shown in the overlay).
- Receipt: a cancelled run gets its own banner and no issue/remedy sections.
- `prune --status cancelled`; `bundle` refuses cancelled unless `--allow-incomplete`
  (with a warning).
- `Server.Close` now bounds the wait at 10s so a context-ignoring call cannot block
  shutdown.
- Tests: engine cancellation ends `cancelled` and wraps `context.Canceled`,
  localization, audit non-auditability, archive skip counts, prune by status,
  receipt banner, bundle refusal. The existing cancel test was updated from
  `failed` to `cancelled`.
- Gate: **291 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  7 plugin tests, version check consistent.

## 2026-12-10 18:35 — P1.2 daemon observability

- The plugin now emits one `event=<name>` line per lifecycle transition
  (`spawn`, `adopt`, `port_foreign`, `lost_bind_race`, `exit`, `stale_handle`,
  `start_failed`) instead of prose, so `grep "event=" ` in Magpie's log answers
  "what happened to 3493" directly.
- The daemon logs `event=listen addr=… version=… idle_timeout=…` and
  `event=idle_exit idle_for=…`; `/api/health` reports `idle_timeout` too.
- **Found a real defect while writing the soak test**: `ensureStarted` ignored the
  requested port when a daemon was cached, so changing the `port` plugin option kept
  serving the old one. It now notices the port change and restarts.
- Soak test: five SIGKILL/open cycles on one port, asserting one respawn per crash
  and exactly one listener at the end.
- Gate: **292 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  8 plugin tests, version + manifest checks clean.

## 2026-12-11 09:35 — P2.3 limits and P2.2 compatibility

Morning check: v0.2.24 was tagged and released overnight (Release verify green, MCP
registry 0.2.24, npm CLI + plugin 0.2.24, local binary 0.2.24). HEAD had also gained
a read-only `doctor` command; ran it against the live daemon — it reports store
counts, orphans/trash, daemon identity, token mode 0600, and flagged that the
running daemon (0.2.24) differs from the CLI (0.2.25-dev).

- **SSE cap**: 64 concurrent streams by default, 429 + `Retry-After` beyond it.
  A freed slot is reusable, covered by a test that opens two, gets 429 on the
  third, cancels one, and opens another.
- **Old bundle compatibility**: a hand-built 0.2.21-era manifest (no policy digest,
  no bundle signature) still verifies; the new fields stay optional.
- Request bodies were already bounded by `MaxBytesReader` on every JSON route.
- Gate: **307 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  8 plugin tests, version check consistent.

## 2026-12-11 09:50 — v0.2.25 released

- `doctor` (added overnight) is now in a release. Verified it is truly read-only:
  `store.NewFSStore` creates its directory, so `collectDoctor` now stats the path
  and skips the store when it does not exist. Test asserts the directory is not
  created.
- SSE streams capped at 64 with 429 + Retry-After; a freed slot is reusable.
- Compatibility tests: 0.2.21-era bundle verifies; protocol-less daemon is adopted.
- Moved two changelog entries that had landed under the already-released 0.2.23.
- Release: tag `v0.2.25`, 7 assets, npm CLI + plugin 0.2.25, MCP registry 0.2.25,
  local binary and installed Magpie plugin 0.2.25 (replacing the 0.2.25-dev copy the
  overnight loop had installed).
- Gate: **308 passed / 12 packages**, `-race` clean, `go vet` clean, `gofmt` clean,
  8 plugin tests.

## 2026-12-11 09:30 — launch prep found a real audit hole

While checking that the launch copy was true ("the auditor checks the transcript"),
it turned out it was not: `AuditSession` trusted `ClaimEvidence.Verified` from
`session.json` and never re-read the transcript. A session edited to mark a
fabricated quote as verified passed every gate that reads the flag.

- Extracted `evidenceRound` (pure) and made the audit re-derive each match from the
  seat's statements; a rewritten transcript now un-verifies the claim too.
- Fixtures had to grow the transcript they claimed to have checked — a fixture that
  only sets the flag describes an inconsistent session.
- Released `v0.2.26` (7 assets, Release verify green, npm CLI + plugin, MCP registry
  `latest`), so the launch copy matches shipped behaviour.
- `docs/launch/2026-12-11-launch.md`: Show HN body, 7-post X thread, prepared answers
  for the obvious objections (macOS dependency, judge fallibility, prompt injection),
  a day-of checklist, and an explicit "what we do not claim" list.
- MCP publish is now idempotent: a manual dispatch racing the workflow_run made the
  loser fail with "duplicate version" even though it was published.
