# Publishing `magpie-council` for Magpie Search & 1-Click Install

> 后续路线图与发布前未完成项见 [`docs/roadmap/2026-12.md`](./docs/roadmap/2026-12.md)。本文件中的发布命令只应在明确批准发布时执行；审查和候选验证不得打 tag、推送远端或修改用户系统配置。

This repository includes ready-to-use manifests aligned with the [official Magpie Plugin Docs](https://usemagpie.ai/docs/zh/plugins), [magpie-community/plugins](https://github.com/magpie-community/plugins), and the Official MCP Registry.

The GitHub owner is already configured as `JohnWangggg` in:
- [`server.json`](./server.json)
- [`npm/package.json`](./npm/package.json)
- [`npm/bin/magpie-council.js`](./npm/bin/magpie-council.js)
- [`npm/README.md`](./npm/README.md)
- [`magpie-plugin/package.json`](./magpie-plugin/package.json)
- [`.claude-plugin/plugin.json`](./.claude-plugin/plugin.json)

If you fork or rename the repository, replace `JohnWangggg` in those files before publishing.

---

## Channel 1: Magpie `Library › MCP › Market` (Official MCP Registry — Recommended for Agent Tools)

Magpie's built-in MCP Market queries the official MCP Registry (`registry.modelcontextprotocol.io/v0/servers`). Using stdio MCP gives `council_debate` unlimited execution time and 12s `notifications/progress` heartbeats (unlike Magpie's `tool` hook, which has a hard 55s timeout).

0. **Cut the version in one place**:
   ```bash
   node scripts/version.mjs --set X.Y.Z   # rewrites CLI, manifests, badges, CHANGELOG
   node scripts/version.mjs --check       # CI runs this too
   ```
   The release workflow refuses a tag that disagrees with the source version, and
   refuses any `-dev`/`-rc` suffix, so a wrong tag fails before anything is built.

1. **Tag a GitHub Release** (`.github/workflows/release.yml` + `.goreleaser.yaml` automatically build multi-OS Go binaries and `checksums.txt`):
   ```bash
   git tag vX.Y.Z
   git push origin vX.Y.Z
   ```
2. **Publish the zero-dependency npm binary launcher** (lets `npx -y magpie-council mcp` download, SHA-256 verify, cache, and run the Go binary with zero manual Go installation):
   ```bash
   cd npm
   npm publish --access public
   ```
3. **Publish `server.json` to the Official MCP Registry**:
   Push the release tag, then let `.github/workflows/mcp-registry.yml` publish through GitHub Actions OIDC after the npm version becomes visible. It also retries the registry publish when the registry's npm mirror lags.

   For a manual, already-authenticated local publish only:
   ```bash
   # Install mcp-publisher from https://github.com/modelcontextprotocol/registry
   mcp-publisher login github
   mcp-publisher publish
   ```
   Do not rely on a cached local JWT for releases; it expires. Once published, any Magpie user can search **`magpie-council`** directly inside **Library › MCP › Market** and install it with one click.

---

## Channel 2: One-Command MCP + Skill Bundle (`magpie library plugin import` & `npx skills`)

Because this repo includes [`.claude-plugin/plugin.json`](./.claude-plugin/plugin.json), [`.mcp.json`](./.mcp.json), and [`skills/magpie-council/SKILL.md`](./skills/magpie-council/SKILL.md), users can install **both** the MCP server and the Skill together:

```bash
magpie library plugin import JohnWangggg/magpie-council
```

Or install just the Skill (matching `magpie-community/plugins` `skills/<name>/SKILL.md` layout):

```bash
npx skills add JohnWangggg/magpie-council --skill magpie-council
```

---

## Channel 3: Magpie Native Page Plugin (`Plugins › Discover` & `magpie://plugin`)

The native sidebar page (**Council / 议会**) and provider right-click action (**Convene Council / 召开多模型议会**) live in [`magpie-plugin/`](./magpie-plugin) (`kind: "page"`, default port `3493`; `3497` is `@magpie-community/page-amp-usage`, `3492` is `page-window-warmup`).

### Option A: Publish Standalone `magpie-council-plugin` to npm + PR to `registry.json`

1. Publish [`magpie-plugin/`](./magpie-plugin) to npm first (required by `magpie-community/plugins`'s `on-npm` check for external packages):
   ```bash
   cd magpie-plugin
   npm publish --access public
   ```
   Users can immediately open its detail sheet via `magpie://plugin?name=magpie-council-plugin` or run `magpie plugin add magpie-council-plugin`.
2. Open a PR to [`magpie-community/plugins`](https://github.com/magpie-community/plugins) adding [`magpie-plugin/registry-entry.json`](./magpie-plugin/registry-entry.json) into `registry.json` (do **not** set `"community": true` for externally maintained packages, per official guidelines).
3. Test locally in a sandbox `HOME` before submitting:
   ```bash
   sb=$(mktemp -d)
   env HOME=$sb XDG_CONFIG_HOME=$sb/.config XDG_CACHE_HOME=$sb/.cache \
     MAGPIE_ADDR=127.0.0.1:3499 magpie plugin add ./magpie-plugin
   ```
   You can also preview a custom market list with `MAGPIE_PLUGIN_MARKET=<url>`.

### Option B: Contribute Directly as `@magpie-community/page-council`

If you want auto-updates and community-group listing under **Plugins › Discover › Pages**:
- Place the page plugin under `packages/council/` in `magpie-community/plugins` with package name `@magpie-community/page-council` and `"community": true` in `registry.json`.
- Validate with `bun scripts/check.mjs council` and `scripts/try.sh council`.

### GitHub `magpie-plugin` Topic Auto-Discovery

Per [official Magpie docs](https://usemagpie.ai/docs/zh/plugins), GitHub repos tagged with topic `magpie-plugin` are auto-listed under **Plugins › Discover › Unofficial · GitHub** only when `package.json` is at the **repository root** (and references committed entry files).

This repository now ships a generated root [`package.json`](./package.json) that points at `magpie-plugin/index.mjs` and `magpie-plugin/page/index.html`, so the topic alone is enough for discovery. Never edit it by hand: change [`magpie-plugin/package.json`](./magpie-plugin/package.json) and run

```bash
node scripts/sync-root-manifest.mjs          # regenerate root package.json
node scripts/sync-root-manifest.mjs --check  # CI guard against drift
```

The root manifest is `private` so it can never be published to npm; npm releases still come from `magpie-plugin/`. Repository topics: `magpie-plugin`, `magpie`, `mcp`, `mcp-server`, `model-context-protocol`, `debate`, `multi-model`, `cli`, `go`, `skills`.
