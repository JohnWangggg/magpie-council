---
name: magpie-council
description: Run an auditable multi-model council for decisions that are expensive to get wrong — architecture trade-offs, hard bugs, security audits, product direction. Use when the user says "council this", "second opinion", "开个议会", "多模型评审", or when a single model's answer is not trustworthy enough. Requires the magpie-council MCP server and a local Magpie gateway.
---

# Magpie Council · 多模型论证规范

> 安装 Skill：`npx skills add JohnWangggg/magpie-council --skill magpie-council`
> 接入 MCP：`magpie-council mcp-config` 生成客户端配置；或直接用 `npx -y magpie-council mcp`。
> 触发词：`council this` / `second opinion` / `开个议会` / `多模型评审`。

0. **默认在会话中途开会，不要让用户去插件里手动发起**：
   - 当对话已经推进到「需要拍板」的点（方案取舍、病因不明、安全/性能取舍、路线图），直接由你组织会议：把本次会话**已核实**的现状写成 `topic` + `context`，用 `context_files` 指向承载该决策的 1–3 个文件（绝对路径 + `:start-end` 行号），一次调用 `council_debate` 完成发起。
   - `deep` 或席位 ≥4 时传 `async: true` 拿 `session_id`，再用 `council_session` 轮询，避免阻塞当前会话。
   - 判断值不值得开会：查资料、单文件改动、本地可验证的事不开；「选错很贵」或存在真实分歧才开。
   - 完整操作手册（好上下文清单、preset 选择、CLI 等价命令、常见误区）见 `docs/agent-usage.zh-CN.md`。

1. **先读项目再开会（严禁让参会模型盲猜）**：
   - 当用户要求针对某个项目的 Bug、优化点或发展方向开会时，先由你（宿主 Agent）快速扫描项目结构、核心代码、README 或关键变更，将真实架构、核心逻辑与已知问题整理为清晰的 `context`（系统会按参会模型的真实 `context_window` 自适应放开上下文上限，最高支持 deep 模式 16 万字符；小窗口模型在单席调用时自动首尾 70%/30% 智能裁剪，不会拖累大窗口模型）。
   - 如需参会模型直读关键源码或设计文档，通过 `context_files` 传入**绝对路径**数组（因共享 MCP 进程不在项目工作目录下运行，禁止传相对路径）；支持按需精确指定行号区间（例如 `/abs/path/server.go:100-350`），也可用 `max_context_runes` 显式覆盖字符预算。
2. **精准匹配供应商与参会规模**：
   - `provider` 同时支持 Magpie **供应商 ID**（如 `my-relay`、`workbuddy`、`group`）与**自定义显示名**（如 `自建中转`、`商汤小浣熊`），以及跨供应商异构 `auto`。
   - 若用户明确说“用该供应商的**所有模型** / 全部模型开会”，务必传入 `all_models: true`（最多自动拉齐 12 个健康模型并行匿名论证）；若指定具体席位数，传 `seats: N`。
   - 不确定名称时先调用 `council_providers`（会同时返回 Provider ID 与 Display Name），严禁编造模型名。
3. **选择模式与评审场景**：
   - 快速碰撞与日常评审：`mode: "fast"`（默认，3 轮以内）；深度架构/路线图/项目全局复盘：`mode: "deep"`（最多 5 轮，充分释放推理深度，不限死字数）。
   - 按议题类型选 `preset`：`architecture`（默认，含演进路线图）、`code_review`（Bug 与代码优化）、`security`（安全审计）、`product`（产品与业务方向）。
   - 如果用户给了硬性验收标准（安全、性能、成本、可维护性等），传 `criteria`（如 `security=40,performance=30,maintainability=30`），裁判会逐项打分并说明依据，避免“看起来都对”。
   - 只有“选错很贵”且用户接受成本时，才传 `drafts: 2` 或 `drafts: 3` 做 Best-of-N；每席调用量约为 N+1 倍，不要默认开启。
4. **长会议异步模式与状态跟进**：
   - 当参会模型数 >= 4 或 `mode: "deep"` 时，优先传 `async: true` 立即拿到 `session_id`，随后定时调用 `council_session(session_id)` 轮询直到状态变为 `completed`，避免客户端单次工具调用超时。
   - 把裁决写进 PR、发布说明或决策记录前，先调 `council_audit(session_id, require_signature=true, require_sign_off=true, require_evidence=true, expect_fingerprint="SHA256:...")`；`ok=false` 就当门禁失败，不要继续。
   - 若用户对终局裁决有新约束或想针对某个分歧点继续深挖，调用 `council_debate(session_id, follow_up)` 原班席位追问续辩。
5. **输出落地**：
   - 会议完成后，向用户简明汇报：参会模型阵容、核心共识、未解决分歧与可执行行动项，并附上持久化战报 `report.html` 路径；如用户要求直接修复，再基于裁决逐项评估并动手验证。
   - 涉及关键主张时，用 `magpie-council claims <session_id>` 复核证据台账：逐字引用是否命中、哪些主张待人工确认；必要时用 `--decide C1=approve --note "..."` 记录人工裁决。
