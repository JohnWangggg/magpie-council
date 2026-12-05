# Morning check — 2026-12-06

Open this first. It tells you where the overnight run stands and what to do next.

## What is running

A background loop (`scripts/overnight-loop.sh`) dispatches one Alma personal-agent
run at a time, waits for it, retries failed/timed-out runs, and stops when:

- `docs/overnight/STATE.md` contains `ALL_DONE`, or
- the clock reaches 08:00 Asia/Shanghai, or
- 10 cycles have run.

The Mac is kept awake by `caffeinate -dimsu -t 27000` for the run. Closing the lid
can still suspend it; if the loop is dead, see “Resume” below.

## Read in this order

1. `docs/overnight/STATE.md` — checkboxes, `BLOCKED` notes, `ALL_DONE`.
2. `docs/overnight/PROGRESS.md` — audit, market scan, bug/optimization list, worker log.
3. `docs/overnight/loop.log` — dispatch/retry/timeout trace.
4. `docs/overnight/GOAL.md` — the exact goal and acceptance criteria.
5. `docs/overnight/RELEASE.md` — release runbook used by T5.

## Quick status commands

```bash
cd /Users/johnwang/研究/magpie-council
git log --oneline -12
git status --short
alma personal runs -n 10
tail -40 docs/overnight/loop.log
cat docs/overnight/STATE.md
```

Release verification (if T5 ran):

```bash
gh release view v0.2.18 --json isDraft,assets --jq '{isDraft, assets:[.assets[].name]}'
npm view magpie-council version --registry=https://registry.npmjs.org/
npm view magpie-council-plugin version --registry=https://registry.npmjs.org/
curl -s -m 15 "https://registry.modelcontextprotocol.io/v0/servers?search=io.github.JohnWangggg/magpie-council" | python3 -c 'import json,sys; d=json.load(sys.stdin); print([(s.get("server",{}).get("version"), s.get("_meta",{}).get("io.modelcontextprotocol.registry/official",{}).get("status")) for s in d.get("servers",[])])'
npx -y --registry=https://registry.npmjs.org/ magpie-council@0.2.18 version
```

## Resume / stop

```bash
# stop everything
pkill -f overnight-loop.sh
alma personal stop --all

# resume from STATE.md (same retry policy)
cd /Users/johnwang/研究/magpie-council
nohup caffeinate -dimsu -t 27000 bash scripts/overnight-loop.sh > /tmp/overnight-boot.log 2>&1 &
```

## Expected outcome

- T1–T4 done and committed; T5 release either shipped or clearly `BLOCKED`.
- `PROGRESS.md` ends with a `MORNING SUMMARY` section: commits, test counts, release
  URLs, npm/MCP status, and anything that needs a human decision.
- If `ALL_DONE` is absent, read the last worker summary and continue from the first
  unchecked task. No need to redo completed tasks.

## Known follow-ups (not blockers)

- Per-operator signing keys / authenticated approval identity.
- `council_verify` MCP tool or CI signature health check.
- GitHub Action PR comment; needs a reachable Magpie gateway design.
- URL evidence fetching (security-sensitive).
- X/HN launch: X draft was closed unpublished; HN requires a logged-in browser.
