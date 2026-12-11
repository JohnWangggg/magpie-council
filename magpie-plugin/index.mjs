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

export default {
  id: "magpie-council",
  async server(_input, options = {}) {
    await ensureStarted(options);
    return {};
  },
  shutdown,
};
