#!/usr/bin/env node
// Stand-in for `magpie-council ui` used by the plugin host tests. It answers the
// health probe the plugin relies on, records each start, and honours the idle
// timeout the plugin passes through the environment.

const http = require("node:http");
const fs = require("node:fs");

const args = process.argv.slice(2);
const addrIdx = args.indexOf("--addr");
if (addrIdx === -1) {
  console.error("fake-council: missing --addr");
  process.exit(2);
}
const port = Number(String(args[addrIdx + 1]).split(":").pop());

if (process.env.FAKE_STARTS_FILE) {
  fs.appendFileSync(process.env.FAKE_STARTS_FILE, `${Date.now()}\n`);
}
if (process.env.FAKE_PID_FILE) {
  fs.appendFileSync(process.env.FAKE_PID_FILE, `${process.pid}\n`);
}

const server = http.createServer((req, res) => {
  if (req.url === "/api/health") {
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ ok: true, service: "magpie-council", version: "test" }));
    return;
  }
  res.statusCode = 404;
  res.end();
});

// Mirror the real daemon: an open request keeps it alive, otherwise it exits.
let inflight = 0;
let last = Date.now();
server.on("request", () => {
  inflight += 1;
  last = Date.now();
});
server.on("finish", () => {
  inflight -= 1;
  last = Date.now();
});
const raw = String(process.env.MAGPIE_COUNCIL_IDLE_TIMEOUT || "");
const idleMs = raw.endsWith("ms") ? Number(raw.slice(0, -2)) : raw.endsWith("s") ? Number(raw.slice(0, -1)) * 1000 : 0;
if (idleMs > 0) {
  setInterval(() => {
    if (inflight === 0 && Date.now() - last >= idleMs) process.exit(0);
  }, 100);
}

server.listen(port, "127.0.0.1");
