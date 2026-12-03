#!/usr/bin/env node
"use strict";

const crypto = require("crypto");
const fs = require("fs");
const http = require("http");
const https = require("https");
const os = require("os");
const path = require("path");
const { spawn, execFileSync } = require("child_process");

const pkg = require("../package.json");
const VERSION = pkg.version;
const REPO =
  process.env.MAGPIE_COUNCIL_REPO ||
  (pkg.magpieCouncil && pkg.magpieCouncil.githubRepo) ||
  "JohnWangggg/magpie-council";

function mapPlatform() {
  const goos =
    process.platform === "darwin"
      ? "darwin"
      : process.platform === "linux"
        ? "linux"
        : process.platform === "win32"
          ? "windows"
          : null;
  const goarch =
    process.arch === "arm64"
      ? "arm64"
      : process.arch === "x64"
        ? "amd64"
        : null;
  if (!goos || !goarch) {
    throw new Error(`Unsupported platform: ${process.platform}/${process.arch}`);
  }
  const ext = goos === "windows" ? "zip" : "tar.gz";
  const binName = goos === "windows" ? "magpie-council.exe" : "magpie-council";
  return { goos, goarch, ext, binName };
}

function findMatchingSystemBinary(binName) {
  const candidates = (process.env.PATH || "").split(path.delimiter);
  for (const dir of candidates) {
    if (!dir) continue;
    const candidate = path.join(dir, binName);
    if (!fs.existsSync(candidate)) continue;
    try {
      const realCandidate = fs.realpathSync(candidate);
      if (realCandidate === fs.realpathSync(__filename)) continue;
      const out = execFileSync(candidate, ["version"], {
        encoding: "utf8",
        timeout: 2000,
        stdio: ["ignore", "pipe", "ignore"],
      });
      const verRe = new RegExp(`(^|\\s)v?${VERSION.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(\\s|$)`);
      if (verRe.test(out)) {
        return candidate;
      }
    } catch (_) {}
  }
  return null;
}

async function downloadBuffer(url, redirects = 0) {
  if (redirects > 5) {
    throw new Error(`Too many redirects fetching ${url}`);
  }
  // Prefer Node 18+ global fetch when available (handles redirects & modern TLS cleanly).
  if (typeof globalThis.fetch === "function") {
    const res = await globalThis.fetch(url, {
      redirect: "follow",
      headers: { "User-Agent": `magpie-council-launcher/${VERSION}` },
    });
    if (!res.ok) {
      throw new Error(`HTTP ${res.status} fetching ${url}`);
    }
    return Buffer.from(await res.arrayBuffer());
  }

  return new Promise((resolve, reject) => {
    const parsed = new URL(url);
    const transport = parsed.protocol === "http:" ? http : https;
    transport
      .get(
        url,
        { headers: { "User-Agent": `magpie-council-launcher/${VERSION}` } },
        (res) => {
          if (
            res.statusCode >= 300 &&
            res.statusCode < 400 &&
            res.headers.location
          ) {
            res.resume();
            const next = new URL(res.headers.location, url).toString();
            resolve(downloadBuffer(next, redirects + 1));
            return;
          }
          if (res.statusCode !== 200) {
            res.resume();
            reject(new Error(`HTTP ${res.statusCode} fetching ${url}`));
            return;
          }
          const chunks = [];
          res.on("data", (c) => chunks.push(c));
          res.on("end", () => resolve(Buffer.concat(chunks)));
          res.on("error", reject);
        }
      )
      .on("error", reject);
  });
}

function verifyChecksum(archiveBuf, archiveName, checksumsText) {
  const lines = checksumsText.split(/\r?\n/);
  const match = lines.find((line) => line.trim().endsWith(` ${archiveName}`));
  if (!match) {
    throw new Error(`Checksum entry for ${archiveName} not found in checksums.txt`);
  }
  const expected = match.trim().split(/\s+/)[0].toLowerCase();
  const actual = crypto.createHash("sha256").update(archiveBuf).digest("hex");
  if (actual !== expected) {
    throw new Error(
      `SHA-256 mismatch for ${archiveName}: expected ${expected}, got ${actual}`
    );
  }
}

async function ensureBinary() {
  const { goos, goarch, ext, binName } = mapPlatform();

  // Reuse an already installed matching binary on PATH when available.
  const existingOnPath = findMatchingSystemBinary(binName);
  if (existingOnPath) {
    return existingOnPath;
  }

  const cacheDir = path.join(
    os.homedir(),
    ".cache",
    "magpie-council",
    `v${VERSION}`,
    `${goos}_${goarch}`
  );
  const binPath = path.join(cacheDir, binName);
  if (fs.existsSync(binPath)) {
    return binPath;
  }

  if (REPO.includes("YOUR_GITHUB_USERNAME")) {
    throw new Error(
      "magpie-council npm launcher is not configured with a GitHub repo yet. Set magpieCouncil.githubRepo in npm/package.json or install the Go binary locally."
    );
  }

  const archiveName = `magpie-council_${goos}_${goarch}.${ext}`;
  const base = `https://github.com/${REPO}/releases/download/v${VERSION}`;
  const [archiveBuf, checksumsBuf] = await Promise.all([
    downloadBuffer(`${base}/${archiveName}`),
    downloadBuffer(`${base}/checksums.txt`),
  ]);

  verifyChecksum(archiveBuf, archiveName, checksumsBuf.toString("utf8"));

  fs.mkdirSync(cacheDir, { recursive: true });
  // Extract into an isolated temporary directory and atomically rename into place
  // so concurrent npx cold-starts never race or leave partial binaries.
  const tmpDir = fs.mkdtempSync(path.join(cacheDir, ".extract-"));
  const tmpArchive = path.join(tmpDir, archiveName);
  const tmpBin = path.join(tmpDir, binName);
  try {
    fs.writeFileSync(tmpArchive, archiveBuf);
    if (ext === "tar.gz") {
      execFileSync("tar", ["-xzf", tmpArchive, "-C", tmpDir, binName], {
        stdio: "ignore",
      });
    } else {
      execFileSync(
        "powershell",
        [
          "-NoProfile",
          "-Command",
          `Expand-Archive -Force -Path '${tmpArchive.replace(/'/g, "''")}' -DestinationPath '${tmpDir.replace(/'/g, "''")}'`,
        ],
        { stdio: "ignore" }
      );
    }
    if (goos !== "windows") {
      fs.chmodSync(tmpBin, 0o755);
    }
    try {
      fs.renameSync(tmpBin, binPath);
    } catch (renameErr) {
      if (!fs.existsSync(binPath)) throw renameErr;
    }
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }

  return binPath;
}

async function main() {
  const binPath = await ensureBinary();
  const child = spawn(binPath, process.argv.slice(2), {
    stdio: "inherit",
    env: process.env,
  });
  for (const sig of ["SIGINT", "SIGTERM"]) {
    process.on(sig, () => {
      if (!child.killed) child.kill(sig);
    });
  }
  child.on("exit", (code, signal) => {
    if (signal) {
      process.kill(process.pid, signal);
    } else {
      process.exit(code == null ? 1 : code);
    }
  });
}

main().catch((err) => {
  console.error(`[magpie-council] ${err.message}`);
  process.exit(1);
});
