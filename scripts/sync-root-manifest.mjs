#!/usr/bin/env node
// Keep the repository-root package.json in sync with the canonical page plugin
// manifest in magpie-plugin/. Magpie's "Unofficial · GitHub" discovery only
// lists repos tagged `magpie-plugin` when package.json sits at the repository
// root, while npm keeps publishing the standalone package from magpie-plugin/.
//
// Usage:
//   node scripts/sync-root-manifest.mjs          # regenerate package.json
//   node scripts/sync-root-manifest.mjs --check   # fail if it drifted
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const sourcePath = path.join(root, "magpie-plugin", "package.json");
const targetPath = path.join(root, "package.json");

const source = JSON.parse(fs.readFileSync(sourcePath, "utf8"));
const manifest = structuredClone(source);
const pluginPrefix = "magpie-plugin/";

const prefixPath = (value) => {
  if (typeof value !== "string" || value === "") return value;
  const bare = value.replace(/^\.\//, "");
  return pluginPrefix + bare;
};

manifest.private = true;
// The root manifest exists for discovery, not to be run: a copied "test" or
// "build" script would point at paths relative to magpie-plugin/.
delete manifest.scripts;
manifest.main = prefixPath(source.main);
if (typeof source.exports === "string") manifest.exports = prefixPath(source.exports);
if (Array.isArray(source.files)) manifest.files = source.files.map(prefixPath);
if (manifest.repository) {
  manifest.repository = { type: manifest.repository.type, url: manifest.repository.url };
}
if (manifest.magpie?.page) {
  manifest.magpie.page.file = prefixPath(manifest.magpie.page.file);
  if (manifest.magpie.page.icon) manifest.magpie.page.icon = prefixPath(manifest.magpie.page.icon);
}
if (Array.isArray(manifest.magpie?.panels)) {
  manifest.magpie.panels = manifest.magpie.panels.map((panel) =>
    panel && typeof panel === "object" && typeof panel.file === "string"
      ? { ...panel, file: prefixPath(panel.file) }
      : panel
  );
}

const serialized = JSON.stringify(manifest, null, 2) + "\n";
const check = process.argv.includes("--check");

const panelFiles = Array.isArray(manifest.magpie?.panels)
  ? manifest.magpie.panels.map((panel) => panel?.file)
  : [];
for (const rel of [manifest.main, manifest.magpie?.page?.file, manifest.magpie?.page?.icon, ...panelFiles]) {
  if (typeof rel !== "string" || rel === "") continue;
  if (!fs.existsSync(path.join(root, rel))) {
    console.error(`manifest points at a missing file: ${rel}`);
    process.exit(1);
  }
}

if (check) {
  let current = "";
  try {
    current = fs.readFileSync(targetPath, "utf8");
  } catch {
    console.error("package.json is missing at the repository root.");
    process.exit(1);
  }
  if (current !== serialized) {
    console.error("package.json drifted from magpie-plugin/package.json; run: node scripts/sync-root-manifest.mjs");
    process.exit(1);
  }
  process.exit(0);
}

fs.writeFileSync(targetPath, serialized);
console.log(`wrote ${path.relative(root, targetPath)} from ${path.relative(root, sourcePath)}`);
