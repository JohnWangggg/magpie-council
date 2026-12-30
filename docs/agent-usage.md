# Convene a Council From Inside an Agent Session

Most debates do not start in the Council page. They start where the work already is: a coding agent
(Claude Code, Codex, OMP, Cursor, Devin, Antigravity…) is mid-session, hits a decision worth a second
opinion, and should hand that decision to several models without losing the context it already built.

This page is the playbook for that path. The sidebar page is for watching, sharing and replaying — not
a prerequisite for starting.

## Four ways in

| Path | When | Cost of setup |
| --- | --- | --- |
| **MCP tools** `council_debate` / `council_session` / `council_audit` (recommended) | The agent can call tools. It already holds the session context, so it can summarize and launch in one call. | Register once (below) |
| **Magpie plugin tool** `<plugin short name>_debate` | The agent is already connected to Magpie (`/mcp/magpie/tools`) and you would rather not register a second MCP server. | Install the Magpie Council plugin |
| **CLI** `magpie-council run` | No MCP, scripted, or a headless/CI job. | Binary on `PATH` |
| **Sidebar page** (`Council / 议会`) | Watch SSE live, replay archived sessions, export 2x PNG share cards, resume an orphaned run. | `magpie plugin add` |

Register the MCP server once and every agent behind Magpie can convene:

```sh
magpie library mcp add council \
  /opt/homebrew/bin/magpie-council mcp \
  env=MAGPIE_BASE_URL=http://127.0.0.1:3425 \
  call-timeout=300 idle=never
```

Tools appear as `council_providers`, `council_debate`, `council_session`, `council_audit` (client-prefixed in some
harnesses, e.g. `mcp__council__council_debate`).

## Mid-session playbook

1. **Decide whether it is worth a meeting.** A council helps when the decision is judgement-heavy and
   contested: a design fork, a suspicious bug with several plausible causes, a security review, a
   roadmap trade-off. It does not help for lookups, single-file edits, or anything the agent can verify
   locally. One meeting costs several model calls — spend it where a wrong call is expensive.
2. **Let the agent write the brief, not the user.** The agent already read the code. Ask it to compress
   what it found into `context` (facts it verified, not guesses), and to point at exact source with
   `context_files` absolute paths plus line ranges. Never send the council in blind: a debate over a
   wrong premise returns confident nonsense.
3. **Pick the preset from the question type**, not from taste: `code_review` for "why does this break /
   what should I optimize", `security` for threat modelling, `architecture` for structure and roadmap,
   `product` for scope and prioritization. `fast` for a decision inside one work session, `deep` for
   irreversible ones.
4. **Launch, then keep working.** Pass `async: true` whenever the run is `deep` or has 4+ seats; the call
   returns a `session_id` immediately instead of blocking the tool call. Poll with
   `council_session(session_id)` — status, live round, then the verdict.
5. **Gate the verdict before handing it off.** Call `council_audit(session_id, require_signature=true, require_sign_off=true, require_evidence=true, expect_fingerprint="SHA256:...")` when the decision is going into a PR, release, or compliance record. Its `ok` field and non-zero CLI exit make it usable as CI. If the verdict travels as an artifact, run `magpie-council audit --session-file session.json` instead of relying on the local data directory.
6. **Land the verdict in the session.** Summarize consensus, unresolved disagreements and action items in
   the conversation; link the persisted `report.html`; continue the same seats with `follow_up` when a
   disagreement matters. The archive is then browsable from the sidebar page.

### Prompt to paste into a running session

```text
We just hit <decision/finding>. Convene a magpie-council debate before we commit to it.

- Topic: <one sentence decision to make>
- Preset: code_review | security | architecture | product
- Mode: fast (default) | deep
- Seats: 3 (default)
- Provider: auto
- Context: summarize what you verified in this session — current design/behavior, the failure or
  risk, what you already tried, constraints (versions, compatibility, no-new-deps), and the exact
  question to decide. Do not paste the whole repo.
- Context files: absolute paths with line ranges for the 1-3 files that carry the decision.

Then poll until completed, and report: seating, consensus, disagreements, action items, report path.
```

The same request in Chinese: see [agent-usage.zh-CN.md](agent-usage.zh-CN.md).

### What "good context" looks like

- **Verified state**, not intentions: what the code does now, with file paths.
- **The decision itself**, phrased so two reasonable engineers could disagree.
- **Constraints that can veto an answer**: language version, platform, no new dependencies, latency or
  cost budget, backwards compatibility.
- **Evidence already collected**: failing command, stack trace, benchmark number, the two candidate
  designs.
- **What the council must not do**: rewrite the module, propose migrations, ignore the deadline.

`context_files` accepts `path/to/file.go:100-350` ranges and is budgeted across files; when
`MAGPIE_COUNCIL_ALLOWED_ROOTS` is set, only those roots are readable, so relative paths from the agent's
cwd will not resolve — always pass absolute paths.

## CLI equivalents

```bash
# One-shot, with a written brief and exact source ranges
magpie-council run -p auto -m fast --preset code_review \
  --context "Deciding between X and Y because Z; constraints: …" \
  --context-file "/abs/src/engine.go:120-260,/abs/src/server.go" \
  "Which change is safer, and what would break it?"

# Machine-readable: full session JSON (id, rounds, verdict, report path)
magpie-council run -json "…" > session.json

# Continue the same seats with a new constraint
magpie-council run --session <session_id> --follow-up "New constraint: no CGO; revisit Disagreement #1"

# Inspect afterwards
magpie-council session --list
magpie-council session <session_id> --transcript --round 2
magpie-council session <session_id> --report
```

`run` streams progress to stderr and prints the localized verdict to stdout.

## Parameters that matter

| Parameter | Guidance |
| --- | --- |
| `provider` | `auto` for cross-provider heterogeneity; a provider ID/display name for intra-family comparison. Unsure of the name? Call `council_providers` first — never invent model names. |
| `mode` | `fast` defaults to a 3-round cap; `deep` defaults to 5 with larger context and output budgets. Configure `max_rounds` from 1 to 8. |
| `preset` | `architecture` / `code_review` / `security` / `product` — chooses personas, not prose style. |
| `seats` / `all_models` | 3 seats by default; `all_models: true` fans out to every healthy model (≤12) under the provider. |
| `async` | Recommended for `deep` or ≥4 seats; returns `session_id` instead of holding the call. |
| `cost_preference` | `balanced`, `subscription_first`, `cheapest`, `quality`. |
| `max_context_runes` | Override the auto budget when you know how much source matters. |

## Failure modes to avoid

- **Blind debate**: topic without verified context — the most common way to waste a meeting.
- **Repo dump**: pasting whole directories pushes every seat to skim; use 1-3 ranged files plus a brief.
- **Wrong preset**: `architecture` on a rate-limit bug yields roadmap advice, not the bug.
- **Blocking a session**: a `deep` synchronous call parks the agent for minutes; use `async`.
- **Ignoring disagreement**: the verdict lists unresolved splits; they are the reason to run
  `follow_up` rather than accept the majority.
