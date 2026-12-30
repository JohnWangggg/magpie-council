# Changelog

All notable changes to Magpie Council are recorded here. Versions follow SemVer.

## [0.2.31] — 2026-12-30

### Added

- **Double-blind pre-debate stance (`host_position` / `--prior`).** Record your own initial position before Round 1 across CLI, MCP, WebUI Quick Run, and Magpie's `_debate` tool. It is never injected into seat or judge prompts (preventing anchoring in either direction), is covered by Ed25519 session signing, and renders beside the verdict in the dashboard, `transcript.md`, and ADR exports.
- **Reason required when overriding the judge (`override_missing_reason` / `--require-override-reason`).** The dashboard prompts for a brief rationale before saving a human decision that differs from the judge's recommendation (while agreeing with the judge stays one-click). `audit` flags unexplained overrides as warnings by default and fails the gate under `--require-override-reason` / `require_override_reason: true`.
- **Direct `git diff` review (`--git-diff` / `git_diff` + `repo_dir`).** Attach `working`, `staged`, `HEAD`, or a validated revision range (`main..HEAD`, `HEAD~1..HEAD`) directly into a council run with strict flag-injection validation, bounded output, and automatic model-window context trimming.
- **Explicit seat stances & Devil's Advocate (`--devil-advocate`, `--stances for,against,neutral`).** Force structured opposition instead of polite groupthink; assigned stances inject explicit prompt directives and appear in the roster and meeting minutes.
- **Majority quorum enforcement (`quorum_not_met` / `--require-quorum`).** Multi-seat debates can no longer claim `converged` when active seats fall below majority quorum (`max(2, ceil(N/2))`), and `audit` reports `quorum_not_met` (hard gate under `--require-quorum` / `require_quorum: true`).

## [0.2.30] — 2026-12-30

### Fixed

- **Plugin tool now actually registers in Magpie's `/mcp/magpie/tools`.** Magpie's OpenCode v1 plugin loader invokes only `default.server()` when `default` is an object with `id` or `server`, ignoring sibling named exports like `CouncilTools`. `default.server()` now returns `{ tool: { debate } }` directly and reads live host options via `input.magpie.options()`.
- **Weekly archive audit workflow on empty runners.** Scheduled `Council archive audit` runs now report `SKIPPED` when a hosted runner has no archive sessions instead of failing red, while manual `workflow_dispatch` runs with zero sessions continue to fail.

### Added

- **Magpie read-only bridge integration (`providers:list`, `usage:summary`).** The dashboard reconnects to the Magpie host bridge over `postMessage` when embedded: live theme/language sync, provider display-name merging & fallback, live provider/agent menu actions without reload, and a quiet **Magpie today** gateway spend strip alongside Council session spend in the rail footer.
- **Provider editor card (`panels` slot `provider`).** A sandbox-safe (`connect-src 'none'`) Magpie panel inside each provider's editor shows that provider's 7-day active models, call count, spend, and a copyable CLI launch command.
- **Agent menu action (`debate-agent`).** Right-clicking any agent in Magpie can now convene a council pre-filled with that agent's context.
- **First-class scenario preset cards in Quick Run** (`Architecture`, `Code Review`, `Security Audit`, `Product Decision`) with scenario-tailored topic and context placeholders, plus `preset` and `provider` arguments on the `_debate` plugin tool.

## [0.2.29] — 2026-12-30

### Added

- **A Magpie tool so any connected agent can convene a council.** The plugin now
  exports an OpenCode-style tool hook, which Magpie serves on its own tool
  endpoint (`/mcp/magpie/tools`). An agent that can already reach Magpie gets
  `<plugin short name>_debate` without registering a second MCP server: it starts
  or adopts the local council service, launches the debate through the same
  token-guarded API the page uses, polls to the verdict, and returns the judge's
  summary, consensus, disagreements, recommendations, claims with per-quote
  verification, seats, cost, and the audit result (`audit.ok`, `audit.issues`).
  `wait: false` (or running past `timeout_seconds`) returns the `session_id` and
  leaves the debate running in the Council page.

### Changed

- **Discoverable in Magpie's plugin search.** Added `opencode`, `opencode-plugin`
  and `mcp` to the plugin keywords, which is what the Plugins search looks for.
- The plugin README and the agent-usage docs now point at the
  `magpie://plugin?name=magpie-council-plugin` install link and list the tool as a
  fourth way to convene a council.

## [0.2.28] — 2026-12-11

### Fixed

- **A failed session-list request looked like an empty archive.** The dashboard now
  says the load failed and offers a retry, keeps the last good rows when a
  background refresh fails (with a stale notice), and only shows the empty state
  after a confirmed empty response.
- **A selected session could silently change under the reader.** When the open
  session dropped out of the recent list, the detail view kept a verdict the rail
  no longer showed; when the list was empty it jumped away. A session is now
  rechecked and only replaced when its detail returns `404 session_not_found`.
  An unreadable session file is `500`, not "not found".
- **"Copied" was shown even when copying failed.** Feedback now reflects the real
  clipboard result, and the text stays available for manual copying.
- **`bundle verify --json` exited successfully while printing `ok: false`**, so a
  script reading the status accepted a bundle that had failed its checks. It now
  returns the verification error; the JSON and success path are unchanged.
- **The plugin failed a crash-then-reopen once.** If the daemon exited while the
  plugin was probing it, the cached handle was cleared mid-probe and the reopen
  failed until the 1.5s restart timer fired. The probe result is now checked against
  the current handle and the queued restart is taken over by the reopen itself.
- **A saved `running` session with no runner was indistinguishable from a live
  one.** The dashboard labels live (lock held), interrupted (unlocked and older
  than 15s), and unconfirmed (fresh or undated); `doctor` counts `runner_active`
  and `interrupted` separately from orphan directories, still read-only.

### Changed

- **Audit is the primary action.** Share image, copy verdict, ADR export, and the
  standalone report move into one keyboard-operable **More** menu, so the
  verification path is not one of seven equal buttons.
- The quick start starts from `npx -y magpie-council mcp-config --npx` when no CLI
  is installed, and the intro states what the product does: one-seat consultation
  is allowed, a seat is a role rather than necessarily a distinct model, round
  caps are defaults (1–8), and cancellation is its own state.

## [0.2.27] — 2026-12-11

### Fixed

- **A one-seat run still claimed consensus and disagreement.** With a single model
  there is no second seat to agree or disagree with, so "核心共识 / 未解决分歧" (and
  the invented pro-vs-con pairs behind them) described a debate that never happened.
  The judge prompt now asks for conclusions and an empty disagreement list, the
  engine drops any disagreement a model invents anyway, and the dashboard, ADR, and
  report label a one-seat run as a single-model consultation with no peer review.
- **Switching sessions kept the previous scroll offset**, so opening a session left
  the reader in the middle of an unrelated verdict. Restoring the offset is now
  limited to live re-renders of the same session.
- **The live receipt rendered a running debate as a failed audit.** It took its
  status from the audit report (which says "running") instead of the session, so an
  in-progress session showed `no_verdict` / `session_not_completed` errors and
  "audit failed" instead of the in-progress banner.

### Changed

- Transport errors in the dashboard lead with what to do ("a model call timed out,
  try a faster model or raise --fast-timeout") and keep the raw message below it.
- README opens with four headline claims and collapses the other twelve, instead of
  sixteen bullets at equal weight.

## [0.2.26] — 2026-12-11

### Fixed

- **Audit trusted the stored `verified` flag.** `AuditSession` counted evidence as
  verified whenever `session.json` said so, without re-reading the transcript. A
  session edited to flip `verified: true` on a fabricated quote passed every gate
  that reads the flag. The auditor now re-derives the match from the seat's
  statements and only counts a quote that is actually there; a rewritten transcript
  un-verifies the claim too.
- Test fixtures now carry the transcript their evidence claims to have been checked
  against, so the suite describes consistent sessions.

## [0.2.25] — 2026-12-11

### Added

- **`magpie-council doctor`**: a read-only diagnosis for "the page says it cannot
  reach the daemon". It reports session counts by status, orphaned directories,
  trash size, the daemon's version/protocol/pid/instance and idle timeout, the token
  file (including a 0600 permission warning), the config path, and the gateway URL.
  `--json` is available for pasting into an issue; it never starts, stops, or
  rewrites anything.
- Compatibility is tested rather than assumed: a 0.2.21-era bundle (no policy
  digest, no manifest signature) still verifies, and a daemon whose health has no
  `protocol` field is still adopted.

### Fixed

- `doctor` no longer creates the sessions directory: it only opens the store when
  the path already exists, so running it on a clean machine leaves nothing behind.
- Concurrent event streams are capped (64 by default, 429 with `Retry-After` past
  that). Each stream holds a goroutine and a store poll; a browser reconnect loop
  could otherwise pile them up until the daemon ran out of memory.

## [0.2.24] — 2026-12-10

### Added

- **State/operation matrix tests**: delete (locked vs crashed-running, completed,
  failed, cancelled), audit (completed vs cancelled vs running), so the rule "a live
  run cannot be deleted" and "an unfinished run is not auditable" cannot regress
  silently.
- **Daemon lifecycle is greppable**: the plugin logs one `event=<name>` line per
  transition (`spawn`, `adopt`, `port_foreign`, `lost_bind_race`, `exit`,
  `stale_handle`, `start_failed`), and the daemon logs `event=listen` /
  `event=idle_exit`. `/api/health` also reports `idle_timeout`, so a page that
  reached a daemon can explain when it will disappear.
- The plugin re-reads the requested port: changing the `port` option no longer
  keeps serving the old daemon while health checks pass.
- Soak test: five crash/open cycles on one port must cost exactly one respawn each
  and leave exactly one listener.
- **`cancelled` is its own terminal state.** A run the operator stops used to be
  recorded as `failed`, so audits, receipts, and the archive badge accused a
  deliberate stop of being a broken debate. Cancelled sessions are skipped by
  `audit --all` and the archive overlay, shown as "已取消" on the receipt with no
  failure list, accepted by `prune --status cancelled`, and refused by `bundle`
  unless `--allow-incomplete`.
- `Server.Close` bounds its wait at 10s so a gateway call that ignores its context
  cannot block daemon shutdown.
- **One version input**: `node scripts/version.mjs --check|--set` covers the CLI
  constant, `server.json`, both package manifests, the Claude plugin, README badges,
  and the CHANGELOG header. CI fails on drift, and the release workflow refuses a
  tag that disagrees with the source version or carries a `-dev` suffix.
- `npm --prefix magpie-plugin test` is the plugin's test entry, used by CI.
- **Bundle policy digest**: `bundle --policy` records `policy_sha256` over the
  normalized policy, and `bundle verify` recomputes it. An unsigned bundle whose
  recorded gates were edited now fails instead of silently proving weaker ones, and
  `--expect-policy` accepts a policy written with different key order or explicit
  false values.
- **Bundle reader hardening**: duplicate zip entries, backslash traversal, and
  entries or archives past a size limit are rejected. A truncated read is reported
  as oversize instead of hashing a prefix.
- `bundle --allow-incomplete` prints a warning that the verdict may change.
- **`/api/health` now carries a contract**: `protocol` (`council.ui/v1`), `instance`,
  `pid`, `started_at`, and `address`. A plugin host on a shared port can tell our
  daemon from a stranger's HTTP server, and a page that reached the wrong port is
  diagnosable from the response alone.
- The page plugin adopts a daemon only when `service` matches and the protocol is
  known (a missing `protocol` is accepted for older binaries); a foreign service or
  an unknown protocol is reported instead of adopted.
- Plugin tests cover foreign service, incompatible protocol, matching protocol, and
  legacy daemon adoption.
- Cross-process tests for orphan cleanup: a second process holds the run lock while
  the parent scans and prunes, then is killed to prove the directory becomes
  collectable. Stale locks left by a clean exit are covered too.
- A scoped share token is rejected by the write API and by header auth.

## [0.2.23] — 2026-12-10

### Fixed

- A pending crash-restart timer could spawn a second daemon when the page reopened
  first; an explicit open now cancels it.

- **The Magpie page sometimes said "暂未连上 127.0.0.1:3493"** even though a council
  daemon was serving. Two plugin hosts could race for the port; the loser treated
  `EADDRINUSE` as "failed to start" and the page rendered the connection error. It
  now adopts the winner.
- **Closing a Magpie window killed the daemon other windows were using.** The child
  was spawned attached and killed on host shutdown. It is now detached and
  independent, and every page open re-checks the cached handle, so a dead daemon is
  restarted instead of silently reused.
- The Chinese README documented the page plugin's port as `3497`; the manifest uses
  `3493`.

### Added

- `ui --idle-timeout` (default `0`): exit after this long with no request and no open
  stream. The plugin passes `20m` through `MAGPIE_COUNCIL_IDLE_TIMEOUT` so a daemon
  it leaves behind cleans itself up, while an open page (SSE) keeps it alive. The
  variable form means an older binary ignores it instead of refusing to start.
- Plugin host lifecycle tests (`node --test magpie-plugin/index.test.mjs`) in CI.

## [0.2.22] — 2026-12-06

### Added

- **`prune` by status** — `magpie-council prune --status failed [--older-than 48h]`
  previews matches and only deletes with `--force`; running sessions are refused
  unless `--include-running` is passed explicitly.
- **`prune --orphans`** — lists and removes session directories a crashed run left
  behind (no `session.json`). It refuses anything younger than `--older-than`
  (default 1h) and anything whose run lock is still held, so a live run is never
  deleted.
- **Recoverable deletion** — `Delete` moves a session into `.trash/<id>-<timestamp>`
  instead of erasing it, so a mistaken "clear completed" can be undone.
  `magpie-council trash` lists entries, `--restore latest` brings one back, and
  `--purge`/`--empty` (both requiring `--force`) remove them permanently.

### Changed

- `audit --all` skips running sessions: a live debate has no verdict yet, so it is
  not a failed audit. The skip count is printed; `--include-running` opts in.

### Security

- Shareable pages (receipt, report, event stream) no longer put the API token in
  the URL. The dashboard now opens a 30-minute token scoped to one action and one
  session, refreshed on click, so forwarding a link cannot be replayed to start
  debates or read another session. Old `?token=` links keep working.

### Fixed

- `require_url_sources` downgraded to a warning when nothing had been fetched, so
  the dashboard could pass a session the CLI would fail.
- `bundle --policy` ignored the policy's `url_hosts`, timeouts, and URL caps; it now
  applies them (with `--allow-url-hosts` as an explicit override).
- Deleting while a session was running could move a live run's directory; store
  mutations now share one lock, and a prune that loses the race skips that session
  instead of aborting mid-way.
- `RemoveOrphan` re-checks the age floor at removal time, so a directory created
  after the scan is not swept away.
- A policy file containing `null`, or a valid object followed by junk, was accepted
  (the former silently disabled every gate). Both are now parse errors, and a file
  that enables no gates prints a warning.
- Deleting a session that is still running is refused: the server was willing to
  move a live run's directory out from under it.
- `bundle` sealed a running debate by default; it now refuses unless
  `--allow-incomplete` is given.
- `bundle --policy` with `require_url_sources` did not fetch the URLs, so the sealed
  audit failed every citation; it now fetches when the policy requires it.
- A negative `--older-than` put the cutoff in the future and would mark every
  session as old; it is now rejected.
- Receipts said "audit failed" for a debate that is still running; the page now
  shows an in-progress banner, and the dashboard only offers 收据 once a verdict exists.
- An empty batch printed "PASS"; it now says nothing was audited (gate mode already
  failed, so the banner contradicted the exit code).
- `trash --empty --restore latest` silently emptied the whole trash. Destructive
  actions are now mutually exclusive and require `--force`.
- `audit --all` silently ignored `--session-file` and stray positional ids; both
  are rejected as contradictory.
- `<command> --help` exited 1, so a script that checks the status saw help as a
  failure. It now exits 0.

## [0.2.21] — 2026-12-06

### Added

- `diff` now reports a **trust section**: signature state (unsigned → valid, or an
  invalid reason), approval counts, newly added operators, and rubric coverage.
  Two verdicts can read identically while only one is signed and approved, which is
  exactly what a reviewer needs to see.
- Archive health shows a **trend** against the previous scan: how many failures are
  new, how many were fixed, or "same as last check".

- **Team audit policy file** — `audit --policy policy.json` reads the gates from a
  reviewed, versioned file instead of CI flags. Unknown fields are rejected so a
  typo cannot silently weaken the gate; explicit flags override the file;
  `--write-policy` records the gates a run actually applied.
  See `docs/ci/audit-policy.example.json`.

- **Remedies everywhere** — the dashboard audit panel and the `council_audit` MCP
  tool now carry the same per-code advice as `--explain`; pass `explain: false` to
  suppress it.
- **Receipt link in the dashboard** — `GET /api/sessions/{id}/receipt` renders the
  same page straight from the store, labelled as live (not hash-verified).
- **Standalone HTML receipts** — `bundle verify --html receipt.html` writes a
  single self-contained page (verdict, trust state, findings, fixes, policy, file
  hashes). No scripts, no external resources, dark/light aware; it is only written
  when the bundle verifies.
- **`--policy -`** reads a policy from stdin, so CI can synthesize one per job
  without leaving a weaker file on disk.
- **`audit --explain`** appends a "how to fix" section, one line per distinct error
  code, so a failing gate ends with the command that clears it.
- **Receipts record their policy** — `bundle --policy` seals the gates it was judged
  under, and `bundle verify --expect-policy` fails if the receipt was sealed under
  different rules.

- **Dashboard uses the team policy** — `ui --policy <file>` applies the same gates
  as `audit`/CI; the overlay shows the path and enabled gates, and states plainly
  when it is on built-in defaults.

### Fixed

- A gate over an **empty archive** exited 0, so a mis-pointed `--data-dir` produced a
  green CI check. `--all` with any requirement now fails when zero sessions were
  audited; advisory runs stay quiet.
- A `--policy` file pin was dropped whenever the caller also passed
  `--expect-operator`; pins now merge per operator, with the flag winning only for
  the operator it names.
- The URL quote floor was 12 runes for every script, which rejected ordinary
  Chinese citations. CJK now uses an 8-rune floor.
- `--policy -` on an interactive terminal hung waiting for input; it now explains
  that it expects a pipe.
- The audit-policy API returned an empty body because `debate.AuditPolicy` carries
  function fields that `json.Marshal` rejects; it now returns a JSON-safe
  projection (the dashboard would otherwise always claim no policy was set).
- URL quote matching required only a 4-character substring, so `test` verified
  against a page saying `latest`. It now needs a 12-rune phrase with ASCII word
  boundaries, CJK-safe matching, and typographic quote/dash folding.
- URL checks now have an overall wall-clock budget (`Options.TotalTimeout`, 60s in
  the MCP path) instead of up to 20 × 10s.
- `--check-urls` / `--require-url-sources` were accepted under `--all` and silently
  ignored; they now run per session.
- `/api/audit/archive` treats `limit=0` as "all" (matching the CLI) and rejects
  negative values.
- CI actions upgraded to Node 24 (`checkout@v7`, `setup-go@v7`, `setup-node@v7`,
  `download-artifact@v8`, `goreleaser-action@v7`), and the manifest job no longer
  pins an EOL Node 20.

## [0.2.20] — 2026-12-06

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
