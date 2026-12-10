#!/usr/bin/env node
// Single source of truth for the version.
//
// Usage:
//   node scripts/version.mjs --check        # fail if any file disagrees
//   node scripts/version.mjs --set 0.2.24   # rewrite every location
//
// The canonical value lives in cmd/magpie-council/main.go because that is the
// version users see from `magpie-council --version`; every other location is a
// copy that this script keeps honest.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const read = (rel) => fs.readFileSync(path.join(root, rel), "utf8");
const write = (rel, text) => fs.writeFileSync(path.join(root, rel), text);

const canonicalRel = "cmd/magpie-council/main.go";
const canonicalMatch = read(canonicalRel).match(/var version = "([^"]+)"/);
if (!canonicalMatch) {
  console.error(`cannot find the version in ${canonicalRel}`);
  process.exit(1);
}
const canonical = canonicalMatch[1];

const badge = (v) => v.replace(/-/g, "--");

function jsonTarget(rel, getValues) {
  return {
    rel,
    read: () => getValues(JSON.parse(read(rel))),
    write: (v) => {
      const data = JSON.parse(read(rel));
      const before = JSON.stringify(data);
      const next = setValues(data, v);
      if (JSON.stringify(next) === before) return false;
      write(rel, JSON.stringify(next, null, 2) + "\n");
      return true;
    },
  };
}

function setValues(data, v) {
  if (data.version !== undefined) data.version = v;
  for (const pkg of data.packages || []) {
    if (pkg.version !== undefined) pkg.version = v;
  }
  return data;
}

const targets = [
  {
    rel: canonicalRel,
    read: () => [canonicalMatch[1]],
    write: (v) => {
      const text = read(canonicalRel);
      const next = text.replace(/var version = "[^"]+"/, `var version = "${v}"`);
      if (next === text) return false;
      write(canonicalRel, next);
      return true;
    },
  },
  jsonTarget("server.json", (d) => [d.version, ...(d.packages || []).map((p) => p.version)]),
  jsonTarget("package.json", (d) => [d.version]),
  jsonTarget("magpie-plugin/package.json", (d) => [d.version]),
  jsonTarget("npm/package.json", (d) => [d.version]),
  jsonTarget(".claude-plugin/plugin.json", (d) => [d.version]),
  ...["README.md", "README.zh-CN.md"].map((rel) => ({
    rel,
    read: () => {
      const text = read(rel);
      const found = [];
      const url = text.match(/badge\/version-([^-]+(?:--[a-z]+)?)-[0-9a-f]{6}/);
      if (url) found.push(url[1].replace(/--/g, "-"));
      const alt = text.match(/alt="Version ([^"]+)"/);
      if (alt) found.push(alt[1]);
      return found;
    },
    write: (v) => {
      const text = read(rel);
      const next = text
        .replace(/(badge\/version-)[^-]+(?:--[a-z]+)?(-[0-9a-f]{6})/, `$1${badge(v)}$2`)
        .replace(/(alt="Version )[^"]+(")/, `$1${v}$2`);
      if (next === text) return false;
      write(rel, next);
      return true;
    },
  })),
  {
    rel: "CHANGELOG.md",
    read: () => {
      const m = read("CHANGELOG.md").match(/^## \[([^\]]+)\]/m);
      return m ? [m[1]] : [];
    },
    write: (v) => {
      const text = read("CHANGELOG.md");
      const next = text.replace(/^## \[[^\]]+\]/m, `## [${v}]`);
      if (next === text) return false;
      write("CHANGELOG.md", next);
      return true;
    },
  },
];

const setIndex = process.argv.indexOf("--set");
if (setIndex !== -1) {
  const value = process.argv[setIndex + 1];
  if (!value) {
    console.error("--set needs a version");
    process.exit(1);
  }
  let changed = 0;
  for (const t of targets) {
    if (t.write(value)) {
      console.log(`set ${t.rel} -> ${value}`);
      changed++;
    }
  }
  console.log(`${changed} file(s) updated to ${value}`);
  process.exit(0);
}

const check = process.argv.includes("--check");
if (!check) {
  console.error("usage: node scripts/version.mjs --check | --set <version>");
  process.exit(2);
}

const problems = [];
for (const t of targets) {
  for (const seen of t.read()) {
    if (seen !== canonical) problems.push(`${t.rel}: ${seen}`);
  }
}
if (problems.length) {
  console.error(`version drift (canonical ${canonical}):`);
  for (const p of problems) console.error(`  ${p}`);
  console.error("run: node scripts/version.mjs --set " + canonical);
  process.exit(1);
}
console.log(`version ${canonical} is consistent across ${targets.length} files`);
