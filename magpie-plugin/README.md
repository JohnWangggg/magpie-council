<div align="center">
  <img src="page/icon.svg" width="64" height="64" alt="Magpie Council">
  <h1>Magpie Council Page Plugin</h1>
  <p>Native <strong>Council / 议会</strong> sidebar page and provider right-click quick launcher for <a href="https://usemagpie.ai">Magpie</a>.</p>
</div>

---

## Install

```sh
magpie plugin add magpie-council-plugin
# or from a local checkout:
magpie plugin add ./magpie-plugin
```

After enabling, **Council** (`议会` / `議會`) appears under **Plugins** in Magpie's sidebar, **Convene Council** (`召开多模型议会`) appears in every provider's and agent's menu, and a **Magpie Council** readiness card appears inside each provider's editor.

Or open the install sheet directly from a link: [`magpie://plugin?name=magpie-council-plugin`](magpie://plugin?name=magpie-council-plugin).

## What It Does

- **Live Debate Spectator (SSE)**: Automatically discovers debates launched from your terminal (`magpie-council run`) or any MCP-connected agent (`council_debate`), streaming round progress, elapsed time, and interim Borda scores in real time.
- **Provider & Agent Quick Launch + Scenario Presets**: Right-click any provider or agent in Magpie and choose **Convene Council / 召开多模型议会** to open Quick Run pre-filled with that provider or agent context, with one-click scenario presets (`Architecture`, `Code Review`, `Security Audit`, `Product Decision`).
- **Provider Card & Today Spend Strip**: Shows each provider's 7-day active models and copyable CLI command inside Magpie's provider editor (`panels` slot `provider`), and surfaces Magpie's today gateway usage alongside Council spend via read-only bridge permissions (`providers:list`, `usage:summary`).
- **Archive, Route Traces & 2x PNG Share Cards**: Browse historical sessions, inspect blind opening positions, anonymous peer rankings, Magpie routing/failover traces, run follow-up rounds, and export zero-dependency 2x Retina PNG share cards (`Verdict Card` or `Full Long Card`, Dark / Light).
- **Desktop & `magpie web` Support**: Follows Magpie's `magpie.page.service` reverse proxy for remote `magpie web` access and displays SSH port-forwarding instructions on older versions.

## Agent Tool

The plugin also registers one tool for Magpie's own tool server (`/mcp/magpie/tools`), so every agent Magpie has connected can convene a council without configuring an MCP server. Magpie names it after the plugin's short name plus `_debate`.

- **Arguments**: `topic` (required), plus optional `context`, `host_position`, `git_diff` (`working` | `staged` | `HEAD` | `base..head`), `repo_dir`, `preset` (`architecture` | `code_review` | `security` | `product`), `devil_advocate`, `stances` (`for` | `against` | `neutral`), `provider`, `seats` (1–8), `mode` (`fast` | `deep`), `max_rounds` (1–8), `wait` (default `true`), `timeout_seconds` (30–540).
- **Returns**: the judge's summary, consensus, disagreements, recommendations, claims with their evidence quotes and whether each quote was verified against the seat's transcript, seats, cost and duration, and the audit verdict (`audit.ok`, `audit.issues`). With `wait: false`, or if the timeout runs out, it returns the `session_id` while the debate keeps running.
- **Same service as the page**: the tool starts or adopts the local council service on `127.0.0.1:3493`, authenticates with the same UI token, and the debate shows up live in Magpie's **Council** page. No model call or credential passes through the plugin itself.

```js
// what an agent sees back (trimmed)
{
  session_id: "20261230-143000-1a2b3c4d",
  status: "completed",
  summary: "...",
  claims: [{ id: "C1", claim: "...", decision: "approve", evidence: [{ seat: "Seat A", quote: "...", verified: true }] }],
  audit: { ok: true, issues: [] }
}
```

## How It Works & Security

- **Launcher & Provider Panel (`page/index.html`, `page/boot.js`, `page/panel-provider.html`)**: Run in Magpie's strict CSP sandbox (`connect-src 'none'`, no inline scripts). Declares read-only `"permissions": ["providers:list", "usage:summary"]` (provider IDs/names and aggregate usage counts/cost only — Magpie never exposes keys, accounts, or request bodies through bridge reads).
- **Host part (`index.mjs`)**: Adopts a running `magpie-council ui` daemon or spawns one on `127.0.0.1:<port>` (default `3493`; `3497` is `@magpie-community/page-amp-usage`, `3492` is `page-window-warmup`).
- **Service isolation**: Binds strictly to `127.0.0.1`, checks loopback `Host` headers (anti-DNS-rebinding), guards every API/SSE/report endpoint with a 256-bit `X-Council-Token`, and sends requests exclusively to your configured local Magpie gateway. No credentials are stored and no telemetry is sent.

## Requirements & Options

Requires the `magpie-council` Go binary on `PATH` (or `/opt/homebrew/bin/magpie-council`, `/usr/local/bin/magpie-council`, `~/go/bin/magpie-council`, `~/.local/bin/magpie-council`, `~/.cache/magpie-council`, or set explicitly via `binary`).

Configure in **Plugins › Installed › Magpie Council › Options** or via `magpie plugin options`:

```json
{
  "port": 3493,
  "binary": "",
  "gatewayUrl": ""
}
```

## License

MIT © 2026 magpie-council contributors. See [`LICENSE`](LICENSE).

---

中文：Magpie 原生 **议会（Council）** 侧栏页面插件。支持自动发现并经 SSE 实时直播终端/Agent 发起的多模型匿名辩论、查看 Borda 同行打分与 Magpie 路由故障转移记录、在供应商与 Agent 菜单右键「召开多模型议会」快捷开会、内置 4 档场景预设（架构/代码/安全/产品）、在供应商编辑页展示 7 天活跃模型卡片，以及本地零外链导出 2x 高清分享长图。声明只读权限 `"permissions": ["providers:list", "usage:summary"]`（仅读取供应商名称与聚合用量统计，不接触任何密钥或请求正文），仅在本机 `127.0.0.1:3493` 启动带 `Host` 校验与 256-bit 令牌保护的本地服务（依赖 `magpie-council` 可执行文件），所有模型调用均走本地 Magpie 网关。插件同时向 Magpie 工具服务（`/mcp/magpie/tools`）注册 `_debate` 工具，任何已接入 Magpie 的 Agent 无需单独配置 MCP 就能直接召开议会，拿回裁决与审计结果。
