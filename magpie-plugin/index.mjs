// Native Magpie page plugin host entry for Magpie Council.
// Magpie's Bun host imports this module and invokes default.server(input, options) on load.
// It adopts an existing `magpie-council ui` daemon or spawns one on 127.0.0.1:<port>.

import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const DEFAULT_PORT = 3493;
// The daemon outlives this host, so it needs its own exit condition. A visible
// page holds an SSE stream, which counts as activity, so this only fires after the
// page is closed (or Magpie itself quits).
const DEFAULT_IDLE_TIMEOUT = "20m";
const START_TIMEOUT_MS = 12000;
const __dirname = path.dirname(fileURLToPath(import.meta.url));

let starting = null;
let service = null;
let childProc = null;
let shuttingDown = false;
let lastOptions = {};
let restartCount = 0;
let restartTimer = null;

// One line per lifecycle event, key=value, so a user can grep "event=" in
// Magpie's app log and see exactly what the daemon did without reading prose.
function logEvent(event, fields = {}) {
  const parts = [`event=${event}`];
  for (const [k, v] of Object.entries(fields)) {
    if (v === undefined || v === null || v === "") continue;
    const raw = String(v);
    parts.push(`${k}=${/\s/.test(raw) ? JSON.stringify(raw) : raw}`);
  }
  console.log(`[magpie-council] ${parts.join(" ")}`);
}

function parsePort(raw) {
  if (raw === undefined || raw === null || raw === "") return DEFAULT_PORT;
  const n = Number(raw);
  if (Number.isInteger(n) && n >= 1 && n <= 65535) return n;
  return DEFAULT_PORT;
}

function findCachedBinary(binName) {
  const cacheRoot = path.join(os.homedir(), ".cache", "magpie-council");
  if (!fs.existsSync(cacheRoot)) return null;
  try {
    const versions = fs
      .readdirSync(cacheRoot)
      .filter((v) => v.startsWith("v"))
      .sort()
      .reverse();
    const goos =
      process.platform === "darwin"
        ? "darwin"
        : process.platform === "linux"
          ? "linux"
          : process.platform === "win32"
            ? "windows"
            : "";
    const goarch =
      process.arch === "arm64" ? "arm64" : process.arch === "x64" ? "amd64" : "";
    if (!goos || !goarch) return null;
    for (const ver of versions) {
      const candidate = path.join(cacheRoot, ver, `${goos}_${goarch}`, binName);
      if (fs.existsSync(candidate)) return candidate;
    }
  } catch {}
  return null;
}

function resolveBinary(explicit) {
  const isWin = process.platform === "win32";
  const binName = isWin ? "magpie-council.exe" : "magpie-council";
  const home = os.homedir();
  const candidates = [
    explicit,
    process.env.MAGPIE_COUNCIL_BIN,
    ...(isWin
      ? []
      : [
          "/opt/homebrew/bin/magpie-council",
          "/usr/local/bin/magpie-council",
          path.join(home, "go", "bin", binName),
          path.join(home, ".local", "bin", binName),
        ]),
    path.resolve(__dirname, "../bin", binName),
    findCachedBinary(binName),
    binName,
  ].filter(Boolean);

  for (const cand of candidates) {
    if (cand === binName) return cand;
    if (fs.existsSync(cand)) return cand;
  }
  return binName;
}

// The daemon contract. A page plugin on a shared port must not adopt a stranger's
// HTTP server, and must not reject a daemon just because it predates a field.
const HEALTH_SERVICE = "magpie-council";
const HEALTH_PROTOCOLS = new Set(["council.ui/v1"]);

// probeService distinguishes four cases:
//   council  - our service, speaking a protocol we know
//   legacy   - our service from a binary old enough to omit `protocol`
//   foreign  - something else is on the port (another plugin, another app)
//   down     - nothing is listening
async function probeService(port) {
  try {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 800);
    const res = await fetch(`http://127.0.0.1:${port}/api/health`, {
      signal: controller.signal,
    });
    clearTimeout(timer);
    if (!res.ok) return { state: "foreign", detail: `HTTP ${res.status}` };
    let data;
    try {
      data = await res.json();
    } catch {
      return { state: "foreign", detail: "health is not JSON" };
    }
    if (!data || data.service !== HEALTH_SERVICE) {
      return { state: "foreign", detail: data?.service ? `service ${data.service}` : "unknown service" };
    }
    if (typeof data.protocol === "string" && data.protocol && !HEALTH_PROTOCOLS.has(data.protocol)) {
      // Same name, incompatible contract: serving it would render a page the daemon
      // does not actually support.
      return { state: "foreign", detail: `protocol ${data.protocol}` };
    }
    return { state: data.protocol ? "council" : "legacy", info: data };
  } catch {
    return { state: "down" };
  }
}

async function probePort(port) {
  const { state } = await probeService(port);
  return state === "down" ? "down" : state === "foreign" ? "occupied" : "council";
}

function describeService(info) {
  if (!info) return "";
  const bits = [];
  if (info.version) bits.push(`v${info.version}`);
  if (info.instance) bits.push(`instance ${info.instance}`);
  if (info.pid) bits.push(`pid ${info.pid}`);
  return bits.length ? ` (${bits.join(", ")})` : "";
}

async function waitForHealth(port, timeoutMs = START_TIMEOUT_MS) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if ((await probePort(port)) === "council") return true;
    await new Promise((r) => setTimeout(r, 150));
  }
  return false;
}

async function startService(options = {}) {
  const port = parsePort(options.port);
  const url = `http://127.0.0.1:${port}`;

  const probe = await probeService(port);
  if (probe.state === "council" || probe.state === "legacy") {
    if (probe.state === "legacy") {
      logEvent("adopt", { port, protocol: "missing", version: probe.info?.version, pid: probe.info?.pid });
    } else {
      logEvent("adopt", { port, version: probe.info?.version, instance: probe.info?.instance, pid: probe.info?.pid });
    }
    return { url, port, owned: false, service: probe.info };
  }
  if (probe.state === "foreign") {
    logEvent("port_foreign", { port, detail: probe.detail });
    throw new Error(
      `port ${port} is already used by another local service (${probe.detail}); ` +
        `set a different "port" via Magpie Plugin Options`
    );
  }

  const bin = resolveBinary(options.binary);
  const childEnv = { ...process.env };
  const gw = typeof options.gatewayUrl === "string" ? options.gatewayUrl.trim() : "";
  if (gw) childEnv.MAGPIE_BASE_URL = gw;

  // Accept "20m", 1200 (seconds), or 0/"0" for "never exit".
  const rawIdle = options.idleTimeout;
  let idle = DEFAULT_IDLE_TIMEOUT;
  if (rawIdle === 0 || rawIdle === "0") idle = "0";
  else if (typeof rawIdle === "number" && rawIdle > 0) idle = `${rawIdle}s`;
  else if (typeof rawIdle === "string" && rawIdle.trim()) idle = rawIdle.trim();
  // Passed via the environment, not a flag: a binary older than this plugin simply
  // ignores it, whereas an unknown flag would make the daemon refuse to start.
  childEnv.MAGPIE_COUNCIL_IDLE_TIMEOUT = idle;

  // detached: the daemon must survive this host. Magpie tears the plugin host down
  // when its page closes, and killing the child there took the UI away from every
  // other window that had adopted it. The idle timeout is what eventually ends it.
  const child = spawn(bin, ["ui", "--addr", `127.0.0.1:${port}`], {
    stdio: ["ignore", "ignore", "pipe"],
    env: childEnv,
    detached: true,
  });
  child.unref();
  childProc = child;

  // Always drain stderr so the 64KB OS pipe buffer can never deadlock the long-running UI daemon.
  if (child.stderr) {
    child.stderr.on("data", (chunk) => {
      const msg = String(chunk || "").trim();
      if (msg) console.error(`[magpie-council ui] ${msg}`);
    });
  }

  child.on("error", (err) => {
    logEvent("spawn_error", { binary: bin, error: err?.message || String(err) });
  });

  child.on("exit", (code, signal) => {
    if (childProc === child) {
      logEvent("exit", { code, signal, restart: !shuttingDown });
      childProc = null;
      service = null;
      if (!shuttingDown && restartCount < 5) {
        restartCount += 1;
        const delayMs = Math.min(1500 * restartCount, 8000);
        clearTimeout(restartTimer);
        restartTimer = setTimeout(() => {
          if (!shuttingDown) ensureStarted(lastOptions);
        }, delayMs);
      }
    }
  });

  logEvent("spawn", { port, binary: bin, idle });
  const ready = await waitForHealth(port, START_TIMEOUT_MS);
  if (ready && child.exitCode !== null) {
    // Our child lost the bind race and exited, but the winner answers health:
    // adopt it. Keeping our own dead handle would make the exit handler restart
    // a second daemon for no reason.
    if (childProc === child) childProc = null;
    return { url, port, owned: false, service: (await probeService(port)).info };
  }
  if (!ready) {
    // Two hosts can race to bind the same port; the loser sees EADDRINUSE and
    // exits. If the winner is healthy, adopt it instead of reporting a failure
    // the page would render as "not connected".
    if ((await probePort(port)) === "council") {
      logEvent("lost_bind_race", { port });
      if (childProc === child) childProc = null;
      return { url, port, owned: false, service: (await probeService(port)).info };
    }
    logEvent("start_failed", { port, binary: bin });
    try {
      child.kill("SIGTERM");
    } catch {}
    throw new Error(
      `magpie-council ui failed to start on ${url} (binary: ${bin}). Install magpie-council or set "binary" in plugin options.`
    );
  }
  restartCount = 0;
  return { url, port, owned: true };
}

function ensureStarted(options = {}) {
  lastOptions = options || lastOptions;
  if (starting) return starting;
  // A crash schedules a restart. If the page reopens first, that pending timer
  // would spawn a second daemon that then loses the bind race — two processes for
  // one page, and the loser's exit handler schedules yet another restart.
  clearTimeout(restartTimer);
  restartTimer = null;
  // Never trust the cached handle: another host may have killed the daemon, or it
  // may have hit its idle timeout. Every page open re-checks and restarts.
  starting = (async () => {
    const wantPort = parsePort(options.port);
    if (service && service.port !== wantPort) {
      // The operator changed the port option (or a different caller asked for
      // another one). Reusing the old daemon would leave the page pointing at the
      // wrong address while health checks kept succeeding.
      logEvent("port_changed", { from: service.port, to: wantPort });
      service = null;
    }
    const cached = service;
    if (cached) {
      const state = await probePort(cached.port);
      if (service === cached) {
        if (state === "council") return cached;
        logEvent("stale_handle", { port: cached.port });
        service = null;
      } else {
        // The child exited during the probe. Ignore even a healthy reply from
        // the old handle; this reopen takes over the restart queued by exit.
        clearTimeout(restartTimer);
        restartTimer = null;
      }
    }
    return startService(options);
  })()
    .then((info) => {
      service = info;
      console.log(
        `[magpie-council] listening on ${info.url}` +
          (info.owned === false ? ` (adopted${describeService(info.service)})` : "")
      );
      return info;
    })
    .catch((err) => {
      console.error("[magpie-council] could not start UI service:", err?.message || err);
      return null;
    })
    .finally(() => {
      starting = null;
    });
  return starting;
}

// shutdown releases this host's handles without touching the daemon. The daemon
// is detached and other windows may be using it; it ends on its idle timeout.
function shutdown() {
  shuttingDown = true;
  clearTimeout(restartTimer);
  try {
    childProc?.stderr?.destroy?.();
  } catch {}
}

for (const sig of ["SIGINT", "SIGTERM", "exit"]) {
  process.on(sig, shutdown);
}

// ---- Tools for Magpie's tool host -------------------------------------------
//
// Magpie turns a plugin's OpenCode-style `tool` hook into its own MCP server
// (/mcp/magpie/tools), so every agent that can reach Magpie can convene a
// council without a separate MCP configuration. The tool only talks to the same
// local daemon the page uses: no model call, no gateway credential here.

const TOOL_POLL_MS = 1500;
const TOOL_WAIT_DEFAULT_SECONDS = 480;
const TOOL_WAIT_MAX_SECONDS = 540;

function uiTokenPath() {
  const xdg = (process.env.XDG_CONFIG_HOME || "").trim();
  if (xdg) return path.join(xdg, "magpie-council", "ui-token");
  return path.join(os.homedir(), ".config", "magpie-council", "ui-token");
}

// Mirrors the daemon's own precedence: explicit env first, then the 64-hex file.
function readUiToken() {
  const fromEnv = (process.env.MAGPIE_COUNCIL_UI_TOKEN || "").trim();
  if (fromEnv) return fromEnv;
  try {
    const raw = fs.readFileSync(uiTokenPath(), "utf8").trim();
    if (raw.length === 64) return raw;
  } catch {}
  return "";
}

async function councilRequest(base, token, method, apiPath, body, signal) {
  const res = await fetch(`${base}${apiPath}`, {
    method,
    headers: {
      "Content-Type": "application/json",
      "X-Council-Token": token,
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  });
  let data = null;
  try {
    data = await res.json();
  } catch {}
  if (!res.ok) {
    throw new Error(data?.error || `Council service returned HTTP ${res.status}`);
  }
  return data;
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

// compactVerdict keeps what an agent needs to act on, and drops the transcript
// (the page has it; an agent that wants a quote can open the session report).
function compactVerdict(sess) {
  const out = { session_id: sess?.id, status: sess?.status };
  if (sess?.error) out.error = sess.error;
  const v = sess?.verdict;
  if (v) {
    out.judge_model = v.judge_model;
    out.summary = v.summary;
    if (v.consensus?.length) out.consensus = v.consensus;
    if (v.disagreements?.length) {
      out.disagreements = v.disagreements.map((d) => ({ issue: d.issue, pro: d.pro, con: d.con }));
    }
    if (v.recommendations?.length) out.recommendations = v.recommendations;
    if (v.claims?.length) {
      out.claims = v.claims.map((c) => ({
        id: c.id,
        claim: c.claim,
        decision: c.decision,
        operator_decision: c.operator_decision || undefined,
        evidence: (c.evidence || []).map((e) => ({
          seat: e.seat_label,
          round: e.round || undefined,
          quote: e.quote,
          verified: !!e.verified,
        })),
      }));
    }
    if (v.stop_reason) out.stop_reason = v.stop_reason;
  }
  if (Array.isArray(sess?.seats) && sess.seats.length) {
    out.seats = sess.seats.map((s) => s.display_name || s.model_id || s.label).filter(Boolean);
  }
  if (sess?.total_duration_ms) out.duration_ms = sess.total_duration_ms;
  if (sess?.estimated_cost_usd) out.cost_usd = sess.estimated_cost_usd;
  return out;
}

let hostOptionsReader = null;

function currentToolOptions() {
  try {
    const live = typeof hostOptionsReader === "function" ? hostOptionsReader() : null;
    if (live && typeof live === "object") {
      return { ...lastOptions, ...live };
    }
  } catch {}
  return lastOptions;
}

function buildCouncilTools() {
  return {
    debate: {
      description:
        "Convene a multi-model council on a decision or question and return its verdict. " +
        "Seats answer blind, then cross-examine anonymously; a judge synthesizes consensus, " +
        "disagreements, recommendations, and claims whose evidence quotes are checked against " +
        "each seat's actual transcript. Use it when a choice is contested, expensive to undo, " +
        "or needs a record someone else can audit — not for quick factual lookups. " +
        "The session appears live in Magpie's Council page (Plugins → Council).",
      args: {
        type: "object",
        properties: {
          topic: {
            type: "string",
            description: "The decision or question to put to the council, e.g. 'SQLite or Postgres for the session store?'",
          },
          context: {
            type: "string",
            description: "Optional background, constraints, code or evidence the seats should all see.",
          },
          host_position: {
            type: "string",
            description: "Optional pre-debate stance recorded before Round 1 and hidden from seats/judge to prevent anchoring.",
          },
          git_diff: {
            type: "string",
            description: "Optional git diff to attach directly: 'working', 'staged', 'HEAD', or a range like 'main..HEAD'.",
          },
          repo_dir: {
            type: "string",
            description: "Optional repository directory path for git_diff.",
          },
          preset: {
            type: "string",
            enum: ["architecture", "code_review", "security", "product"],
            description: "Scenario preset: architecture (default), code_review, security, or product.",
          },
          devil_advocate: {
            type: "boolean",
            description: "Assign the final seat an explicit AGAINST stance to counter polite groupthink.",
          },
          stances: {
            type: "array",
            items: { type: "string", enum: ["for", "against", "neutral"] },
            description: "Optional explicit seat stances in order (for, against, neutral).",
          },
          provider: {
            type: "string",
            description: "Optional Magpie provider id or display name (e.g. 'auto', 'anthropic', 'openai').",
          },
          seats: {
            type: "integer",
            minimum: 1,
            maximum: 8,
            description: "How many seats to convene (default: the council's configured spread).",
          },
          mode: {
            type: "string",
            enum: ["fast", "deep"],
            description: "fast uses cheaper models; deep uses the strongest models and more rounds.",
          },
          max_rounds: {
            type: "integer",
            minimum: 1,
            maximum: 8,
            description: "Maximum debate rounds (default depends on mode).",
          },
          wait: {
            type: "boolean",
            description: "Wait for the verdict (default true). Set false to return the session id immediately.",
          },
          timeout_seconds: {
            type: "integer",
            minimum: 30,
            maximum: TOOL_WAIT_MAX_SECONDS,
            description: `How long to wait for the verdict (default ${TOOL_WAIT_DEFAULT_SECONDS}s).`,
          },
        },
        required: ["topic"],
      },
      async execute(args, ctx) {
        const topic = String(args?.topic ?? "").trim();
        if (!topic) throw new Error("topic is required");
        const signal = ctx?.abort;

        const info = await ensureStarted(currentToolOptions());
        if (!info?.url) {
          throw new Error(
            "the local Council service could not be started; open the Council page in Magpie to see why"
          );
        }
        const token = readUiToken();
        if (!token) {
          throw new Error(
            "no Council UI token yet; open the Council page in Magpie once so the local service writes its token"
          );
        }

        const body = { topic };
        if (typeof args.context === "string" && args.context.trim()) body.context = args.context;
        if (typeof args.host_position === "string" && args.host_position.trim()) body.host_position = args.host_position.trim();
        if (typeof args.git_diff === "string" && args.git_diff.trim()) body.git_diff = args.git_diff.trim();
        if (typeof args.repo_dir === "string" && args.repo_dir.trim()) body.repo_dir = args.repo_dir.trim();
        if (typeof args.preset === "string" && args.preset.trim()) body.preset = args.preset.trim();
        if (args.devil_advocate === true) body.devil_advocate = true;
        if (Array.isArray(args.stances) && args.stances.length) body.stances = args.stances;
        if (typeof args.provider === "string" && args.provider.trim()) body.provider = args.provider.trim();
        if (Number.isInteger(args.seats)) body.seats = args.seats;
        if (typeof args.mode === "string" && args.mode) body.mode = args.mode;
        if (Number.isInteger(args.max_rounds)) body.max_rounds = args.max_rounds;

        const started = await councilRequest(info.url, token, "POST", "/api/debates", body, signal);
        const id = started?.session_id;
        if (!id) throw new Error("Council service did not return a session id");
        if (args.wait === false) {
          return {
            session_id: id,
            status: "running",
            note: "Running in the background; open Magpie's Council page to watch it.",
          };
        }

        const waitSeconds = Math.min(
          TOOL_WAIT_MAX_SECONDS,
          Number.isInteger(args.timeout_seconds) ? args.timeout_seconds : TOOL_WAIT_DEFAULT_SECONDS
        );
        const deadline = Date.now() + waitSeconds * 1000;
        let sess = null;
        for (;;) {
          if (signal?.aborted) throw new Error("council cancelled by the caller");
          sess = await councilRequest(
            info.url,
            token,
            "GET",
            `/api/sessions/${encodeURIComponent(id)}`,
            undefined,
            signal
          );
          if (sess?.status !== "running") break;
          if (Date.now() >= deadline) {
            return {
              session_id: id,
              status: "running",
              timed_out: true,
              note: `Still debating after ${waitSeconds}s. It keeps running; open Magpie's Council page to see the verdict, or call again with a longer timeout_seconds.`,
            };
          }
          await sleep(TOOL_POLL_MS);
        }

        const out = compactVerdict(sess);
        // The same audit an operator sees, read-only and without fetching URLs:
        // an agent quoting a claim should know whether its quote was verified.
        try {
          const report = await councilRequest(
            info.url,
            token,
            "GET",
            `/api/sessions/${encodeURIComponent(id)}/audit?use_cached_urls=1`,
            undefined,
            signal
          );
          out.audit = {
            ok: !!report?.ok,
            issues: (report?.issues || []).map((i) => ({
              code: i.code,
              severity: i.severity,
              message: i.message,
            })),
          };
        } catch {}
        out.page = "Magpie → Plugins → Council shows this session's transcript, claims and receipt.";
        return out;
      },
    },
  };
}

export const CouncilTools = async () => ({
  tool: buildCouncilTools(),
});

export default {
  id: "magpie-council",
  async server(input, options = {}) {
    if (typeof input?.magpie?.options === "function") {
      hostOptionsReader = input.magpie.options;
    }
    await ensureStarted(options);
    // Magpie's OpenCode v1 loader calls only default.server when default has
    // {id, server}, ignoring sibling named exports. Returning tool hooks here
    // ensures /mcp/magpie/tools registers the debate tool.
    return {
      tool: buildCouncilTools(),
    };
  },
  shutdown,
};
