# Release 0.2.18 runbook (overnight-safe)

Run from `/Users/johnwang/研究/magpie-council`. Do not skip the gates. Every network
step gets up to 5 attempts with backoff; a local commit is never discarded.

## 0. Preconditions

- `git status --short` is clean.
- `docs/overnight/STATE.md` has no unchecked task except T5.
- Latest full gate:

```bash
go test ./...
go test -race ./...
go vet ./...
```

All must pass before the version bump.

## 1. Bump 0.2.17 -> 0.2.18

Update exactly these files:

- `cmd/magpie-council/main.go` (`var version`)
- `server.json` (both `version` fields)
- `README.md` badge (two occurrences in the badge URL/alt)
- `README.zh-CN.md` badge (two occurrences)
- `magpie-plugin/package.json`
- `npm/package.json`
- `.claude-plugin/plugin.json`
- root `package.json`
- `site/index.html` eyebrow (`0.2.18-dev` -> `0.2.18`)

Then:

```bash
node scripts/sync-root-manifest.mjs --check
go build -o /tmp/mc-0218 ./cmd/magpie-council
/tmp/mc-0218 version   # must print 0.2.18
```

## 2. Commit and tag

```bash
git add -A
git commit -m "release: v0.2.18"
git push origin main   # retry on network errors
git tag -a v0.2.18 -m "v0.2.18: signed verdicts, approval history, fingerprint pinning"
git push origin v0.2.18
```

## 3. GitHub Release

```bash
gh run list --workflow Release --limit 2
# wait for the v0.2.18 run
gh run watch <run-id> --exit-status
gh release view v0.2.18 --json isDraft,assets --jq '{isDraft, assets:[.assets[].name]}'
```

Expect 7 assets: checksums + darwin/linux/windows (amd64/arm64). If the run fails,
read the failing step; do not retag. Fix, commit, and use `v0.2.18` only if the tag
was never published; otherwise bump to `v0.2.19`.

## 4. npm

```bash
cd npm
npm publish --registry=https://registry.npmjs.org/   # retry on 5xx/timeouts
cd ../magpie-plugin
npm publish --registry=https://registry.npmjs.org/
```

Wait for propagation (up to ~3 minutes) then verify:

```bash
npm view magpie-council version --registry=https://registry.npmjs.org/
npm view magpie-council-plugin version --registry=https://registry.npmjs.org/
cd /tmp && npx -y --registry=https://registry.npmjs.org/ magpie-council@0.2.18 version
```

## 5. MCP Registry

```bash
cd /Users/johnwang/研究/magpie-council
mcp-publisher login github -token "$(gh auth token)"
mcp-publisher publish
```

If the token path fails, retry the command up to 3 times; do not print the token.
Verify:

```bash
curl -s -m 15 "https://registry.modelcontextprotocol.io/v0/servers?search=io.github.JohnWangggg/magpie-council" \
  | python3 -c 'import json,sys; d=json.load(sys.stdin); print([(s.get("server",{}).get("version"), s.get("_meta",{}).get("io.modelcontextprotocol.registry/official",{}).get("status")) for s in d.get("servers",[])])'
```

`0.2.18` must be `active`.

## 6. Local binary

```bash
cd /tmp
gh release download v0.2.18 --repo JohnWangggg/magpie-council \
  -p 'magpie-council_darwin_arm64.tar.gz' -D /tmp
tar -xzf magpie-council_darwin_arm64.tar.gz -C /tmp
install -m 755 /tmp/magpie-council /opt/homebrew/bin/magpie-council
/opt/homebrew/bin/magpie-council version   # 0.2.18
```

## 7. Post-release smoke

```bash
/opt/homebrew/bin/magpie-council verify <signed-session-id>
magpie-council export <signed-session-id> --lang en | grep -A6 "## Signature"
```

## 8. Close the night

Update `STATE.md` with `ALL_DONE`, append a final section to `PROGRESS.md` with:
- release URL, npm versions, MCP status, local binary version
- test counts
- any blocked follow-ups
- exact commands that failed and how they were retried
