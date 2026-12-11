<div align="center">
  <img src="assets/icon.svg" width="88" height="88" alt="Magpie Council">
  <h1>Magpie Council · 多模型议会</h1>
  <p><strong>给 Agent 的可审计多模型决策层 —— MCP 服务、终端 CLI 与 <a href="https://usemagpie.ai">Magpie</a> 原生侧栏页。</strong></p>
  <p>
    <a href="README.md">English</a> ·
    <a href="#快速开始">快速开始</a> ·
    <a href="#工作原理">工作原理</a> ·
    <a href="#mcp-工具与评审场景">MCP 工具</a> ·
    <a href="#magpie-原生侧栏插件">原生插件</a> ·
    <a href="#数据隐私与安全边界">安全边界</a> ·
    <a href="CHANGELOG.md">更新日志</a> ·
    <a href="PUBLISHING.md">发布指南</a>
  </p>
  <p>
    <img src="https://img.shields.io/badge/version-0.2.28-3b5fe0?style=flat-square" alt="Version 0.2.28">
    <img src="https://img.shields.io/badge/Go-1.26%2B%20·%20零%20CGO-00ADD8?style=flat-square" alt="Go Zero CGO">
    <img src="https://img.shields.io/badge/Magpie-%3E%3D0.1.1340-6366f1?style=flat-square" alt="Magpie >=0.1.1340">
    <img src="https://img.shields.io/badge/license-MIT-10b981?style=flat-square" alt="MIT License">
  </p>
</div>

---

**[看一个示例决策](https://johnwangggg.github.io/magpie-council/demo/)** — 不用安装、不用账号：顺着一条建议回到支持它的席位和轮次，再改掉 transcript，看审计怎么发现。

---

让你本地 **Magpie** 网关里的模型参与决策评审。默认 3 席；有后续轮次时，席位可以匿名交叉质询，再由裁判汇总结论。也可以只选一个模型，用 `--seats 1` 请它单独给第二意见，不冒充同行评议。席位是角色，不一定对应不同模型。裁决台账关联原话与轮次，并保留人工的采纳 / 改写 / 待定决定。

所有模型请求完全经由你本地的 Magpie 网关发出（自动发现 `MAGPIE_BASE_URL` / `MAGPIE_ADDR` / `~/.config/magpie/gateway.json`），零额外密钥配置，原生复用 Magpie 的多账号轮换、额度节流、故障转移与用量账单。

<p align="center"><img src="site/assets/demo.gif" width="760" alt="Magpie Council 演示：评分议会、证据台账、人工裁决、ADR 导出"></p>

## 核心亮点

- **防阿谀三阶段辩论引擎**：第 1 轮全员并行独立盲评（杜绝从众锚定）→ 第 2～N 轮以匿名代号（`席位 A / B / C…`）互相质询、吸收强证据、给出 `1–10` 置信度与同行 Borda 排序 → 达标早停并由裁判综合裁决。
- **Best-of-N 多稿开场**：传入 `--drafts 2`（或 MCP `drafts` 字段），每席先生成 N 份盲评草稿，再由同席自行选出最强的一份并给出理由；所有草稿都保留供审计。每席调用量变为 N+1，属于为高价值决策显式付费的选项。
- **按评分标准裁决**：传入 `--criteria "security=40,performance=30,maintainability=30"`（或 MCP `criteria` 字段），裁判必须逐项打 0–10 分并给出依据，分数随台账、纪要、战报与 ADR 一起输出。
- **Ed25519 裁决签名**：传入 `--sign-key`（或 `MAGPIE_COUNCIL_SIGN_KEY`）在会话完成时自动签名；`magpie-council verify <id>` 重新校验规范化 JSON 并显示公钥指纹。可用 `--expect-fingerprint SHA256:...`（或 `--expect-public-key`）把可信签名密钥带外固定下来，即使 `session.json` 被整体重写并换上另一把密钥也无法通过验证。建议在最终人工签核后再签；之后任何修改都会使签名失效，而不是悄悄通过。
- **看板里也能出收据**：每个会话页都有 **收据** 链接，打开的是与 CLI 同一份自包含收据页，并在顶部明确标注"本地实时生成、未经过证据包哈希校验"。
- **一套策略，三处一致**：`ui --policy <file>` 让看板用与 `audit`、CI 完全相同的门禁判断会话。覆盖层显示策略路径与启用的门禁；未指定时会明确标注"按内置默认，可能比 CI 宽松"。
- **归档健康**：看板侧栏有一个入口，一键审计最近 N 个已完成会话，显示通过/不通过、错误数与逐会话列表；点未通过行直接跳到该会话并自动打开审计面板。它和面板用同一套逐会话策略，两个入口不会给出不同结论。
- **全链路审计门禁**：`magpie-council audit`（以及 `council_audit` MCP 工具）统一检查会话签名与指纹、审批签名覆盖与操作人密钥、逐条证据与 `file:line` 来源、人工签核、评分完整性和最少签核人数。`audit --all` 用同一套策略扫描整个归档，输出通过/不通过表格和逐会话失败原因，团队可以门禁整段决策历史而不只是一个文件。支持直接读导出的 `session.json`，CI 可把裁决产物当门禁；看板里也能一键查看同一份审计报告。
- **可选的 URL 证据校验**：`audit --check-urls`（以及 MCP 的 `check_urls`）会对每个被引用的 URL 只抓一次，剥掉标签后检查引文是否真的出现在页面上。默认关闭，且全程有上限（响应 2 MiB、超时 10 秒、最多 3 次重定向、单次最多 20 个 URL），DNS 解析后拒绝私有/回环/链路本地地址，支持主机白名单。结果缓存在会话目录的 `source-check.json`，看板只读缓存、绝不自己联网。`--require-url-sources` 可把“没抓到或没命中”变成门禁失败。
- **可离线校验的证据包**：`magpie-council bundle <session_id> --out receipt.zip` 把 `session.json`、ADR、纪要、审计报告和 SHA-256 清单打成一个文件；`bundle verify receipt.zip --expect-fingerprint SHA256:...` 无需原始数据目录即可逐个校验哈希与 Ed25519 签名。打包时加 `--sign-key` 可给清单本身签名（校验时用 `--require-manifest-signature` / `--expect-manifest-fingerprint`），这样连 `adr.md` 这类派生文件也没法连哈希一起改。
- **硬费用预算**：传入 `--max-cost 0.25`（或 MCP `max_cost_usd`）给整场运行设美元上限。每次付费调用前先按保守上界预留额度；无定价的模型会被排除出选型；下一次调用预留不到额度时立即停止，并落盘已完成的部分，而不是继续超支。
- **可审计裁决台账**：每条主张都带逐字引用，回查指定席位原话并标注最早支撑轮次；裁判给出采纳 / 改写 / 待定，人工可逐条覆盖。每次裁决 / 备注都会追加一条审批记录，包含操作人、时间与来源；台账同步写入 `transcript.md`、`report.html` 与 `claims` CLI。
- **释放每个模型的最强实力**：会话级上下文按**参会最大窗口模型**放开（`deep` 模式最高支持 16 万字符），仅对小窗口席位在单席调用时做 70%/30% 首尾智能裁剪，绝不因木桶效应拖累 1M 大上下文模型。
- **深度原生融入 Magpie**：支持供应商 ID（如 `my-relay`、`workbuddy`、`group`）与**自定义中文显示名**（如 `自建中转`、`商汤小浣熊`）精准匹配；支持 `all_models` 一键拉齐该供应商全部健康模型（最多 12 席）；按席位隔离 `X-Magpie-Session` 并记录 `/v1/magpie/route` 实际路由与故障转移；内置 `400/422` 参数兼容与 `502` 思考预算耗尽自动降档重试。
- **SSE 实时观战台 + 2x 高清长图导出**：在终端或任意 Agent（OMP / Claude Code / Codex / Devin 等）发起的会议，自动出现在 Magpie 侧栏 **议会 / Council** 页面中实时直播每轮进展；支持逐条人工备注与一键下载 ADR，支持在 Magpie 供应商列表**右键直接召开多模型议会**，并内置零外链 Canvas 2D **2x Retina PNG 分享长图**生成器（精简裁决卡 / 完整战报长图，深色 / 浅色海报）。
- **零 CGO 单文件与崩溃安全落盘**：OS 级 `flock` 跨进程防并发写锁、原子 `fsync + rename` 持久化（`session.json` + `transcript.md` + 独立离线 `report.html`）、孤儿进程检测与一键断点续辩。

## 为什么需要「可审计」的议会？

多数 council 产品只负责给出更好的答案，但真实决策的难点不是答案本身，而是：这个结论从哪来、谁签核过、和上一次相比变了什么。

| | Perplexity Model Council | Copilot Researcher | Karpathy 的 llm-council | **Magpie Council** |
| --- | --- | --- | --- | --- |
| 运行位置 | 托管，Max 订阅 | Microsoft 365，Frontier | 本地 Web 应用 | 本地单二进制、MCP、原生侧栏 |
| 模型 | 固定 3 个 | GPT + Claude | 通过 OpenRouter 自配 | Magpie 网关内 3～12 个 |
| 密钥 / 账号 | Perplexity 订阅 | M365 许可 | `OPENROUTER_API_KEY` | 零额外密钥，复用 Magpie 账号 |
| 证据 | 一致 / 分歧摘要 | 各模型报告 + 汇总 | 主席综合 | **逐条主张的逐字引用，回查原文并带轮次溯源** |
| 人工签核 | — | — | — | **逐条采纳 / 改写 / 待定，与裁判原判并存持久化** |
| 审计产物 | — | — | 纪要 | `session.json`、`transcript.md`、`report.html`、`claims` CLI |
| 维护状态 | 商业产品 | 商业产品 | 作者明确不维护 | 持续维护 |

### 其他开源议会

| 项目 | 形态 | 强项 | 相比 Magpie Council 缺什么 |
| --- | --- | --- | --- |
| [hex/claude-council](https://github.com/hex/claude-council)（约 975★） | Claude Code 插件 + Claude Desktop 扩展 | 把同一个问题并行发给多个编码 Agent / 供应商，并排展示答案；Codex specialist 可在独立分支执行任务（实验性） | 只比较答案，不做审计：无逐条证据台账、无采纳 / 改写 / 待定签核、无签名裁决记录 |
| [the-ai-counsel](https://github.com/jacob-bd/the-ai-counsel)（约 167★） | 自托管 Web UI（FastAPI + React） | Council 模式 + 人格顾问辩论；自带 API key 或 OAuth | 无证据校验、无审批历史、无签名 ADR 导出 |

星数为 2026-12-06 扫描的近似值。Magpie Council 以本地二进制、MCP 服务、Magpie 侧栏页与 `npx skills add` Skill 分发；没有托管模式。


## 工作原理

```mermaid
flowchart LR
  U["终端 / Agent (MCP) / Magpie 侧栏"] --> S["Magpie 网关发现与额度选模"]
  S --> R1["阶段 1：独立盲评\n（并行隔离，无相互干扰）"]
  R1 --> R2["阶段 2：匿名交叉质询\n（针对论点互评 + Borda 打分）"]
  R2 -->|达成超多数共识或满轮次| J["阶段 3：裁判终局裁决\n（核心共识 · 未解决分歧 · 行动项）"]
  J --> A["原子落盘 + SSE 实时观战\n（session.json · transcript.md · report.html · 2x 长图）"]
```

## 快速开始

### 1. 编译与安装单文件

```bash
# Apple Silicon macOS（先删除旧文件以保持全新 AMFI inode）
rm -f /opt/homebrew/bin/magpie-council && \
  go build -o /opt/homebrew/bin/magpie-council ./cmd/magpie-council

# Intel macOS / Linux
go build -o /usr/local/bin/magpie-council ./cmd/magpie-council
```

### 2. 接入 Magpie MCP 路由与 Skill（推荐：供所有 Agent 调用）

**最快路径（任意 MCP 客户端，无需 Magpie 资源库）：** 二选一，将输出的 JSON 粘贴进 MCP 客户端。

```sh
# CLI 已在 PATH：
magpie-council mcp-config

# 已有 Node.js/npm，但还没装 CLI：
npx -y magpie-council mcp-config --npx
```

npx 配置默认使用当前发布的软件包；需要复现安装时，可以在配置里固定包版本。真正发起咨询或会议仍需要启动 Magpie 网关，并有至少一个可用模型。[工作流 Skill](skills/magpie-council/SKILL.md) 可选。

在 Magpie 内，只需在资源库添加一次，所有接入 Magpie 的 Agent（**OMP、Claude Code、Codex、Devin、Cursor、Antigravity…**）都能直接开会：

```sh
magpie library mcp add council \
  /opt/homebrew/bin/magpie-council mcp \
  env=MAGPIE_BASE_URL=http://127.0.0.1:3425 \
  call-timeout=300 idle=never
```

配合导入工作流技能（[`skills/magpie-council/SKILL.md`](skills/magpie-council/SKILL.md)），或直接一键导入 MCP + Skill 套装：

```sh
magpie library plugin import /path/to/magpie-council
```

随后在终端直接用自然语言指挥 Agent 即可：

> 「调用 Magpie 供应商 `自建中转` 的所有模型，以 deep 模式针对当前项目的 Bug 隐患、优化点和演进方向开会评审。」

多数会议是从会话中途发起的，而不是从页面：Agent 手上已有上下文，应由它写简报并一步调用
`council_debate`。交接什么上下文、选哪个 preset、什么时候用 `async`、拿到裁决后怎么落地，见
[`docs/agent-usage.zh-CN.md`](docs/agent-usage.zh-CN.md)。

### 3. 安装 Magpie 原生侧栏页面（「议会 / Council」）

```sh
magpie plugin add /path/to/magpie-council/magpie-plugin
```

- 在 Magpie 桌面端与 `magpie web` 左侧栏的「插件」分组中出现 **议会 / Council** 页面。
- 在 Magpie「供应商」列表右键任意供应商，直接点击 **「召开多模型议会」** 即可自动预选该供应商并开启全部健康模型。

### 4. 终端直跑示例（CLI）

```bash
# 查看可用供应商（含自定义中文显示名）、模型、上下文窗口与额度状态
magpie-council providers
magpie-council providers -p "自建中转"

# 跨供应商快速碰撞（订阅额度优先）
magpie-council run -p auto -m fast --cost subscription_first "评估当前存储方案选型"

# 指定供应商全部模型 deep 模式代码评审，并按行号精准传入源码上下文
magpie-council run -p "自建中转" --all-models -m deep --preset code_review \
  --context-file "/abs/path/server.go:1-240,/abs/path/engine.go" \
  "排查并发竞态隐患与高性价比优化点"

# 基于已有会议原班席位追问续辩（或恢复中断会话）
magpie-council run --session <session_id> --follow-up "新增约束：必须零 CGO，重点再辩分歧点 1"

# 查看历史会议、指定轮次原文或离线 HTML 战报路径
magpie-council session --list
magpie-council session <session_id> --transcript --round 2
magpie-council session <session_id> --report

# 打印某场会议的待办结论台账（待定 → 改写 → 采纳）
magpie-council claims <session_id>

# 记录人工裁决；与裁判建议并存持久化
magpie-council claims <session_id> --operator alice --operator-key ~/.config/magpie-council/alice.key \
  --decide C2=approve --decide C3=hold --note "已在预发环境核对"
# verify 同时汇总审批签名覆盖，审批被篡改会直接失败
magpie-council verify <session_id> --expect-fingerprint SHA256:...
# CI 门禁：证据未验证、未签核或签名异常都会退出非零
magpie-council audit <session_id> --require-signature --require-sign-off --require-evidence --min-evidence-ratio 1
magpie-council claims <session_id> --decide C2=          # 清除某条人工裁决

magpie-council claims <session_id> --json

# 生成可直接粘贴的 MCP 客户端配置（本地二进制或 npx）
magpie-council mcp-config
magpie-council mcp-config --npx

# 把一次裁决导出为 ADR（默认 stdout，--out 写文件）
magpie-council export <session_id>
magpie-council export <session_id> --out docs/adr/0001-storage.md

# 对比两次运行：新增/删除/决策变化的主张、共识与建议
magpie-council diff <old_session_id> <new_session_id>

# 查看或修改默认偏好（~/.config/magpie-council/config.json）
magpie-council config show
magpie-council config set mode=deep language=zh

# 独立启动本地观战与归档面板（默认 127.0.0.1:3497）
magpie-council ui --addr 127.0.0.1:3497

# 为慢速推理模型放宽单次调用预算（秒；0 表示沿用配置/默认值）
magpie-council run -m deep --deep-timeout 300 --fast-timeout 120 "审计调度器实现"

# 按显式评分标准裁决（权重为相对值）
magpie-council run --criteria "security=40,performance=30,maintainability=30" "审查这套鉴权流程"

# Best-of-N：每席 3 份开场草稿（每席最多 4 倍调用）
magpie-council run --drafts 3 "为未来五年选一个存储引擎"

# 硬预算：每次付费调用前预留保守上界，预留不到就停止并落盘
magpie-council run --max-cost 0.25 --criteria "security=40,performance=30" \
  "上线前审查这套鉴权流程"

# 签名裁决：生成一次，运行时自动签，之后可独立验证
magpie-council keygen --out ~/.config/magpie-council/ed25519.key
magpie-council run --sign-key ~/.config/magpie-council/ed25519.key "审查这套设计"
magpie-council verify <session_id>

# 带外固定签名密钥（指纹由 keygen 打印）
magpie-council verify <session_id> --expect-fingerprint SHA256:<fingerprint>

# CI 门禁：未签核、证据未验证或签名异常都会退出非零
magpie-council audit <session_id> --require-signature --require-sign-off \
  --require-evidence --expect-fingerprint SHA256:<fingerprint>

# 钉住每个操作人的密钥，并要求至少两人签核
magpie-council audit <session_id> --require-signed-approvals \
  --expect-operator alice=SHA256:... --expect-operator bob=SHA256:... \
  --require-distinct-operators 2

# 按状态清理：先预览，加 --force 才真删（running 默认拒绝）
magpie-council prune --status failed
magpie-council prune --status failed --older-than 48h --force

# 只读诊断：端口、守护进程身份、token、中断会话、孤儿目录
magpie-council doctor            # 加 --json 便于贴进 issue

# 清理崩溃残留的目录（没有 session.json）
magpie-council prune --orphans            # 预览
magpie-council prune --orphans --force    # 执行

# 删除可恢复：会话先移入 .trash，再决定是否真的清掉
magpie-council trash                      # 列出可恢复的删除
magpie-council trash --restore latest     # 恢复最近删掉的那个
magpie-council trash --empty              # 永久清空回收站

# 把团队门禁写成可评审的文件，而不是 CI 里的一长串 flag
magpie-council audit --all --policy .magpie-policy.json --write-policy effective.json
# --explain 会把每个错误码翻成"该敲哪条命令"
magpie-council audit <session_id> --explain

# 批量审计整个归档（团队巡检 / 发布前检查）
magpie-council audit --all --require-signature --require-evidence
magpie-council audit --all --limit 50 --json

# 把当前结果存成基线，之后只对「新增问题」做门禁
magpie-council audit --all --write-baseline .audit-baseline.json
magpie-council audit --all --baseline .audit-baseline.json --fail-on-new

# 直接审计导出的 session.json，不依赖本地数据目录
magpie-council audit --session-file ./session.json \
  --require-signature --require-evidence

# 可选 URL 证据校验：抓取被引页面，确认引文真的在页面上
magpie-council audit <session_id> --check-urls --allow-url-hosts docs.example.com
magpie-council audit <session_id> --require-url-sources   # 没抓到或没命中即失败

# 打一个可离线校验的证据包：裁决 + ADR + 纪要 + 审计 + 已签名清单
magpie-council bundle <session_id> --out receipt.zip --sign-key ~/.config/magpie-council/ed25519.key
magpie-council bundle verify receipt.zip \
  --require-manifest-signature --expect-manifest-fingerprint SHA256:... \
  --expect-fingerprint SHA256:... --expect-policy .magpie-policy.json \
  --html receipt.html   # 生成可独立打开的一页收据：结论、信任状态、问题、修法
```

### 运行中断与孤儿目录

- 看板的「活跃」计数和筛选只包括已保存为 `running` 且检测到持锁的会话。「全部」还显示中断会话和暂未检测到锁的会话。只有未检测到锁、并且 `updated_at` 距今超过 15 秒的快照才显示「运行中断」。
- `doctor` 不创建数据目录、不改会话。`sessions.running` 仍按落盘状态计数；`runner_active` 和 `interrupted` 是其子集，不能相加到总数上。`orphans` 单独统计至少一小时、没有 `session.json`、且未检测到持锁的目录。`prune --orphans` 不加 `--force` 只预览这些目录，不针对已保存的中断会话。
- 「断点续跑（+1 轮）」在已保存的轮次记录后新增一轮，再尝试终局裁决。它不会重跑未完成轮次、补齐原计划的剩余轮次，也不是只补裁决。没有轮次记录时不能续跑。
- 诊断反映检查当时的情况。Unix 使用跨进程建议锁；非 Unix 沿用进程内锁，因此 `doctor` 看不到另一个进程持有的锁。

## MCP 工具与评审场景

### MCP 工具一览（`magpie-council mcp`）

| 工具名 | 作用 | 常用参数 |
| --- | --- | --- |
| `council_providers` | 列出当前可用供应商、自定义显示名、路由组、模型与额度健康度 | `provider`（供应商 ID、显示名或子串） |
| `council_debate` | 发起新会议或基于 `session_id` 追问续辩（支持 12s 进度心跳与 `async: true` 后台执行） | `topic`、`provider`、`all_models`、`seats`、`models`、`mode`、`preset`、`cost_preference`、`context`、`context_files`（支持 `:start-end` 行号区间）、`max_context_runes`、`criteria`、`drafts`、`max_cost_usd`、`session_id`、`follow_up`、`async` |
| `council_session` | 查询运行进度（含活跃锁状态与孤儿恢复指引）或读取终局裁决、`report.html` 路径与完整实录 | `session_id`、`include_transcript`、`round` |
| `council_audit` | 把已落盘的裁决当门禁审：签名与指纹、审批签名覆盖、逐条证据、人工签核、评分完整性；每个错误码附一条修复建议 | `session_id`、`strict`、`require_signature`、`require_sign_off`、`require_evidence`、`require_signed_approvals`、`operator_pins`、`require_distinct_operators`、`require_rubric`、`min_evidence_ratio`、`check_urls`、`require_url_sources`、`explain`、`expect_fingerprint` |

### 深度模式与评审预设

| 模式 / 预设 | 说明 |
| --- | --- |
| `fast`（默认） | 最多 3 轮，精炼结构化输出，自动携带 `X-Magpie-Fallback: 1`，单次调用 60s 超时 |
| `deep` | 最多 5 轮，充分释放推理深度（推理模型 `max_tokens` 最高 16,384，上下文最高 16 万字符），单次调用 150s 超时 |
| `architecture`（默认） | 架构视角 · 红队挑刺 · 工程落地（超过 3 席自动扩展演进、安全、性能、体验、质量等视角） |
| `code_review` | 缺陷与边界 · 可维护性 · 性能与并发 |
| `security` | 红队攻击面 · 权限与隔离 · 容灾与审计 |
| `product` | 用户价值 · 商业与反例 · MVP 与 ROI |

超时预算是默认值而非硬限制：可在 `config.json` 持久化 `fast_timeout_seconds` /
`deep_timeout_seconds`（5–900 秒），或对 `run`、`ui`、`mcp` 传 `--fast-timeout` /
`--deep-timeout`。超时与限流错误会附带可操作提示；供应商回显的密钥在写入会话前会被脱敏。

## 可靠性与公平性

- **单席重试**：会议结束后只重试某个缺席或失败的席位（`POST /api/sessions/{id}/retry`），无需整场重跑。
- **取消运行**：可在看板或通过 `POST /api/sessions/{id}/cancel` 中止进行中的会议。会话以 `cancelled` 保留取消原因；模型超时仍算失败。
- **降级可见**：裁决记录缺席席位、裁判回退、本地降级汇总，以及裁判是否本身是参会席位（`self_judged`），并单独记录裁判费用。
- **裁决证据台账**：裁判为每条结论给出采纳 / 改写 / 待人工裁决、建议措辞与逐字引用；面板标记引用是否能在原席位发言中核对，点击可跳回原文；待人工裁决项必须给出具体问题；待定项优先排列，可按决策或未命中引用筛选，宽屏下引用双栏排列。结论锚点带与发言卡上的 ↳ 徽章把结论与支撑它的轮次双向连接。人工可直接在面板上采纳 / 改写 / 待定，或用 `claims --decide` 记录裁决；人工决定与裁判建议并存持久化，可附备注，台账按最终决策重新排序与计数。同一份台账也会写入 `transcript.md` 与离线 `report.html`，保留人工备注以及裁判与人工的差异；裁判引用具体文件/行或 URL 时，证据还可带 `source` 来源标注。
- **会议时间线**：轮次纵向展开，每个席位节点显示状态、耗时、重试与关联结论 ID，最后是裁判节点；`magpie-council claims [id] [--json]` 可把同一份台账交给人工处理。
- **偏见控制**：不同读取者看到的发言顺序不同且确定；优先使用独立裁判，席位模型只作兜底；裁判提示词要求按证据质量而非篇幅评分。
- **缓存感知成本**：供应商返回缓存命中时，按缓存价格折算费用。

## Magpie 原生侧栏插件

原生插件位于 [`magpie-plugin/`](magpie-plugin)，完整遵循 Magpie 官方 `kind: "page"` 规范：

- **沙箱引导页（`page/index.html` + `page/boot.js`）**：运行在 `connect-src 'none'` 严格沙箱中，无任何内联脚本；通过 `_magpie/bridge.js` 读取主题、语言、插件选项与右键菜单动作，再跳转到 `window.magpie.service`（远程 `magpie web` 反代）或本机 `http://127.0.0.1:3493/`；旧版远程打开时自动展示 SSH 端口转发指引。
- **宿主守护（`index.mjs`）**：OpenCode v1 `export default { id, server }` 规范，自动复用或拉起 `magpie-council ui`，实时排空 `stderr` 防止管道阻塞，并带指数退避自动拉活与端口冲突明确提示。
- **插件选项**（Magpie **插件 › 已安装 › Magpie Council › 选项** 或 `magpie plugin options`）：

```json
{
  "port": 3493,
  "binary": "",
  "gatewayUrl": "",
  "idleTimeout": "20m"
}
```

`idleTimeout` 控制守护进程在「没有请求、也没有打开的页面」之后多久自行退出（默认 `20m`，设为 `0` 表示永不退出）。它通过环境变量传给守护进程，所以旧版二进制会直接忽略它，不会因为不认识的参数启动失败。

## 常用环境变量

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MAGPIE_BASE_URL` | 自动发现 | 显式指定 Magpie 网关地址（优先级高于 `MAGPIE_ADDR` 与 `gateway.json`） |
| `MAGPIE_ADDR` | 由 Magpie 宿主注入 | 网关 `host:port`（在 Magpie 插件宿主及沙箱中自动继承） |
| `MAGPIE_API_KEY` | *(空)* | 可选 Magpie 网关密钥（局域网/远端或受限密钥场景） |
| `MAGPIE_COUNCIL_DATA_DIR` | `~/.local/share/magpie-council/sessions` | 会议持久化目录（`session.json`、`transcript.md`、`report.html`） |
| `MAGPIE_COUNCIL_CONFIG` | `~/.config/magpie-council/config.json` | 终端、MCP 与面板共享的默认配置文件 |
| `MAGPIE_COUNCIL_LANG` | `auto` | 输出语言强制覆盖（`zh` / `en`），优先于 `config.json` |
| `MAGPIE_COUNCIL_ALLOWED_ROOTS` | *(不限)* | 可选冒号分隔允许根目录列表，用于限制 `context_files` 可读取范围 |
| `MAGPIE_COUNCIL_SIGN_KEY` | *(未设置)* | 可选 Ed25519 私钥文件；会话完成后自动签名 |
| `MAGPIE_COUNCIL_OPERATOR` | `$USER` | 审批记录中默认的操作人名称 |
| `MAGPIE_COUNCIL_OPERATOR_KEY` | *(未设置)* | 可选 Ed25519 私钥，为每条审批签名并绑定当时的结论内容 |
| `MAGPIE_COUNCIL_BIN` | 自动探测 | 显式指定供 `magpie-plugin/index.mjs` 启动的可执行文件路径 |

## 数据隐私与安全边界

- **零远端上报、零私有凭证存储**：不注册任何供应商、不保存上游 API Key、无任何遥测；所有推理请求仅发往你配置的本地 Magpie 网关。
- **零桥接读取权限**：`magpie-plugin/package.json` 明确声明 `"permissions": []`，插件页面不读取任何敏感 Magpie 桥接数据。
- **带外固定签名密钥**：`verify` 不把会话内嵌的公钥当作信任根。传入 `--expect-fingerprint SHA256:...`（或 `--expect-public-key`）即可要求密钥与你另行保存的指纹一致；被整体重写并换钥匙重签的 `session.json` 会直接报指纹不匹配而失败。
- **本地服务纵深加固（`127.0.0.1:3497`）**：
  - 校验回环 `Host` 头（`127.0.0.1`、`localhost`、`::1`、`*.localhost`），抵御 DNS 重绑定攻击；
  - 所有 JSON API、SSE 实时流与 HTML 战报均由 256-bit `X-Council-Token`（`0600` 原子生成）鉴权，且 `GET /` 响应带 `Cache-Control: no-store`、无宽松 CORS；
  - 拒绝未鉴权的跨域与 `Sec-Fetch-Site: cross-site` 请求，同时兼容 `magpie web` 同源反向代理；
  - 统一设置 `Referrer-Policy: no-referrer` 与 `X-Content-Type-Options: nosniff`。
- **服务端文件读取安全**：`context_files` 在 Unix 下以 `O_NONBLOCK` + `fstat` 常规文件校验打开（防止 FIFO/设备阻塞），截断前检测 NUL 二进制文件，严格按 UTF-8 字符边界切分，并配合 `MAGPIE_COUNCIL_ALLOWED_ROOTS` 防止软链接逃逸。

## 适用范围与说明

- **为何工具走 stdio MCP 而非插件 `tool` 钩子**：Magpie 插件 `tool` 钩子存在 **55 秒硬超时**且无进度心跳；采用 stdio MCP 可稳定支撑多分钟的 `deep` 深度多轮辩论与 12s 心跳保活，同时避免在 Magpie 资源库里产生重复工具服务。
- **默认端口选择**：页面插件默认使用 `3493`（`3497` 是 `@magpie-community/page-amp-usage`，`page-window-warmup` 用 `3492`、`page-usage-tree` 用 `3494`、`page-harnessweight` 用 `3496`）；`magpie-council ui` 独立运行时的默认端口是 `3497`。如有冲突可在插件选项中随时修改 `port`。
- **提示「暂未连上 127.0.0.1:3493」**：先跑一次 `magpie-council doctor`——它会打印守护进程的版本 / 协议 / pid / 实例、token 文件权限、网关地址和孤儿目录。页面插件拉起的守护进程独立于 Magpie 的插件宿主存活，关闭窗口不应该把它带走。若仍出现该提示，先 `curl http://127.0.0.1:3493/api/health`（应返回 `"service":"magpie-council"`）；没有响应就手动跑一次 `magpie-council ui --addr 127.0.0.1:3493` 确认二进制可用，再到 Magpie 里把插件关掉重开。端口被别的插件占用也会显示同样页面，可对照上面的默认端口表。
- **额度消耗**：每次开会都会通过你的 Magpie 网关向所选模型发送真实的对话补全请求并消耗对应额度。

## 本地开发与验证

```bash
go vet ./...
go test -race -count=3 ./...
node --test internal/webui/dashboard.test.mjs
go build -o ./bin/magpie-council ./cmd/magpie-council
node --check magpie-plugin/index.mjs magpie-plugin/page/boot.js npm/bin/magpie-council.js
```

发布到 MCP Registry、npm、`magpie library plugin import` 或提交至 `magpie-community/plugins` 的完整步骤，请参阅 [`PUBLISHING.md`](PUBLISHING.md)。

## 许可证

MIT © 2026 magpie-council contributors，详见 [`LICENSE`](LICENSE)。
