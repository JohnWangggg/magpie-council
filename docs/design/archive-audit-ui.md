# 归档健康 · Archive Health — UI 设计稿

> 状态：设计稿（只改 `internal/webui/dashboard.html` + `internal/webui/server.go`，无框架、无构建、无 npm 依赖）
> 关联：`internal/debate/batch.go`（`BatchReport` / `BatchEntry`）、`cmd/magpie-council/audit.go`（`--all`）、`internal/webui/dashboard.html`（`#auditPanel` 单会话审计）

---

## 0. 先读：三个会决定成败的事实

在动手之前先把这三条钉死，否则实现出来会「能用但没人信」。

**① 现有单会话审计是「按会话画像」定策略的，`AuditBatch` 不是。**

`handleSessionAudit`（server.go:641）这样建策略：

```go
debate.AuditPolicy{
    Strict:         strict,
    RequireRubric:  len(sess.Criteria) > 0,   // ← 逐会话开关
    RequireSignOff: false,
    URLSourceChecks: urlMatches,              // ← 逐会话缓存
    ...
}
```

`debate.AuditBatch(sessions, policy)` 只接受**一个** policy，`RequireRubric` 无法逐会话。如果直接用 `AuditBatch` 并把 `RequireRubric` 固定为 `false`，就会出现：

> 同一个会话，在「归档健康」里是 **通过**，点进去打开单会话审计面板却变成 **不通过**（因为它有 rubric 但没打分）。

这是本设计里最容易被做错、而且最伤信任的一点，**没有之一**。操作员一旦发现两个入口对同一会话给出不同结论，整个审计功能就废了。

**结论：新建的 archive handler 必须逐会话调用 `debate.AuditSession`，自己拼 `BatchReport`，不要复用 `AuditBatch`。** 见 §6 第 4 条。这样同时也免费拿到逐会话的 URL 缓存对齐。

**② `store.List(limit)` 会返回 `running` 会话，而 running 会话 100% 审计失败。**

`internal/debate/audit.go:106` 起：

```go
if sess.Status != SessionCompleted {
    report.add("session_not_completed", AuditError, "", ...)
}
if sess.Verdict == nil {
    report.add("no_verdict", AuditError, "", "session has no verdict")
}
```

所以只要看板上有正在跑的辩论，「归档健康」就会常亮「N 个失败」。操作员点进去 → 跳到一个还在跑的会话 → 单会话面板红着 — 而他什么都没做错。

**结论：UI 只统计 `completed` + `failed`；`running` 单独计入「已跳过 N 个进行中的会话」并**不**算失败。** 见 §4.1。

**③ `--radius` 在 `:root` 里根本没定义。**

```bash
$ grep -c -- '--radius:' internal/webui/dashboard.html
0
$ grep -n 'var(--radius)' internal/webui/dashboard.html
415:  .audit-panel  { ... border-radius: var(--radius); ... }
419:  .audit-metric { ... border-radius: var(--radius); ... }
```

`var()` 解析失败 → 该属性按 initial 值处理 → `border-radius: 0`。也就是说**今天现有的审计面板是直角**，不是设计意图。

**结论：本设计要「复用 `--radius`」，前提是它先被定义。** 在 `:root` 与 `:root[data-theme="light"]` 各加一行 `--radius: 12px;`。副作用是 `.audit-panel` / `.audit-metric` 终于会变成圆角（这是修 bug，不是改设计），需在 PR 里说明。

---

## 1. 信息架构

### 1.1 位置

入口放在**左侧栏会话列表正上方**，即 `.rail-head` 内部、`.rail-filters` 之后、`.rail-list` 之前：

```
┌──────────────────────────┐
│ [🔍 搜索会话…        ]   │  ← .search-input
│ [ 全部 | 进行中 | 已完成 ]│  ← .rail-filters
│ ┌──────────────────────┐ │
│ │ ⊕ 归档健康     11/14 │ │  ← 新增 .archive-entry  ★
│ └──────────────────────┘ │
├──────────────────────────┤
│ ● 存储选型复审           │  ← .rail-list（既有）
│   qwen · deep · 12m      │
│ ● 幂等键设计             │
└──────────────────────────┘
```

**为什么在列表上方而不是顶栏：** 顶栏（`.top-actions`）已经被「语言 / 主题 / 新建 / 设置」占满，而且那些是**全局偏好**；「归档健康」是**对下方这一列会话的批量体检**，语义上属于列表的头部。放在列表上方，视线从「会话」→「这些会话的整体健康」是自然的向下延伸。

### 1.2 形态：覆盖层，不是新页面

明确选择 **overlay / dialog**，理由：

| 方案 | 代价 | 结论 |
| --- | --- | --- |
| 新页面 / 新路由 | 破坏单文件、单 HTML 现状。要么加 `?view=archive` 的分支渲染（污染 `renderStage`），要么加第二个 HTML 文件（多一个 embed + 一套重复 CSS 变量） | ✗ |
| 侧栏内联展开（像 `#auditPanel`） | 282px 宽，装不下「会话 + 错误数 + 警告数 + 相对时间」四列 | ✗ |
| **覆盖层** | 复用现成的 `.modal-backdrop` / `.modal`，零新依赖；关闭即回到原位，不丢失当前选中的会话 | ✓ |

覆盖层还有一个隐性好处：它是**暂时性的检查动作**，不是导航目的地。用户看完就关，不该产生 history 记录。

### 1.3 层级关系

```
z-index 25  drawer-backdrop（移动端侧栏）
z-index 40  .modal-backdrop（cfgModal / runModal / shareModal）
z-index 45  .modal-backdrop#archiveModal   ★ 新增，压在其它 modal 之上
z-index 50  （保留）
```

### 1.4 入口的状态徽标

入口是「按钮 + 可选徽标」。徽标**不在页面加载时请求**——那会给首屏加一个 30 次审计的请求。规则：

- 首次打开前：只有图标 + 文字，无徽标。
- 成功取数后：显示 `11/14`（通过/总数），并带 `title` 说明数据时间（`生成于 2 分钟前`）。
- 数据超过 5 分钟：徽标保留但降为 `--muted`，提示已过期。
- 取数失败：徽标保持上次值，不加红点（失败的是网络，不是归档）。

---

## 2. 线框图

### 状态 A — 全通过

```
┌────────────────────────────────────────────────────────────────────────┐
│  归档健康 · Archive health                        生成于 2 分钟前   ✕  │
│ ──────────────────────────────────────────────────────────────────────│
│  ┌──────────────┬──────────────┬──────────────┬──────────────┐         │
│  │ 会话         │ 通过         │ 失败         │ 警告         │         │
│  │ 14           │ 14 ✓         │ 0            │ 3            │         │
│  └──────────────┴──────────────┴──────────────┴──────────────┘         │
│                                                                        │
│   ✓  全部 14 个已完成会话都通过审计。                                   │
│      All 14 completed sessions passed.                                 │
│                                                                        │
│   ▸ 查看全部会话 (14)                                   ← <details>    │
│                                                                        │
│ ──────────────────────────────────────────────────────────────────────│
│  在终端复核   magpie-council audit --all --limit=30        [ 关闭 ]   │
└────────────────────────────────────────────────────────────────────────┘
```

要点：
- 全通过时**不列**通过会话的明细，只给一句结论 + 折叠的 `<details>`。审计通过是「无事件」，不该占用注意力。
- 「警告 3」即使全通过也照常显示——警告的中性语义见 §3.3。
- 终端复核命令给的是 `--all --limit=30`，和覆盖层取数口径一致，避免「网页说 14 条，命令行说 47 条」。

### 状态 B — 有失败

```
┌────────────────────────────────────────────────────────────────────────┐
│  归档健康 · Archive health                                  生成于 刚刚 ✕ │
│ ──────────────────────────────────────────────────────────────────────│
│  ┌──────────────┬──────────────┬──────────────┬──────────────┐         │
│  │ 会话         │ 通过         │ 失败         │ 警告         │         │
│  │ 14           │ 11           │ 3 ⚠          │ 6            │         │
│  └──────────────┴──────────────┴──────────────┴──────────────┘         │
│                                                                        │
│  3 个会话未通过   已跳过 2 个进行中的会话              ← 计数说明        │
│  ┌──────────────────────────────────────────────────────────────────┐  │
│  │ ⚠ 存储选型复审                          2 错误 · 1 警告      ›   │  │
│  │   20260214-1015-a3f1 · completed · 12 分钟前                     │  │
│  ├──────────────────────────────────────────────────────────────────┤  │
│  │ ⚠ 幂等键设计                            1 错误              ›   │  │
│  │   20260213-2207-b8e2 · completed · 昨天                          │  │
│  ├──────────────────────────────────────────────────────────────────┤  │
│  │ ⚠ nightly-eval-2093                     3 错误              ›   │  │
│  │   20260212-0300-77c1 · failed · 2 天前         无裁决，不可审计   │  │
│  └──────────────────────────────────────────────────────────────────┘  │
│                                                                        │
│   ▸ 全部通过的会话 (11)                                                │
│                                                                        │
│ ──────────────────────────────────────────────────────────────────────│
│  在终端复核   magpie-council audit --all --limit=30        [ 关闭 ]   │
└────────────────────────────────────────────────────────────────────────┘
```

要点：
- **失败列表整体可点击**（`›` 是明确的「会跳走」暗示），点任意一行 → 关覆盖层 → 切到该会话 → 自动打开它的单会话审计面板。
- `failed` 状态且 `verdict == nil` 的行**仍然可点**（跳过去看现场），但不能自动开审计面板，右侧用 `--muted` 注明「无裁决，不可审计」。这堵住了 §0① 之外的一个 Silent no-op：`auditBtn` 只在 `s.verdict` 存在时才渲染（dashboard.html:2844），没裁决的会话根本没有按钮，`auditBtn.click()` 会静默失败。
- 「已跳过 2 个进行中的会话」是**必要的诚实**。不写这行，用户会拿覆盖层的 14 和侧栏的 16 做比较，然后怀疑数字。

### 状态 C — 加载中 / 空 / 错误

**C1 加载中**（取数进行，含骨架）：

```
┌────────────────────────────────────────────────────────────────────────┐
│  归档健康 · Archive health                                         ✕  │
│ ──────────────────────────────────────────────────────────────────────│
│  ┌──────────────┬──────────────┬──────────────┬──────────────┐         │
│  │ ▓▓▓▓▓▓▓      │ ▓▓▓▓▓▓▓      │ ▓▓▓▓▓▓▓      │ ▓▓▓▓▓▓▓      │         │
│  │ ▓▓▓▓         │ ▓▓▓▓         │ ▓▓▓▓         │ ▓▓▓▓         │         │
│  └──────────────┴──────────────┴──────────────┴──────────────┘         │
│                                                                        │
│   ▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓          ← .skel-line    │
│   ▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓                                           │
│                                                                        │
│   正在审计 30 个会话…                                                  │
│   Auditing 30 sessions…                                                │
└────────────────────────────────────────────────────────────────────────┘
```

- 骨架复用现有 `.skel-line`（含 `@keyframes shimmer`，且已被 `prefers-reduced-motion` 全局降级）。
- 4 个 `.audit-metric` 占位用 `.skel-line` 的渐变块，**保持和真实布局完全一致的尺寸**，避免取数完成时页面跳动。
- 加载中 `✕` 与 Esc 始终可用 —— 30 个会话的审计在慢盘上可能要几秒，必须允许取消。

**C2 空（归档里没有可审计会话）**：

```
┌────────────────────────────────────────────────────────────────────────┐
│  归档健康 · Archive health                                         ✕  │
│ ──────────────────────────────────────────────────────────────────────│
│                                                                        │
│                        ◱                                               │
│              归档里还没有会话                                          │
│              No sessions in the archive yet                            │
│                                                                        │
│              跑一次 magpie-council run 之后再来检查                     │
│              Run magpie-council run, then check back.                  │
│                                                                        │
│                          [ 关闭 ]                                      │
└────────────────────────────────────────────────────────────────────────┘
```

**C3 错误（请求失败）**：

```
┌────────────────────────────────────────────────────────────────────────┐
│  归档健康 · Archive health                                         ✕  │
│ ──────────────────────────────────────────────────────────────────────│
│   ⚠  审计请求失败                                                      │
│      Audit request failed                                              │
│                                                                        │
│      HTTP 500 · store: permission denied                               │
│      （等宽字体，`--muted`，可选中复制）                                │
│                                                                        │
│      [ 重试 ]                                        [ 关闭 ]          │
└────────────────────────────────────────────────────────────────────────┘
```

错误态的原始信息必须**可选中复制**——操作员要把它贴进 issue。

---

## 3. 视觉规范

### 3.1 复用清单（不要新建任何颜色）

| 用途 | 变量 | 定义位置 |
| --- | --- | --- |
| 对话框 / 行背景 | `--card` | `:root` ✓ 已定义 |
| 对话框描边 | `--line-strong` | ✓ |
| 行分隔、内框 | `--line` | ✓ |
| 次级文字、标注、命令 | `--muted` | ✓ |
| 通过 | `--ok-fg` | ✓（light 主题会重映射为 `#065f46`） |
| 失败 | `--warn-fg` | ✓（light 主题 `#92400e`） |
| 焦点环 | `--focus-ring` | ✓ |
| 遮罩 | `rgba(0,0,0,0.52)` + `backdrop-filter: blur(3px)` | 沿用 `.modal-backdrop` |
| 阴影 | `--shadow` | ✓ |
| 圆角 | `--radius` | ✗ **未定义，需补 `--radius: 12px`**（见 §0③） |
| 通过底色 | `color-mix(in srgb, var(--ok) 7%, var(--card))` | 沿用 `.pill.ok` |

**零新增色值。** 整个覆盖层只用到上面这些 token。

### 3.2 尺寸 / 字号 / 间距

沿用现有刻度（主体 `13.5px/1.65`，`h3` 14px，`.modal-head h3` 15px，度量标签 10.5px）。

| 元素 | 规格 | 依据 |
| --- | --- | --- |
| 对话框宽度 | `max-width: 720px`；`width: 100%` | 同 `.modal.share-modal` |
| 对话框内边距 | `20px 22px` | 沿用 `.modal` |
| 对话框最大高 | `84vh`，body 区独立滚动 | `.modal` 是 88vh，留一点呼吸 |
| 标题 | `15px / 600` | 同 `.modal-head h3` |
| 标题副文本（生成时间） | `11px / --muted`，`font-variant-numeric: tabular-nums` | 同 `.sess-meta` |
| 汇总栅格 | `.audit-grid`：`repeat(4, minmax(0,1fr))`，`gap: 8px`，≤720px 转 2 列 | **直接复用，零改动** |
| 度量卡 | `.audit-metric`：`padding: 7px 9px`，`radius: var(--radius)` | **直接复用** |
| 度量标签 | `10.5px`，`uppercase`，`letter-spacing: .05em`，`--muted` | 复用 |
| 度量数值 | `13px / 600`，`margin-top: 2px` | 复用 |
| 失败行 | `padding: 9px 11px`，`radius: 8px`，`gap: 6px` | 对齐 `.sess-item`（9/11/10px）与 `.btn`（8px） |
| 失败行标题 | `12.5px / 500`，单行 `text-overflow: ellipsis` | 介于 `.sess-topic`(13) 与 `.btn`(12) |
| 失败行元信息 | `11px / --muted`，`tabular-nums` | 同 `.sess-meta` |
| 行间间距 | `6px` | |
| 分组标题（`<details>` summary） | `11.5px / --muted`，`cursor: pointer` | 同 `.seg-btn` |
| 分组上下留白 | `margin: 14px 0 8px` | |
| 页脚 | `margin-top: 16px`，`padding-top: 12px`，`border-top: 1px solid var(--line)` | 同 `.seat-foot` 语言 |
| 徽标 | `11px`，`tabular-nums`，`padding: 1px 6px`，`radius: 999px` | 同 `.pill` 缩小版 |

### 3.3 颜色语义（强制）

| 语义 | 色 | 用在哪 | 不用在哪 |
| --- | --- | --- | --- |
| **通过** | `--ok-fg` | 「通过」数值、✓、全通过文案 | 不用整个背景铺绿 |
| **失败** | `--warn-fg` | 「失败」数值、失败行左侧 `⚠`、行描边 | **不用 `--danger`** |
| **警告** | `--muted` | 「警告」数值、警告计数 | 警告不是错误，不上色 |
| **中性** | `--muted` | 元信息、命令、加载文案、跳过说明 | |

> **失败为什么用 `--warn` 而不是 `--danger`：** 现有单会话审计已经这么定了（`.audit-bad { color: var(--warn-fg); }`）。审计失败是「归档有质量问题，需要人看一眼」，不是「系统出故障了」。`--danger` 在这个产品里留给删除会话、取消运行这类破坏性动作。两个入口必须同一套语义。

失败行不加底色；只加 `1px solid color-mix(in srgb, var(--warn) 30%, var(--line))` 的描边 + `⚠` 图标。避免整块黄色让人以为出了大事。

**对比度：** `--warn-fg` 在 `--card` 上 dark ≈ 9.6:1，light ≈ 6.4:1，均过 WCAG AA（4.5:1）。`--ok-fg` 在 `--card` 上 dark ≈ 8.9:1，light ≈ 5.9:1，同样通过。不要给这两个色加 `opacity`，否则可能跌破 4.5。

### 3.4 图标

不引图标库。只用两种来源：

1. **文本字符**（页面已在用 `✓ ⚠ ✕ ✎ ↳ ›`）：行尾 `›`、提示 `⚠`、关闭 `✕`。
2. **内联 SVG**（14×14，`stroke="currentColor"`，`stroke-width="1.6"`，`fill="none"`）——仅用于看不到合适字符的两处：侧栏入口图标、空状态图标。

```html
<!-- 侧栏入口：归档 + 勾 -->
<svg width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor"
     stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
  <path d="M3 2.5h7.5L13 5v8.5H3z"/><path d="M5.5 9l1.8 1.8L10.5 7.4"/>
</svg>
```

所有装饰性图标一律 `aria-hidden="true"`，语义由相邻文本或 `aria-label` 承担。

---

## 4. 交互细节

### 4.1 打开时如何取数

**新增只读接口**（见 §6 第 3–4 条）：

```
GET /api/audit/archive?limit=30&lang=zh
X-Council-Token: <s.apiToken>
```

- 挂 `s.withAPIAuth(...)`，与 `/api/sessions`、`/api/audit` 同一条鉴权路径。前端用已有的 `apiFetch()`（dashboard.html:2047），它已经会自动带上 `X-Council-Token`。
- `limit`：默认 **30**，钳制 `1..200`。默认值与终端 `audit --all --limit=30` 一致。
- 方法：只接受 `GET`，其它返回 405。

**取数口径（关键）**：

```go
sessions, _ := s.store.List(0)          // 全量、已按 CreatedAt desc 排序
auditable := filter(sessions, func(s) bool {
    return s.Status == debate.SessionCompleted || s.Status == debate.SessionFailed
})
skippedRunning := count(sessions, running)
auditable = auditable[:min(limit, len(auditable))]
```

然后**逐会话** `debate.AuditSession`（不要 `AuditBatch`，理由见 §0①），并把每条的 URL 缓存一并读入，让结论与点进去看到的单会话面板严格一致：

```go
urlMatches, urlErrors := loadCachedSourceChecks(s, sess.ID)   // 同 handleSessionAudit
report := debate.AuditSession(sess, debate.AuditPolicy{
    Strict:          strict,
    RequireRubric:   len(sess.Criteria) > 0,   // ← 逐会话
    RequireSignOff:  false,
    URLSourceChecks: urlMatches,
    URLSourceErrors: urlErrors,
})
```

**响应体（瘦身投影，不要内嵌完整 `report`）**：

```json
{
  "generated_at": "2026-02-14T09:12:33Z",
  "limit": 30,
  "scanned": 14,
  "skipped_running": 2,
  "sessions": 14,
  "passed": 11,
  "failed": 3,
  "errors": 6,
  "warnings": 9,
  "entries": [
    {
      "session_id": "20260214-1015-a3f1",
      "topic": "存储选型复审",
      "status": "completed",
      "created_at": "2026-02-14T08:58:00Z",
      "ok": false,
      "errors": 2,
      "warnings": 1,
      "auditable": true
    }
  ]
}
```

`BatchEntry` 里的 `Report debate.AuditReport` 字段**必须投影掉**。每个 `AuditReport` 都带 `issues[]` + `signature` + `approvals`，60 条会话能到几百 KB，而覆盖层一个字节都用不到。`auditable` 由 `sess.Verdict != nil` 得出，专门给前端判断能不能自动开审计面板。

**请求时序：**

```
点击入口
  → 立即打开覆盖层，渲染骨架 + 「正在审计 N 个会话…」
  → await apiFetch("./api/audit/archive?limit=30&lang=" + lang)
  → 成功：替换为结果态，写入内存缓存 + 更新徽标
  → 失败：替换为错误态（可重试）
```

**绝不在页面加载时预取。** 30 个会话的审计是同步磁盘扫描，不该挂在首屏。缓存只在内存里（`let archiveCache = null`），刷新页面即失效——归档健康是「现在怎么样」，不做持久化。

同一时刻只允许一个请求在飞：入口按钮在打开期间 `disabled`，`archiveCache` 命中时直接渲染不开新请求；页脚「重新检查」强制绕过缓存。

### 4.2 点击失败会话 → 跳到单会话审计

这是整个功能的主链路，必须**无缝**。顺序如下：

```
1. 记下 returnFocus = 入口按钮（其实打开时已经记过）
2. closeArchiveOverlay({ restoreFocus: false })    ← 不还焦点，因为马上要跳走
3. pendingAuditFor = entry.session_id              ← 模块级变量
4. await selectSession(entry.session_id)           ← 既有的，内部 await refreshActiveSession(true)
5. renderStage 重建 hero，重新绑定 auditBtn
6. auditBtn 绑定块末尾：
      if (pendingAuditFor === s.id) { pendingAuditFor = null; auditBtn.click(); }
7. auditBtn.click() 触发既有逻辑：展开 #auditPanel → 拉 /api/sessions/:id/audit → 渲染
8. 焦点落到 #auditPanel（panel.tabIndex = -1，focus()）
```

三个必须处理的坑：

- **`pendingAuditFor` 要在 `selectSession` 之前赋值**，因为 `selectSession` 内部 `await refreshActiveSession(true)`，渲染是同步发生在 await 之后的，赋值晚了就错过了。
- **`selectSession` 的渲染缓存**：`renderStage` 有 `sig === lastRenderSig` 早退（dashboard.html:2797）。`refreshActiveSession(true)` 传了 `force=true`，所以一定能重建，`auditBtn` 一定是新节点。不要改成不带 `force` 的调用。
- **`auditBtn` 可能不存在**（`s.verdict` 为空，dashboard.html:2844）。用 `entry.auditable` 提前判断：为 `false` 时不做第 3–6 步，只做第 2、4 步跳过去，并把焦点放到 `.hero-header` 的 `h1`（`tabIndex=-1`），同时用 `aria-live` 播报「该会话没有可审计的裁决」。

**返回路径**：从单会话面板回到「归档健康」是**单向**的，不做 breadcrumb。因为归档数据在内存里，再点一次入口是零成本的（缓存命中），不需要「返回」概念。

### 4.3 键盘可达性

| 行为 | 键 | 说明 |
| --- | --- | --- |
| 打开 | `Enter` / `Space` | 入口是原生 `<button>`，免费 |
| 关闭 | `Escape` | 见下方实现要求 |
| 关闭 | 点遮罩空白处 | 沿用 `.modal-backdrop` 惯例 |
| 遍历 | `Tab` / `Shift+Tab` | 焦点**锁在对话框内**循环 |
| 激活行 | `Enter` / `Space` | 失败行是原生 `<button>`，不是 `<div>` |

**ARIA 骨架（现有 modal 全都缺，本覆盖层要立好规矩）：**

```html
<div class="modal-backdrop" id="archiveModal" hidden>
  <div class="modal archive-modal"
       role="dialog"
       aria-modal="true"
       aria-labelledby="archiveTitle"
       aria-describedby="archiveSummary">
    <div class="modal-head">
      <h3 id="archiveTitle">归档健康</h3>
      <button class="btn ghost" id="archiveClose" type="button" aria-label="关闭">✕</button>
    </div>
    <div id="archiveSummary" aria-live="polite" aria-busy="true">…</div>
    <div id="archiveBody">…</div>
  </div>
</div>
```

- `role="dialog"` + `aria-modal="true"`：屏幕阅读器据此忽略背景内容，这是 `aria-modal` 的唯一职责（不要额外给背景加 `aria-hidden`，会导致焦点恢复异常）。
- `aria-live="polite"` 挂在汇总区：取数完成时「14 个会话，11 通过，3 失败」会被朗读，用户不必主动 Tab 进去找。
- `aria-busy="true"` 在加载期间设置，完成时置 `false`。

**Escape 的实现位置很重要。** 现有的全局 `keydown`（dashboard.html:3583）这样写：

```js
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") {
    document.getElementById("cfgModal").hidden = true;
    document.getElementById("runModal").hidden = true;
    closeShareModal();
    document.body.classList.remove("rail-open");
    syncRailToggle();
    return;
  }
  ...
```

它**无条件**清掉所有 modal 和移动端抽屉。如果只在末尾追加 `archiveModal.hidden = true`，一次 Esc 会同时关掉覆盖层**和**折叠移动端侧栏，还会把无关 modal 的 `hidden` 置位。

**正确做法：在这个 handler 的最前面插入早退分支：**

```js
if (e.key === "Escape" && !document.getElementById("archiveModal").hidden) {
  e.preventDefault();
  closeArchiveOverlay();
  return;                    // ← 不落到后面的清理逻辑
}
```

**焦点循环**（无第三方库的最小实现，约 15 行）：

```js
const FOCUSABLE = 'button:not([disabled]),[href],input,select,textarea,summary,[tabindex]:not([tabindex="-1"])';
function trapFocus(e) {
  if (e.key !== "Tab") return;
  const dlg = document.querySelector("#archiveModal [role=dialog]");
  const items = [...dlg.querySelectorAll(FOCUSABLE)].filter(el => el.offsetParent !== null);
  if (!items.length) return;
  const first = items[0], last = items[items.length - 1];
  if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
  else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
}
```

打开时 `archiveClose.focus()`（把焦点放在关闭按钮上，比放在对话框容器上更可靠，且用户第一个动作往往就是「看完了，关」）。关闭时 `returnFocus.focus()`。

**焦点环**：现有规则 `:is(.btn, .sess-item, .seg-btn, ...):focus-visible { outline: 2px solid var(--focus-ring); outline-offset: 2px; }` 已覆盖 `.btn`。新增的 `.archive-entry` 和 `.archive-row` 必须**加入这个 `:is()` 列表**，否则只有这两个元素没有焦点环。这是最容易漏的一步。

**动效**：入场只用 `opacity` + `translateY(4px)`，时长 `140ms`。全局 `prefers-reduced-motion` 规则已经把 `transition-duration` / `animation-duration` 压到 `.01ms`，无需额外处理。

### 4.4 加载中与错误态文案（中英对照）

| key | 中文 | English |
| --- | --- | --- |
| `archiveLoading` | 正在审计 {n} 个会话… | Auditing {n} sessions… |
| `archiveLoadingUnknown` | 正在审计归档… | Auditing the archive… |
| `archiveError` | 审计请求失败 | Audit request failed |
| `archiveErrorHint` | 检查 magpie-council 服务是否还在运行，然后重试。 | Check that the magpie-council server is still running, then retry. |
| `archiveRetry` | 重试 | Retry |
| `archiveRecheck` | 重新检查 | Re-check |
| `archiveEmpty` | 归档里还没有会话 | No sessions in the archive yet |
| `archiveEmptyHint` | 跑一次 magpie-council run 之后再来检查。 | Run magpie-council run, then check back. |
| `archiveSkipped` | 已跳过 {n} 个进行中的会话 | {n} running session(s) skipped |
| `archiveNotAuditable` | 无裁决，不可审计 | no verdict — not auditable |

**写作规则：**
- 加载文案必须有**具体的数字**（「30 个」而不是「加载中」）。数字给用户一个「这事有多大」的心理预期。
- 错误文案说**下一步做什么**，不复述失败。「检查服务是否还在运行，然后重试」比「网络错误」有用一百倍。
- 错误详情（HTTP 状态 / 原始 error）放在**第二行**、等宽字体、可复制。不要让机器信息占据主标题位置。
- 「无裁决，不可审计」用破折号连接，不要写成「错误：无裁决」——这不是错误，是状态。

---

## 5. 文案表

### 5.1 中文

| key | 文案 |
| --- | --- |
| `archiveEntry` | 归档健康 |
| `archiveEntryTitle` | 检查最近归档会话的审计结论 |
| `archiveTitle` | 归档健康 |
| `archiveGenerated` | 生成于 {rel} | 
| `archiveGeneratedStale` | 生成于 {rel} · 可能已过期 |
| `archiveSessions` | 会话 |
| `archivePassed` | 通过 |
| `archiveFailed` | 失败 |
| `archiveWarnings` | 警告 |
| `archiveAllPass` | 全部 {n} 个已完成会话都通过审计。 |
| `archiveFailHeading` | {n} 个会话未通过 |
| `archivePassGroup` | 全部通过的会话 ({n}) |
| `archiveRowErrors` | {n} 错误 |
| `archiveRowWarnings` | {n} 警告 |
| `archiveRowNoIssues` | 无问题 |
| `archiveOpenAudit` | 打开该会话的审计 |
| `archiveCliHint` | 在终端复核 |
| `archiveClose` | 关闭 |
| `archiveSkipped` | 已跳过 {n} 个进行中的会话 |
| `archiveNotAuditable` | 无裁决，不可审计 |
| `archiveLoading` | 正在审计 {n} 个会话… |
| `archiveLoadingUnknown` | 正在审计归档… |
| `archiveError` | 审计请求失败 |
| `archiveErrorHint` | 检查 magpie-council 服务是否还在运行，然后重试。 |
| `archiveRetry` | 重试 |
| `archiveRecheck` | 重新检查 |
| `archiveEmpty` | 归档里还没有会话 |
| `archiveEmptyHint` | 跑一次 magpie-council run 之后再来检查。 |

### 5.2 English

| key | Copy |
| --- | --- |
| `archiveEntry` | Archive health |
| `archiveEntryTitle` | Audit verdicts for recently archived sessions |
| `archiveTitle` | Archive health |
| `archiveGenerated` | Generated {rel} |
| `archiveGeneratedStale` | Generated {rel} · may be stale |
| `archiveSessions` | Sessions |
| `archivePassed` | Passed |
| `archiveFailed` | Failed |
| `archiveWarnings` | Warnings |
| `archiveAllPass` | All {n} completed sessions passed. |
| `archiveFailHeading` | {n} session(s) failed |
| `archivePassGroup` | Passed sessions ({n}) |
| `archiveRowErrors` | {n} error |
| `archiveRowWarnings` | {n} warning |
| `archiveRowNoIssues` | No issues |
| `archiveOpenAudit` | Open this session's audit |
| `archiveCliHint` | Verify in terminal |
| `archiveClose` | Close |
| `archiveSkipped` | {n} running session(s) skipped |
| `archiveNotAuditable` | no verdict — not auditable |
| `archiveLoading` | Auditing {n} sessions… |
| `archiveLoadingUnknown` | Auditing the archive… |
| `archiveError` | Audit request failed |
| `archiveErrorHint` | Check that the magpie-council server is still running, then retry. |
| `archiveRetry` | Retry |
| `archiveRecheck` | Re-check |
| `archiveEmpty` | No sessions in the archive yet |
| `archiveEmptyHint` | Run magpie-council run, then check back. |

复数：中文无复数。英文一律用 `session(s)` / `{n} error` 这种**无标记**写法，和现有 `processSummary`（`{seats} 席 × {rounds} 轮`）的克制风格一致——不要在单文件看板里引入一个复数规则函数。

---

## 6. 实现清单（给开发者）

按顺序做，每步都可独立验证。**只允许改 `internal/webui/dashboard.html` 和 `internal/webui/server.go`。**

| # | 类型 | 文件 | 内容 |
| --- | --- | --- | --- |
| 1 | **纯样式（顺带修 bug）** | `dashboard.html` `:root` / `:root[data-theme="light"]` | 各加一行 `--radius: 12px;`。**这是前置条件**：`.audit-panel` / `.audit-metric` 今天引用了一个不存在的变量（见 §0③）。副作用：现有审计面板会从直角变圆角，在 PR 说明里写清楚这是修复而非改版。 |
| 2 | **纯样式** | `dashboard.html` `<style>` | 新增 `.archive-entry`（侧栏入口行）、`.archive-entry-badge`、`.archive-modal{max-width:720px}`、`.archive-body`、`.archive-row`、`.archive-row-main`、`.archive-row-meta`、`.archive-group`、`.archive-foot`、`.archive-error`。汇总栅格**直接复用** `.audit-grid` / `.audit-metric`，一行业务 CSS 都不要重写。所有圆角走 `var(--radius)`，所有颜色走既有 token。 |
| 3 | **纯样式** | `dashboard.html` 现有 `:is(...):focus-visible` 列表（约 477 行） | 把 `.archive-entry` 和 `.archive-row` 加进 `:is()` 选择器列表。漏了这一步，新元素就没有焦点环（§4.3 最容易漏的一条）。 |
| 4 | **新增 API** | `server.go` 路由表（`mux.HandleFunc` 区，约 93–99 行） | `mux.HandleFunc("/api/audit/archive", s.withAPIAuth(s.handleArchiveAudit))`。放在 `/api/debates` 之后，不会与 `/api/sessions/` 前缀匹配冲突。 |
| 5 | **新增 API** | `server.go` 新函数 `handleArchiveAudit` | 只允许 `GET`（否则 405）。解析 `limit`（默认 30，钳 `1..200`）、`strict`、`lang`。`s.store.List(0)` → 过滤掉 `running` 并计 `skipped_running` → 截断到 `limit` → **逐会话** `debate.AuditSession`（策略里 `RequireRubric: len(sess.Criteria) > 0`，并读 `s.store.ReadSourceChecks` 对齐 URL 结论）→ 手工拼 `debate.BatchReport`。**不要调 `debate.AuditBatch`**：它只有一个全局 policy，会跟单会话面板给出不同结论（§0①）。 |
| 6 | **新增 API（序列化）** | `server.go` 同函数末尾 | 返回瘦身投影（§4.1 的 JSON）：`entries[]` 只含 `session_id/topic/status/created_at/ok/errors/warnings/auditable`。**丢掉 `Report debate.AuditReport`**，否则 60 条会话几百 KB。用现有 `writeJSON(w, http.StatusOK, ...)`。 |
| 7 | **新增 JS（取数 + 状态机）** | `dashboard.html` `<script>` | 模块级 `let archiveCache = null; let archiveReturnFocus = null; let pendingAuditFor = null;`。三个渲染函数：`renderArchiveLoading()` / `renderArchiveReport(data)` / `renderArchiveError(err)`，全部走 `esc()` 转义。`openArchiveOverlay()` 负责记录 `returnFocus`、解除 `hidden`、聚焦关闭按钮、挂 `trapFocus`。 |
| 8 | **新增 JS（跳转主链路）** | `dashboard.html` 失败行 `onclick` + `auditBtn` 绑定块（约 3152–3191 行） | 按 §4.2 的 8 步实现。`pendingAuditFor` 必须在 `await selectSession(id)` **之前**赋值；`auditBtn` 绑定块末尾加 `if (pendingAuditFor === s.id) { pendingAuditFor = null; auditBtn.click(); }`。`entry.auditable === false` 时跳过自动开面板，改把焦点放到 hero 的 `h1`（`tabIndex=-1`）并 `aria-live` 播报。 |
| 9 | **新增 JS（键盘 / 焦点）** | `dashboard.html` 全局 `keydown`（约 3583 行） | 在 `if (e.key === "Escape")` **之前**插入归档覆盖层早退分支（§4.3）。**不要**把 `archiveModal.hidden = true` 塞进现有那个无条件清理块——一次 Esc 会连带折叠移动端侧栏、关掉无关 modal。同处加 `trapFocus`，关闭时恢复 `returnFocus`。 |
| 10 | **新增 HTML + i18n** | `dashboard.html` `.rail-head` 内 + body 末尾 + `I18N.zh` / `I18N.en` | 入口 `<button class="archive-entry" id="archiveEntryBtn" aria-haspopup="dialog">`（含 14×14 内联 SVG，`aria-hidden`）插在 `.rail-filters` 之后。覆盖层 DOM 放 body 末尾、其它 modal 之后，`z-index: 45`。`I18N.zh` / `I18N.en` 各加 §5 的 key（中英必须同时加，否则切语言会渲染 `undefined`）。 |

### 验证清单

- [ ] `grep -c -- '--radius:' internal/webui/dashboard.html` 返回 ≥ 2（两个主题各一处）。
- [ ] `curl -H "X-Council-Token: $T" 'localhost:PORT/api/audit/archive?limit=5'` 返回的 `entries[].errors` 与 `magpie-council audit <id> --json` 对同一会话**完全一致**（验证 §0① 的结论对齐）。
- [ ] 起一个会话跑到一半，打开覆盖层：该会话**不**出现在失败列表，`skipped_running ≥ 1`。
- [ ] `POST /api/audit/archive` 返回 405。
- [ ] 无 token 请求返回 401。
- [ ] 点一个 `failed` 且无裁决的会话：跳过去，不静默失败，有可读提示。
- [ ] 打开覆盖层后按 `Tab` 三十次，焦点不逃出对话框。
- [ ] 按 `Esc` 关闭覆盖层：移动端侧栏**保持原状**（不被顺带折叠）。
- [ ] 关闭后焦点回到侧栏「归档健康」入口。
- [ ] 切到 light 主题：失败行描边、`⚠`、数值对比度仍清晰（`--warn-fg` → `#92400e`）。
- [ ] 键盘 `Tab` 到入口和失败行，`outline: 2px solid var(--focus-ring)` 可见。

---

## 7. 明确不做

- ✗ 自动轮询刷新归档数据（30 会话的磁盘扫描，不该是后台常驻任务）。要看新的就点「重新检查」。
- ✗ 在覆盖层里展开单个会话的问题明细。那是单会话面板的职责，两处渲染同一份 `issues` 必然漂移。覆盖层只回答「哪些会话需要我看」，点进去才回答「为什么」。
- ✗ 批量操作（批量重签、批量导出）。归档健康是只读诊断，加写操作会让它变成一个有风险的「后台批量工具」，那是 CLI 的活。
- ✗ 持久化审计结果 / 历史趋势图。需要存储和聚合，属于另一个产品决策。
- ✗ 引入任何 npm 依赖、Web Component、图标库。
