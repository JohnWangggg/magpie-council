# Overnight goal — 2026-12-06

## Mission

Move `magpie-council` from `0.2.18-dev` to a **shipped, signed, auditable 0.2.18**:
fix the highest-value audit gaps, keep the full test suite green, update docs/site,
and only then cut the release. Work autonomously; do not wait for the owner.

Owner is asleep. Do not send X/HN/email messages, do not buy anything, and do not
delete unrelated files. File edits, tests, commits, GitHub/npm/MCP releases are in scope.

## Non-negotiable boundaries

- Repo: `/Users/johnwang/研究/magpie-council`
- Never print, log, or commit API keys, tokens, private keys, or `.env` contents.
- Never force-push, never rewrite published tags, never delete a session/user file.
- Do not post to X, Hacker News, email, or chat on the owner's behalf.
- If a task is ambiguous or blocked, write `BLOCKED: <reason>` in `STATE.md`, move on.
- One task per worker cycle. Commit and push after each task; do not batch unrelated work.
- On network errors (`HTTP2 framing layer`, `unexpected EOF`, `ETIMEDOUT`, 5xx), retry
  up to 5 times with backoff (10s, 30s, 60s, 120s, 240s). A commit must never be lost.
- Release only when every prior task is done and the quality gate passes.

## Definition of done

1. `go test ./...` and `go test -race ./...` pass; `go vet ./...` clean.
2. `0.2.18` is in all 8 version locations plus `site/index.html`.
3. GitHub Release `v0.2.18` has the 7 expected assets and is not a draft.
4. npm `magpie-council@0.2.18` and `magpie-council-plugin@0.2.18` are `latest`.
5. MCP Registry `io.github.JohnWangggg/magpie-council@0.2.18` is `active`.
6. `npx -y magpie-council@0.2.18 version` prints `0.2.18`.
7. `magpie-council verify` works on a signed session with fingerprint pinning.
8. `docs/overnight/PROGRESS.md` ends with a morning summary and exact commands/results.

## Backlog (priority order)

### T1 — P0: fingerprint pinning for verify

Problem: `verify` currently trusts the public key embedded in the session, so an
attacker who can rewrite the JSON can re-sign with their own key. The verifier needs
an out-of-band trust anchor.

Do:
- Add `magpie-council verify <id> --expect-fingerprint SHA256:...`.
- Add `--expect-public-key <base64>` as an alternative.
- Print a clear mismatch error and exit non-zero.
- Add tests: correct pin passes, wrong pin fails, malformed pin fails.
- Update README (EN/ZH), `--help`, and ADR signature section (show the pin command).

Acceptance: `verify --expect-fingerprint <correct>` exits 0; wrong/malformed exits 1
with a readable error; tests cover it.

### T2 — P0: stale-signature UX

Problem: after a claim decision/note changes, the signature becomes invalid, but the
dashboard only shows a subtle badge. The operator needs to know the exact recovery
command.

Do:
- When `signature_status.present && !valid`, show a short inline hint:
  `magpie-council sign <session_id>` (localized).
- Keep the invalid badge visible; do not hide it behind a tooltip only.
- Add a JS syntax check; no new dependency.

Acceptance: signed session + claim change shows the invalid badge and the re-sign
command; no console errors.

### T3 — P1: CI quality gate

Do one of these, whichever is smallest and reliable:
- Add a `govulncheck` job if the tool is available in CI; or
- Add a macOS job to the test matrix; or
- Add `staticcheck` if it does not create a large pre-existing backlog.

Do not add a job that is guaranteed red. If the tool surfaces pre-existing issues,
fix only high-severity items or record them as follow-ups. Keep CI under ~10 minutes.

Acceptance: `.github/workflows/ci.yml` validates; new job green on a local equivalent;
no unrelated test changes.

### T4 — P1: market/positioning update

Do:
- Write `docs/research/2026-12-06-market.md` with the scan below.
- Update `README.md` / `README.zh-CN.md` comparison table rows where the market
  has moved (especially `hex/claude-council`).
- Do not overclaim: we do not have a Claude Code marketplace listing or a hosted mode.

Key scan:
- karpathy/llm-council: ~27.3k★, unmaintained.
- aiwithremy/claude-skills-llm-council: ~3.5k★.
- tenfoldmarc/llm-council-skill: ~1.1k★.
- hex/claude-council: ~975★, active Nov 2026; parallel Claude agents + synthesis,
  no evidence ledger/sign-off.
- jacob-bd/the-ai-counsel: ~167★; council + persona advisors, web UI, API keys.
- spranab/brainstorm-mcp: ~74★; hosted zero-key mode, 3-bullet synthesis.
- audit-adjacent: Tzun, CertifiedData Decision Ledger, Auditant — signed decision
  records but not multi-model debate.
- X demand: @UnusExUno “Need to build a LLM council asap”; @Agent_Jace Hermes MCP
  includes llm-council + verify-results; @f0rgent article on Karpathy's council.

Acceptance: research doc exists with links/dates, comparison table is accurate,
no claim that we have a marketplace listing or hosted mode.

### T5 — P0 final gate: release 0.2.18

Only start if T1–T4 are done (or explicitly waived in `STATE.md`) and the quality gate
passes. Follow `docs/overnight/RELEASE.md`.

## Progress protocol

After each task:
1. Commit with a conventional message, push with retry.
2. Update `docs/overnight/STATE.md`: mark the task `[x]` or `BLOCKED: reason`.
3. Append to `docs/overnight/PROGRESS.md`: timestamp, commit, tests, next step.
4. Stop the worker turn. The outer loop will dispatch the next task.
5. When all tasks are done, write `ALL_DONE` in `STATE.md` and a morning summary in
   `PROGRESS.md`. Do not keep running.
