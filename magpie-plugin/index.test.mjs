// Tests for the part of the plugin that actually broke in the field: the daemon
// lifecycle. Magpie tears the plugin host down whenever a page closes, so the
// plugin must adopt a healthy daemon, survive one dying, and never fight another
// host for the port.
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import { EventEmitter, once } from "node:events";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { execFileSync } from "node:child_process";

const here = path.dirname(fileURLToPath(import.meta.url));
const work = fs.mkdtempSync(path.join(here, ".council-plugin-test-"));
const bin = path.join(work, "fake-council.cjs");
const startsFile = path.join(work, "starts");
const pidFile = path.join(work, "pids");
// A free ephemeral port: a leftover daemon from an aborted run must not be able to
// make the next run fail on "already healthy".
const freePort = async () => {
  const srv = net.createServer();
  await new Promise((resolve) => srv.listen(0, "127.0.0.1", resolve));
  const chosen = srv.address().port;
  await new Promise((resolve) => srv.close(resolve));
  return chosen;
};
const port = await freePort();

fs.copyFileSync(path.join(here, "fixtures", "fake-council.cjs"), bin);
fs.chmodSync(bin, 0o755);

process.env.FAKE_STARTS_FILE = startsFile;
process.env.FAKE_PID_FILE = pidFile;

const starts = () =>
  fs.existsSync(startsFile)
    ? fs.readFileSync(startsFile, "utf8").trim().split("\n").filter(Boolean).length
    : 0;

const pids = () =>
  fs.existsSync(pidFile)
    ? fs.readFileSync(pidFile, "utf8").trim().split("\n").filter(Boolean).map(Number)
    : [];

const healthOn = async (p = port) => {
  try {
    const res = await fetch(`http://127.0.0.1:${p}/api/health`);
    const body = await res.json();
    return body.service === "magpie-council";
  } catch {
    return false;
  }
};
const health = () => healthOn(port);
const waitDown = async (p) => {
  for (let i = 0; i < 50 && (await healthOn(p)); i++) {
    await new Promise((r) => setTimeout(r, 100));
  }
};
const alive = (pid) => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};
const lastPid = () => pids().at(-1);

const killAll = (signal = "SIGTERM") => {
  for (const pid of pids()) {
    try {
      process.kill(pid, signal);
    } catch {}
  }
};

test.after(() => {
  plugin.default.shutdown();
  killAll();
  fs.rmSync(work, { recursive: true, force: true });
});

// Imported after the environment is set up: the module reads nothing at import
// time, but keeping the order obvious avoids surprises.
const plugin = await import("./index.mjs");

test("first open starts a daemon", async () => {
  assert.equal(await health(), false);
  await plugin.default.server({}, { port, binary: bin });
  assert.equal(await health(), true);
  assert.equal(starts(), 1);
});

test("reopening adopts the running daemon", async () => {
  const p = await freePort();
  await plugin.default.server({}, { port: p, binary: bin });
  const started = starts();
  await plugin.default.server({}, { port: p, binary: bin });
  assert.equal(await healthOn(p), true);
  assert.equal(starts(), started, "a second daemon was spawned for an already healthy port");
});

for (const staleReply of ["down", "healthy"]) {
  test(`reopen recovers when the child exits during a ${staleReply} probe`, async (t) => {
    const p = await freePort();
    const options = { port: p, binary: bin };
    const url = `http://127.0.0.1:${p}/api/health`;
    await plugin.default.server({}, options);
    const started = starts();
    const pid = lastPid();
    const realFetch = globalThis.fetch;
    const oldHealth = await (await realFetch(url)).text();

    // Synchronize with the host observing the real child exit, not just with
    // the socket closing. Observe timer cancellation without sleeping for it.
    const events = new EventEmitter();
    const log = console.log;
    t.mock.method(console, "log", (message, ...args) => {
      log(message, ...args);
      if (message.startsWith("[magpie-council] event=exit ")) events.emit("exit");
    });
    const restartTimers = [];
    const schedule = globalThis.setTimeout;
    t.mock.method(globalThis, "setTimeout", (callback, delay, ...args) => {
      const timer = schedule(callback, delay, ...args);
      if (delay === 1500) restartTimers.push(timer);
      return timer;
    });
    const cancel = t.mock.method(globalThis, "clearTimeout");

    let releaseProbe;
    const heldProbe = new Promise((resolve) => { releaseProbe = resolve; });
    t.mock.method(globalThis, "fetch", async (input, init) => {
      if (input !== url) return realFetch(input, init);
      events.emit("probing");
      await heldProbe;
      if (staleReply === "down") throw new Error("synthetic connection failure");
      return new Response(oldHealth);
    }, { times: 1 });

    const probing = once(events, "probing", { signal: AbortSignal.timeout(3000) });
    const reopened = plugin.default.server({}, options);
    try {
      await probing;
      const exited = once(events, "exit", { signal: AbortSignal.timeout(3000) });
      process.kill(pid, "SIGKILL");
      await exited;
      assert.equal(restartTimers.length, 1, "the exit armed a restart while reopen was probing");
    } finally {
      releaseProbe();
      await reopened;
    }

    assert.equal(await healthOn(p), true, "the replacement must be ready when server() returns");
    assert.equal(starts() - started, 1, "one crash should cost exactly one respawn");
    assert.ok(cancel.mock.calls.some(({ arguments: [timer] }) => timer === restartTimers[0]),
      "reopen must cancel the restart queued by the exit");
  });
}

test("a foreign service on the port is not adopted", async () => {
  const otherPort = await freePort();
  const other = http.createServer((req, res) => {
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ ok: true, service: "some-other-plugin" }));
  });
  await new Promise((resolve) => other.listen(otherPort, "127.0.0.1", resolve));
  const before = starts();
  await plugin.default.server({}, { port: otherPort, binary: bin });
  assert.equal(starts(), before, "spawned a daemon on a port owned by another service");
  // The stranger is still the one answering.
  const res = await fetch(`http://127.0.0.1:${otherPort}/api/health`);
  assert.equal((await res.json()).service, "some-other-plugin");
  await new Promise((resolve) => other.close(resolve));
});

test("an incompatible protocol is not adopted", async () => {
  const otherPort = await freePort();
  const other = http.createServer((req, res) => {
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ ok: true, service: "magpie-council", protocol: "council.ui/v99" }));
  });
  await new Promise((resolve) => other.listen(otherPort, "127.0.0.1", resolve));
  const before = starts();
  await plugin.default.server({}, { port: otherPort, binary: bin });
  assert.equal(starts(), before, "adopted a daemon speaking an unknown protocol");
  await new Promise((resolve) => other.close(resolve));
});

test("a newer binary protocol is adopted", async () => {
  const otherPort = await freePort();
  const other = http.createServer((req, res) => {
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ ok: true, service: "magpie-council", protocol: "council.ui/v1", version: "9.9.9", instance: "abcd1234" }));
  });
  await new Promise((resolve) => other.listen(otherPort, "127.0.0.1", resolve));
  const before = starts();
  await plugin.default.server({}, { port: otherPort, binary: bin });
  assert.equal(starts(), before, "spawned a second daemon instead of adopting v1");
  await new Promise((resolve) => other.close(resolve));
});

test("a daemon without a protocol field is adopted for compatibility", async () => {
  const otherPort = await freePort();
  const other = http.createServer((req, res) => {
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ ok: true, service: "magpie-council" }));
  });
  await new Promise((resolve) => other.listen(otherPort, "127.0.0.1", resolve));
  const before = starts();
  await plugin.default.server({}, { port: otherPort, binary: bin });
  assert.equal(starts(), before, "spawned a second daemon instead of adopting a legacy one");
  await new Promise((resolve) => other.close(resolve));
});

// Soak: the failure mode we actually shipped was repeated open/close and crashes.
test("soak: repeated crash/open cycles leave exactly one daemon", async () => {
  const soakPort = await freePort();
  const before = starts();

  for (let i = 0; i < 5; i++) {
    await plugin.default.server({}, { port: soakPort, binary: bin });
    assert.equal(await healthOn(soakPort), true, `cycle ${i}: daemon not healthy`);
    const pid = lastPid();
    process.kill(pid, "SIGKILL"); // simulate the crash case, not a clean exit
    await waitDown(soakPort);
  }
  await plugin.default.server({}, { port: soakPort, binary: bin });
  assert.equal(await healthOn(soakPort), true);
  assert.equal(starts() - before, 6, "each crash should cost exactly one respawn");

  // Exactly one daemon is left for that port; leftovers would fight on the next open.
  const survivors = pids().filter(alive);
  const forPort = survivors.filter((pid) => {
    try {
      return execFileSync("lsof", ["-nP", "-iTCP:" + soakPort, "-sTCP:LISTEN", "-t"]).toString().trim() === String(pid);
    } catch {
      return false;
    }
  });
  assert.equal(forPort.length, 1, `expected one listener, found ${forPort.length}`);
});

// The tool a Magpie-hosted agent calls: it goes through the same token-guarded
// local service the page uses, polls until the verdict lands, and reads the
// audit so the agent knows whether quoted evidence was verified.
test("tool: debate runs through the local service and returns verdict + audit", async () => {
  const p = await freePort();
  const token = "a".repeat(64);
  process.env.MAGPIE_COUNCIL_UI_TOKEN = token;
  let polls = 0;
  const posts = [];
  const srv = http.createServer((req, res) => {
    res.setHeader("content-type", "application/json");
    if (req.url === "/api/health") {
      res.end(JSON.stringify({ service: "magpie-council", protocol: "council.ui/v1" }));
      return;
    }
    if (req.headers["x-council-token"] !== token) {
      res.statusCode = 403;
      res.end(JSON.stringify({ error: "forbidden" }));
      return;
    }
    if (req.method === "POST" && req.url === "/api/debates") {
      let body = "";
      req.on("data", (c) => (body += c));
      req.on("end", () => {
        posts.push(JSON.parse(body));
        res.statusCode = 202;
        res.end(JSON.stringify({ session_id: "s1", status: "running" }));
      });
      return;
    }
    if (req.url === "/api/sessions/s1") {
      polls++;
      const done = polls >= 2;
      res.end(
        JSON.stringify({
          id: "s1",
          status: done ? "completed" : "running",
          seats: [{ label: "A", model_id: "m1", display_name: "Model One" }],
          verdict: done
            ? {
                judge_model: "judge",
                summary: "Use SQLite",
                consensus: ["single writer"],
                disagreements: [{ issue: "scale", pro: "Postgres", con: "SQLite" }],
                recommendations: ["start with SQLite"],
                claims: [
                  {
                    id: "C1",
                    claim: "SQLite handles this profile",
                    decision: "approve",
                    evidence: [{ seat_label: "Seat A", quote: "we write once a day", verified: true, round: 1 }],
                  },
                ],
                stop_reason: "judge_done",
              }
            : undefined,
        })
      );
      return;
    }
    if (req.url.startsWith("/api/sessions/s1/audit")) {
      res.end(JSON.stringify({ ok: true, issues: [] }));
      return;
    }
    res.statusCode = 404;
    res.end(JSON.stringify({ error: "not found" }));
  });
  await new Promise((resolve) => srv.listen(p, "127.0.0.1", resolve));
  try {
    // Mirror Magpie's OpenCode v1 loader: when default has {id, server}, only
    // default.server() is invoked and its returned hooks supply tools.
    const hooks = await plugin.default.server({}, { port: p, binary: bin });
    assert.equal(typeof hooks?.tool?.debate?.execute, "function", "default.server() must return tool.debate for Magpie's v1 loader");
    assert.deepEqual(hooks.tool.debate.args.properties.preset.enum, ["architecture", "code_review", "security", "product"]);
    assert.equal(hooks.tool.debate.args.properties.provider.type, "string");
    assert.equal(hooks.tool.debate.args.properties.host_position.type, "string");
    assert.equal(hooks.tool.debate.args.properties.git_diff.type, "string");
    assert.equal(hooks.tool.debate.args.properties.devil_advocate.type, "boolean");

    const out = await hooks.tool.debate.execute({
      topic: "SQLite or Postgres?",
      context: "local app",
      host_position: "Leaning SQLite",
      git_diff: "staged",
      repo_dir: "/tmp/repo",
      preset: "code_review",
      devil_advocate: true,
      stances: ["for", "against"],
      provider: "anthropic",
      seats: 3,
      mode: "fast",
    });
    assert.equal(out.status, "completed");
    assert.equal(out.summary, "Use SQLite");
    assert.deepEqual(out.seats, ["Model One"]);
    assert.equal(out.claims[0].decision, "approve");
    assert.equal(out.claims[0].evidence[0].verified, true);
    assert.deepEqual(out.audit, { ok: true, issues: [] });
    assert.deepEqual(posts[0], {
      topic: "SQLite or Postgres?",
      context: "local app",
      host_position: "Leaning SQLite",
      git_diff: "staged",
      repo_dir: "/tmp/repo",
      preset: "code_review",
      devil_advocate: true,
      stances: ["for", "against"],
      provider: "anthropic",
      seats: 3,
      mode: "fast",
    });
    assert.ok(polls >= 2, "the tool should poll until the session leaves running");

    // Named export stays compatible for direct callers.
    const { tool } = await plugin.CouncilTools();
    // wait:false returns immediately so a caller can watch the page instead.
    const asyncRun = await tool.debate.execute({ topic: "later", wait: false });
    assert.equal(asyncRun.status, "running");
    assert.equal(asyncRun.session_id, "s1");

    // No token means no request: say how to get one rather than calling 403.
    delete process.env.MAGPIE_COUNCIL_UI_TOKEN;
    process.env.XDG_CONFIG_HOME = path.join(work, "no-token-here");
    await assert.rejects(() => tool.debate.execute({ topic: "x" }), /UI token/);
  } finally {
    delete process.env.MAGPIE_COUNCIL_UI_TOKEN;
    delete process.env.XDG_CONFIG_HOME;
    await new Promise((resolve) => srv.close(resolve));
  }
});

test("manifest declares bridge permissions, provider/agent actions, and sandbox-safe provider panel", () => {
  const pkg = JSON.parse(fs.readFileSync(path.join(here, "package.json"), "utf8"));
  assert.deepEqual(pkg.magpie.permissions, ["providers:list", "usage:summary"]);

  const menus = new Map(pkg.magpie.actions.map((a) => [a.id, a.menu]));
  assert.equal(menus.get("debate-provider"), "provider");
  assert.equal(menus.get("debate-agent"), "agent");

  assert.equal(pkg.magpie.panels.length, 1);
  const panel = pkg.magpie.panels[0];
  assert.equal(panel.slot, "provider");
  const panelPath = path.join(here, panel.file);
  assert.equal(fs.existsSync(panelPath), true, `missing panel file ${panel.file}`);
  const panelHTML = fs.readFileSync(panelPath, "utf8");
  assert.match(panelHTML, /<script src="_magpie\/bridge\.js"><\/script>/);
  assert.match(panelHTML, /<script src="panel-provider\.js" defer><\/script>/);
  // Magpie's sandbox CSP forbids inline scripts and external origins.
  assert.doesNotMatch(panelHTML, /<script(?:\s+[^>]*)?>\s*[^<\s]/i);
  assert.doesNotMatch(panelHTML, /https?:\/\//i);
});

test("provider panel renders 7d matching models and copyable CLI command", async () => {
  const vm = await import("node:vm");
  const scriptSrc = fs.readFileSync(path.join(here, "page", "panel-provider.js"), "utf8");
  const nodes = new Map();
  const makeNode = (tag = "div") => ({
    tag,
    className: "",
    textContent: "",
    hidden: true,
    children: [],
    appendChild(child) {
      this.children.push(child);
      return child;
    },
  });
  const getElementById = (id) => {
    if (!nodes.has(id)) nodes.set(id, makeNode());
    return nodes.get(id);
  };
  let readArgs = null;
  const ctx = vm.createContext({
    navigator: { language: "zh-CN" },
    setTimeout() {},
    document: {
      documentElement: { lang: "" },
      getElementById,
      createElement: (tag) => makeNode(tag),
    },
    window: {
      magpie: {
        ready: Promise.resolve({ dark: true, lang: "zh-CN" }),
        context: { provider: { id: "anthropic", name: "Claude 订阅" } },
        onTheme() {},
        async read(name, params) {
          readArgs = { name, params };
          return {
            calls: 25,
            cost: 1.25,
            models: [
              { model: "anthropic/claude-opus-4-6", calls: 10, cost: 0.9 },
              { model: "openai/gpt-5.4", calls: 15, cost: 0.35 },
            ],
          };
        },
      },
    },
  });
  vm.runInContext(scriptSrc, ctx);
  await new Promise((r) => setTimeout(r, 20));
  assert.deepEqual(JSON.parse(JSON.stringify(readArgs)), { name: "usage:summary", params: { period: "7d" } });
  assert.match(getElementById("status").textContent, /Claude 订阅/);
  assert.equal(getElementById("models").hidden, false);
  assert.equal(getElementById("models").children.length, 1);
  assert.equal(getElementById("models").children[0].children[0].textContent, "anthropic/claude-opus-4-6");
  assert.equal(getElementById("cmd").textContent, 'magpie-council debate --provider anthropic --all-models "<topic>"');
});
