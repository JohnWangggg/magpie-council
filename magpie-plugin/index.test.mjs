// Tests for the part of the plugin that actually broke in the field: the daemon
// lifecycle. Magpie tears the plugin host down whenever a page closes, so the
// plugin must adopt a healthy daemon, survive one dying, and never fight another
// host for the port.
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const work = fs.mkdtempSync(path.join(os.tmpdir(), "council-plugin-test-"));
const bin = path.join(work, "fake-council.cjs");
const startsFile = path.join(work, "starts");
const pidFile = path.join(work, "pids");
// A free ephemeral port: a leftover daemon from an aborted run must not be able to
// make the next run fail on "already healthy".
const port = await (async () => {
  const srv = net.createServer();
  await new Promise((resolve) => srv.listen(0, "127.0.0.1", resolve));
  const chosen = srv.address().port;
  await new Promise((resolve) => srv.close(resolve));
  return chosen;
})();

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

const health = async () => {
  try {
    const res = await fetch(`http://127.0.0.1:${port}/api/health`);
    const body = await res.json();
    return body.service === "magpie-council";
  } catch {
    return false;
  }
};

const killAll = () => {
  for (const pid of pids()) {
    try {
      process.kill(pid, "SIGTERM");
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
  await plugin.default.server({}, { port, binary: bin });
  assert.equal(await health(), true);
  assert.equal(starts(), 1, "a second daemon was spawned for an already healthy port");
});

test("a daemon killed behind our back is restarted", async () => {
  killAll();
  for (let i = 0; i < 40 && (await health()); i++) {
    await new Promise((r) => setTimeout(r, 100));
  }
  assert.equal(await health(), false);

  await plugin.default.server({}, { port, binary: bin });
  assert.equal(await health(), true);
  assert.equal(starts(), 2);
});
