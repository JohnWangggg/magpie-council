// Tests for the part of the plugin that actually broke in the field: the daemon
// lifecycle. Magpie tears the plugin host down whenever a page closes, so the
// plugin must adopt a healthy daemon, survive one dying, and never fight another
// host for the port.
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { execFileSync } from "node:child_process";

const here = path.dirname(fileURLToPath(import.meta.url));
const work = fs.mkdtempSync(path.join(os.tmpdir(), "council-plugin-test-"));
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
const waitUp = async (p) => {
  for (let i = 0; i < 60 && !(await healthOn(p)); i++) {
    await new Promise((r) => setTimeout(r, 100));
  }
  return healthOn(p);
};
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

test("a daemon killed behind our back is restarted", async () => {
  const p = await freePort();
  await plugin.default.server({}, { port: p, binary: bin });
  const started = starts();
  assert.equal(await healthOn(p), true);

  // SIGKILL, not SIGTERM: a dying daemon that still answers health would be
  // adopted and then vanish under the page.
  process.kill(lastPid(), "SIGKILL");
  await waitDown(p);
  assert.equal(await healthOn(p), false, "the daemon should be gone before we restart it");

  await plugin.default.server({}, { port: p, binary: bin });
  assert.equal(await waitUp(p), true, "the restarted daemon never became healthy");
  assert.equal(starts() - started, 1, "one crash should cost exactly one respawn");
});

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
