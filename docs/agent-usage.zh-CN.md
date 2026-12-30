# 在 Agent 会话中途召开多模型议会

大多数会议并不是从「议会」页面发起的，而是从工作现场发起的：终端里的编码 Agent（Claude Code、Codex、OMP、Cursor、Devin、Antigravity…）正和你一起排查问题，发现了一个值得多方论证的决策点，它应当带着**已经建立好的上下文**去开会，而不是让你另开一个页面重新描述一遍。

这篇文档就是这条路径的操作手册。侧栏页面负责观看、分享与回放，不是开会的前置条件。

## 四种入口

| 入口 | 适用 | 一次性成本 |
| --- | --- | --- |
| **MCP 工具** `council_debate` / `council_session` / `council_audit`（推荐） | Agent 会调工具，且它手上已经有本次会话的上下文，一次调用即可开会 | 注册一次 |
| **Magpie 插件工具** `<插件短名>_debate` | Agent 已经接入 Magpie（走 `/mcp/magpie/tools`），不想再单独配 MCP | 只需安装 Magpie Council 插件 |
| **CLI** `magpie-council run` | 没有 MCP、写脚本或 CI/无人值守 | 二进制在 `PATH` |
| **侧栏页面**（议会 / Council） | 看 SSE 实时进度、回看历史、导出 2x PNG、续跑被中断的会议 | `magpie plugin add` |

只需在 Magpie 资源库注册一次，接入 Magpie 的 Agent 都能开会：

```sh
magpie library mcp add council \
  /opt/homebrew/bin/magpie-council mcp \
  env=MAGPIE_BASE_URL=http://127.0.0.1:3425 \
  call-timeout=300 idle=never
```

工具名是 `council_providers`、`council_debate`、`council_session`、`council_audit`（部分宿主会加前缀，例如 `mcp__council__council_debate`）。

## 会话中途开会的六步

1. **先判断值不值得开会**：适用于判断型且有分歧的决策——方案取舍、原因不明但线索多条的问题、安全评审、路线图权衡。查资料、改单文件、本地可验证的事不值得；一场会要多次模型调用，把成本花在「选错很贵」的地方。
2. **让 Agent 写简报，而不是让你重述**：它已经读过代码，让它把**核实过的事实**压成 `context`（现状、发现、已试过的方案、约束、要裁决的问题），再用 `context_files` 指向绝对路径与精确行号。绝不要「盲开会」：前提错了，会议只会更自信地错。
3. **按问题类型选 preset**：`code_review`（为何坏/该优化什么）、`security`（威胁建模）、`architecture`（结构与演进）、`product`（范围与优先级）；单次工作内的决定用 `fast`，不可逆的决定用 `deep`。
4. **开完就继续干活**：`deep` 或席位 ≥4 时传 `async: true`，立刻拿 `session_id`，之后用 `council_session(session_id)` 轮询，避免单次工具调用被长时间占用。
5. **交给别人或写进决策记录前，先过审计门禁**：用 `council_audit(session_id, require_signature=true, require_sign_off=true, require_evidence=true, expect_fingerprint="SHA256:...")` 检查签名、指纹、审批签名、逐条证据与签核。`ok` 为 false 或 CLI 退出非零时可当 CI 门禁；裁决以 `session.json` 产物传递时用 `magpie-council audit --session-file session.json`，不依赖本地数据目录。
6. **把裁决落回当前会话**：向用户汇报共识、未解决分歧、行动项，附上 `report.html` 路径；若某个分歧重要，用 `follow_up` 让原班席位续辩。之后可在侧栏页面回看归档。

### 可直接粘贴给 Agent 的话术

```text
我们刚遇到 <决策点/发现>。在拍板之前，用 magpie-council 开一场会：

- 议题：<一句话说清要决定什么>
- preset：code_review | security | architecture | product
- 模式：fast（默认） | deep
- 席位：3（默认）
- 供应商：auto
- context：把本次会话里你**核实过**的内容压成简报——现状/行为、失败或风险、已试过的做法、
  约束（版本、兼容性、不新增依赖）、以及需要裁决的具体问题。不要贴整个仓库。
- context_files：承载该决策的 1-3 个文件，用绝对路径加行号区间。

跑完后轮询到 completed，然后汇报：参会阵容、共识、分歧、行动项、report 路径。
```

英文版话术见 [agent-usage.md](agent-usage.md)。

### 什么算「好上下文」

- **已核实的状态**，而非意图：现在的代码怎么跑、在哪个文件。
- **决策本身**，且措辞要让两位讲理的工程师可能给出不同答案。
- **能否决答案的约束**：语言版本、平台、不新增依赖、延迟/成本预算、向后兼容。
- **已有证据**：失败的命令、堆栈、基准数字、两个候选方案。
- **明确禁区**：不要重写模块、不要提迁移、不要忽略期限。

`context_files` 支持 `path/to/file.go:100-350` 行号区间，并在多文件间分配预算；设置 `MAGPIE_COUNCIL_ALLOWED_ROOTS` 后只允许读取这些根目录，Agent 的工作目录相对路径不会生效——一律传绝对路径。

## 等价的 CLI 用法

```bash
# 一次性：带简报与精确行号
magpie-council run -p auto -m fast --preset code_review \
  --context "正在 X 与 Y 之间取舍，因为 Z；约束：…" \
  --context-file "/abs/src/engine.go:120-260,/abs/src/server.go" \
  "哪个改动更安全？它会在什么情况下崩？"

# 机器可读：完整会话 JSON（id、轮次、裁决、report 路径）
magpie-council run -json "…" > session.json

# 原班席位续辩，追加新约束
magpie-council run --session <session_id> --follow-up "新约束：禁用 CGO；继续追分歧 #1"

# 事后检查
magpie-council session --list
magpie-council session <session_id> --transcript --round 2
magpie-council session <session_id> --report
```

`run` 的进度写 stderr，裁决摘要写 stdout。

## 关键参数

| 参数 | 建议 |
| --- | --- |
| `provider` | 要异构就 `auto`；同一供应商内部对比就传 ID 或显示名。名字不确定先调 `council_providers`，不要臆造模型名。 |
| `mode` | `fast` 默认上限 3 轮；`deep` 默认上限 5 轮，上下文与输出预算更大。`max_rounds` 可设为 1～8。 |
| `preset` | `architecture` / `code_review` / `security` / `product` 决定的是席位人设，不是文风。 |
| `seats` / `all_models` | 默认 3 席；`all_models: true` 拉齐该供应商下全部健康模型（≤12）。 |
| `async` | `deep` 或 ≥4 席时建议开启，返回 `session_id` 而不是占住调用。 |
| `cost_preference` | `balanced`、`subscription_first`、`cheapest`、`quality`。 |
| `max_context_runes` | 确认源码重要度后显式覆盖自动预算。 |

## 常见误区

- **盲开会**：只有议题没有核实过的上下文，是最常见的浪费。
- **倒仓库**：整目录塞进去，每个席位只能略读；用 1-3 个带行号的文件加简报。
- **preset 选错**：拿 `architecture` 去问限流 bug，只会得到路线图建议。
- **阻塞会话**：`deep` 同步调用会让 Agent 卡几分钟；用 `async`。
- **忽略分歧**：裁决里列出的未解决分歧，正是应该 `follow_up` 而不是直接服从多数的理由。
