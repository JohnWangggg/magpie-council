#!/bin/bash
# Overnight worker loop: dispatch one Alma personal-agent run per cycle, wait,
# retry on failures, and stop when STATE.md says ALL_DONE or the clock reaches 08:00.
set -u

REPO="/Users/johnwang/研究/magpie-council"
ALMA="/Users/johnwang/.local/bin/alma"
cd "$REPO" || exit 1

STATE="$REPO/docs/overnight/STATE.md"
PROMPT_FILE="$REPO/docs/overnight/WORKER_PROMPT.md"
LOG="$REPO/docs/overnight/loop.log"
MAX_CYCLES="${MAX_CYCLES:-10}"
MAX_ATTEMPTS=3
RUN_TIMEOUT=2700   # 45 min per worker
POLL=20

mkdir -p "$(dirname "$LOG")"
log() { printf '[%s] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" | tee -a "$LOG"; }

log "loop start pid=$$ cycles=$MAX_CYCLES repo=$REPO"

for cycle in $(seq 1 "$MAX_CYCLES"); do
  if grep -q 'ALL_DONE' "$STATE" 2>/dev/null; then
    log "ALL_DONE found; stopping"
    break
  fi
  if [ "$(date +%H)" -ge 8 ]; then
    log "08:00 reached; stopping before cycle $cycle"
    break
  fi

  PROMPT="$(cat "$PROMPT_FILE")"
  run_id=""
  for attempt in $(seq 1 "$MAX_ATTEMPTS"); do
    log "cycle=$cycle attempt=$attempt dispatch"
    out="$("$ALMA" personal dispatch --title "overnight-c${cycle}-a${attempt}" "$PROMPT" 2>&1)"
    log "dispatch: $(printf '%s' "$out" | tr '\n' ' ' | cut -c1-240)"
    run_id="$(printf '%s' "$out" | sed -n 's/.*(run \([a-f0-9][a-f0-9]*\)).*/\1/p' | head -1)"
    if [ -n "$run_id" ]; then
      break
    fi
    sleep $((attempt * 15))
  done

  if [ -z "$run_id" ]; then
    log "cycle=$cycle dispatch failed after $MAX_ATTEMPTS attempts; backing off"
    sleep 60
    continue
  fi

  log "cycle=$cycle run=$run_id waiting (timeout ${RUN_TIMEOUT}s)"
  started=$SECONDS
  status=""
  while [ $((SECONDS - started)) -lt "$RUN_TIMEOUT" ]; do
    json="$("$ALMA" personal run "$run_id" 2>/dev/null || true)"
    status="$(printf '%s' "$json" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("status",""))' 2>/dev/null || true)"
    case "$status" in
      done)
        summary="$(printf '%s' "$json" | python3 -c 'import json,sys; print((json.load(sys.stdin).get("summary") or "").replace("\n"," ")[:500])' 2>/dev/null || true)"
        log "cycle=$cycle run=$run_id done: $summary"
        break
        ;;
      failed|cancelled)
        log "cycle=$cycle run=$run_id status=$status"
        break
        ;;
    esac
    sleep "$POLL"
  done

  if [ "$status" != "done" ]; then
    log "cycle=$cycle run=$run_id did not complete (status=${status:-timeout}); stopping it"
    "$ALMA" personal stop "$run_id" >/dev/null 2>&1 || true
    # Give a failed/timeout cycle one more dispatch before moving on.
    sleep 30
  fi

  log "cycle=$cycle finished; next check in 20s"
  sleep 20
done

log "loop end"
