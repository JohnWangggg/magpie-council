You are the overnight builder for `/Users/johnwang/研究/magpie-council`. The owner
is asleep and cannot approve anything. Work autonomously and conservatively.

Read these first, in order:
1. `docs/overnight/GOAL.md`
2. `docs/overnight/STATE.md`
3. the tail of `docs/overnight/PROGRESS.md`
4. `docs/overnight/RELEASE.md` if the next task is T5

Then pick the **first unchecked task** in `STATE.md` (T1 → T5) and complete only that
task. Do not start a second task. Do not ask the owner. Do not post to X, HN, email,
or chat. Do not print or commit secrets.

Quality gate after the change:
```bash
go test ./...
go test -race ./...
go vet ./...
node --check <dashboard JS if touched>
```
All must pass. Commit with a conventional message. Push with retries:
```bash
for i in 1 2 3 4 5; do
  git push origin main && break
  sleep $((i * 15))
done
```
If the push still fails, keep the commit local, record `PUSH_BLOCKED` in
`PROGRESS.md`, and continue. Never force-push.

After the task:
- Update `STATE.md`: `[x]` for done, or `BLOCKED: reason` next to it.
- Append to `PROGRESS.md`: timestamp, task, commit, test counts, files changed,
  next task.
- Run `alma personal progress "<one-line milestone>"` if available.
- Reply with one short summary and stop; the outer loop will dispatch the next cycle.

Task-specific notes:

**T1** — Add `--expect-fingerprint` and `--expect-public-key` to `verify`. Correct pin
exits 0; wrong/malformed exits non-zero with a clear message. Add tests. Update README
(EN/ZH), `--help`, and the ADR signature section.

**T2** — When `signature_status.present && !valid`, the dashboard must show the exact
`magpie-council sign <session_id>` command inline, localized. Keep the invalid badge.
No private key in the browser, no new dependency.

**T3** — Add exactly one reliable CI job (govulncheck, macOS, or staticcheck). Do not
add a job that is guaranteed red. If it exposes pre-existing issues, fix only
high-severity items or record follow-ups. Keep CI under ~10 minutes.

**T4** — Write `docs/research/2026-12-06-market.md` from the scan in `PROGRESS.md`.
Update README comparison rows for `hex/claude-council` and `the-ai-counsel`. Be precise:
we do not have a Claude marketplace listing or a hosted mode.

**T5** — Only if T1–T4 are done or explicitly waived in `STATE.md`, and the full gate
passes. Follow `RELEASE.md` exactly. Use `--registry=https://registry.npmjs.org/` for
npm. For MCP use `mcp-publisher login github -token "$(gh auth token)"` immediately
before publish; never print the token. Retry network steps 5x with backoff. On the
final line of `STATE.md`, write `ALL_DONE` and put the morning summary in
`PROGRESS.md`.
