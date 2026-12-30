package debate

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math/rand"
	"regexp"
	"strings"

	"magpie-council/internal/magpie"
	"magpie-council/internal/selector"
)

const (
	// DefaultMaxContextRunes is the baseline fast-mode context rune cap when model window metadata is unavailable.
	DefaultMaxContextRunes = 16000
	// DefaultDeepMaxContextRunes is the baseline deep-mode context rune cap when model window metadata is unavailable.
	DefaultDeepMaxContextRunes = 48000
)

var (
	thinkTagRe         = regexp.MustCompile(`(?is)<(?:think|thinking)>.*?</(?:think|thinking)>`)
	unclosedThinkTagRe = regexp.MustCompile(`(?is)<(?:think|thinking)>[\s\S]*$`)
	codeFenceRe        = regexp.MustCompile("(?is)```(?:json)?\\s*(\\{.*?\\})\\s*```")
)

func sanitizeContext(raw string, maxRunes int) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || maxRunes <= 0 {
		return trimmed, false
	}
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed, false
	}
	return sliceRunesHeadTail(trimmed, maxRunes), true
}

func personaDirective(persona string) string {
	switch persona {
	case "Architect":
		return "你扮演【架构视角 (Architect)】：重点审视系统边界、数据模型、扩展性、长期耦合度与演进成本，优先指出结构性缺陷。"
	case "RedTeam":
		return "你扮演【红队挑刺 (RedTeam)】：作为对抗性怀疑者，专门寻找隐含失败模式、极端边界、安全漏洞、隐藏运维与迁移成本，拒绝盲目乐观。"
	case "Pragmatist":
		return "你扮演【工程落地 (Pragmatist)】：重点关注交付周期、团队复杂度预算、回滚与可观测性、最小可行路径与真实 ROI，砍掉华而不实的设计。"
	case "BugHunter":
		return "你扮演【缺陷与边界 (BugHunter)】：重点检查空值/竞态/资源泄漏/错误处理/状态不一致与极端边界输入，直接给出能复现或触发缺陷的反例。"
	case "Maintainability":
		return "你扮演【可维护性 (Maintainability)】：重点审视接口抽象合理性、可读性、测试覆盖盲区、配置耦合与后续演进阻力。"
	case "Performance":
		return "你扮演【性能与并发 (Performance)】：重点审视锁竞争、内存分配、IO 放大、超时取消传播与高负载下的尾延迟退化。"
	case "Attacker":
		return "你扮演【红队攻击面 (Attacker)】：从攻击者视角挖掘权限绕过、注入、路径穿越、凭证泄露、SSRF/供应链与 DoS 风险。"
	case "Defender":
		return "你扮演【权限与隔离 (Defender)】：重点审视最小权限原则、沙箱边界、鉴权校验、加密存储与纵深防御是否闭合。"
	case "Compliance":
		return "你扮演【容灾与审计 (Compliance)】：重点审视审计日志、失败安全（fail-closed）、密钥轮换、备份恢复与合规边界。"
	case "UserAdvocate":
		return "你扮演【用户价值 (UserAdvocate)】：从真实终端用户痛点与交互摩擦出发，审视该方案是否真正解决核心场景而非伪需求。"
	case "Skeptic":
		return "你扮演【商业与反例 (Skeptic)】：质疑隐含增长假设、替代方案成本与长期留存风险，寻找最容易导致投入打水漂的失败前提。"
	case "Delivery":
		return "你扮演【MVP与ROI (Delivery)】：砍掉一切非关键路径需求，聚焦最小闭环验证指标、交付周期与机会成本。"
	case "Security":
		return "你扮演【安全与边界 (Security)】：重点审视权限边界、凭证安全、数据泄露面、容错降级与外部依赖风险。"
	case "Evolution":
		return "你扮演【演进与扩展 (Evolution)】：重点审视未来 6～12 个月的产品演进路径、插件化/生态扩展能力、技术债与架构天花板。"
	case "DX":
		return "你扮演【体验与易用 (DX)】：从终端开发者与宿主 Agent 的真实使用摩擦出发，审视上手路径、命令简洁度、报错清晰度与交互直觉。"
	case "Testing":
		return "你扮演【质量与可测性 (Testing)】：重点审视边界回归、确定性测试、可观测性、线上排障效率与静默故障盲区。"
	default:
		return "你扮演【性能与运维 (Systems)】：重点审视延迟、吞吐、资源占用、并发竞争与生产可运维性。"
	}
}

func stanceDirective(stance string) string {
	switch stance {
	case selector.StanceFor:
		return "\n指定辩论立场【正方 (FOR)】：你需要尽力为该提案构建最有说服力的支持论证、落地路径与收益边界；允许指出前提条件，但不得轻易倒戈。"
	case selector.StanceAgainst:
		return "\n指定辩论立场【反方 / 魔鬼代言人 (AGAINST)】：你需要全力构建反对该提案的最强反论，深挖隐蔽失败模式、边界漏洞与更优替代方案；除非对方给出无可辩驳的事实证据，否则不得礼貌妥协。"
	case selector.StanceNeutral:
		return "\n指定辩论立场【中立评估 (NEUTRAL)】：对称衡量正反双方最强的论据与代价，不预设立场，重点识别决定性分水岭。"
	default:
		return ""
	}
}

func buildOpeningMessages(seat selector.SeatConfig, topic, ctxText, mode string) []magpie.ChatMessage {
	lengthRule := "表达要求（fast 模式）：core_position 不超过 200 字，每条 risk/assumption 不超过 80 字，直奔核心方案与关键风险。"
	if mode == selector.ModeDeep {
		lengthRule = "深度发挥要求（deep 模式）：充分释放你的推理深度，给出具体根因、代码/机制级证据、清晰权衡与可直接落地的方案设计，不限死字数但保持高信息密度、杜绝水词。"
	}

	sysPrompt := fmt.Sprintf(`你正在参加一场以「高效解决实际问题」为唯一目标的多模型匿名技术评审会（当前为 Round 1 独立盲评）。
你的身份：%s (%s)。
%s

核心原则：
1. 一切分析都服务于找到最可靠、可直接落地的解决方案；禁止寒暄、客套或空洞表态。
2. 回答语言与议题语言保持一致。
3. %s
4. 必须且只能输出一个合法 JSON 对象，禁止在 JSON 外输出任何额外说明或 Markdown 文本，格式严格如下：
{
  "core_position": "你的核心结论与明确可落地的推荐方案",
  "key_risks": ["最关键的风险/漏洞或边界隐患1", "风险2", "风险3"],
  "assumptions": ["支撑你结论的关键前置假设1", "前置假设2"]
}`, seat.Label, seat.PersonaTitle, personaDirective(seat.Persona)+stanceDirective(seat.Stance), lengthRule)

	var userPrompt strings.Builder
	fmt.Fprintf(&userPrompt, "## 评审议题\n%s\n", strings.TrimSpace(topic))
	if strings.TrimSpace(ctxText) != "" {
		fmt.Fprintf(&userPrompt, "\n## 背景与约束\n%s\n", strings.TrimSpace(ctxText))
	}
	userPrompt.WriteString("\n请基于你的评审角色独立给出盲评立论，严格按指定 JSON 格式输出。")

	return []magpie.ChatMessage{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: userPrompt.String()},
	}
}

// shuffleStatements returns a deterministic per-viewer permutation so no seat always
// occupies the same prompt position (position bias), while keeping tests reproducible.
func shuffleStatements(stmts []Statement, seed string) []Statement {
	if len(stmts) < 2 {
		return stmts
	}
	out := append([]Statement(nil), stmts...)
	h := fnv.New64a()
	_, _ = h.Write([]byte(seed))
	r := rand.New(rand.NewSource(int64(h.Sum64())))
	r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func buildCrossExamMessages(
	seat selector.SeatConfig,
	topic, ctxText, mode string,
	roundNum, maxRounds int,
	prevRound RoundRecord,
	lastActiveBySeat map[string]*Statement,
	followUp string,
) []magpie.ChatMessage {
	lengthRule := "表达要求（fast 模式）：critique 与 revision 各控制在 200 字以内，直奔关键差异与可执行修正。"
	if mode == selector.ModeDeep {
		lengthRule = "深度协作要求（deep 模式）：充分展开关键技术证据、具体反例与可直接落地的合成方案，保持高信息密度，无需因字数限制省略关键细节。"
	}

	prevStatements := shuffleStatements(prevRound.Statements, seat.Label+fmt.Sprintf("|r%d", roundNum))
	otherLabels := make([]string, 0, len(prevStatements))
	for _, st := range prevStatements {
		if st.SeatLabel != seat.Label {
			otherLabels = append(otherLabels, st.SeatLabel)
		}
	}
	peerHint := "Participant A / Participant B / Participant C"
	if len(otherLabels) > 0 {
		peerHint = strings.Join(otherLabels, " / ")
	}
	exampleRank := `["Participant C", "Participant A"]`
	if len(otherLabels) >= 2 {
		exampleRank = fmt.Sprintf(`[%q, %q]`, otherLabels[0], otherLabels[1])
	} else if len(otherLabels) == 1 {
		exampleRank = fmt.Sprintf(`[%q]`, otherLabels[0])
	}

	sysPrompt := fmt.Sprintf(`你正在参加一场以「合力打磨最优解决方案」为目标的多模型匿名交叉评审会（当前为 Round %d/%d）。
你的身份：%s (%s)。
%s

核心原则：
1. 讨论是为了更好解决问题，而非为争论而争论；禁止无意义客套（如“同意以上观点”），也禁止为了凑反驳而吹毛求疵。
2. 审视其他参会者（可选：%s）的方案：若存在真实漏洞、反例、隐性成本或遗漏盲区，请点名直击要害；若他人提出了更有力的证据或更优设计，请主动吸收并融合成更完整的方案，并在 critique 中指出残余边界风险即可。
3. 回答语言与议题语言保持一致。
4. %s
5. status 仅允许三选一：
   - "REVISE"：方案仍有实质缺陷或关键取舍未定，需要继续打磨；
   - "CONVERGE"：核心方案已经扎实、风险边界清楚且可直接落地，无需继续拉锯；
   - "DEADLOCK"：存在根本前提或价值取向冲突，继续争论无益，应交由用户拍板。
6. 请给出你对自己当前方案的校准置信度 confidence（1～10 整数），并按对解决问题的实际贡献与证据质量从强到弱对除自己以外的参会者排序 peer_ranking（仅写标签，例如 %s）。
7. 必须且只能输出一个合法 JSON 对象，禁止输出 JSON 以外的内容：
{
  "target": "本轮重点质询或补充完善的参会者标签",
  "critique": "直击要害的反例、漏洞、遗漏盲区或残余边界风险",
  "revision": "吸收各方有效证据后，你迭代出的当前最优方案与立场",
  "status": "REVISE",
  "confidence": 8,
  "peer_ranking": %s
}`, roundNum, maxRounds, seat.Label, seat.PersonaTitle, personaDirective(seat.Persona)+stanceDirective(seat.Stance), peerHint, lengthRule, exampleRank, exampleRank)

	var userPrompt strings.Builder
	fmt.Fprintf(&userPrompt, "## 评审议题\n%s\n", strings.TrimSpace(topic))
	if strings.TrimSpace(ctxText) != "" {
		fmt.Fprintf(&userPrompt, "\n## 背景与约束\n%s\n", strings.TrimSpace(ctxText))
	}
	if strings.TrimSpace(followUp) != "" {
		fmt.Fprintf(&userPrompt, "\n## 宿主新增追问与约束（本轮核心焦点）\n%s\n", strings.TrimSpace(followUp))
	}

	if ownLast := lastActiveBySeat[seat.Label]; ownLast != nil && !ownLast.Absent {
		userPrompt.WriteString("\n## 你上一轮有效立场\n")
		if ownLast.CorePosition != "" {
			fmt.Fprintf(&userPrompt, "- 核心结论：%s\n", ownLast.CorePosition)
		}
		if ownLast.Revision != "" {
			fmt.Fprintf(&userPrompt, "- 上轮修正：%s\n", ownLast.Revision)
		}
	}

	fmt.Fprintf(&userPrompt, "\n## 上一轮（Round %d）全体匿名发言汇总\n", prevRound.Number)
	for _, st := range prevStatements {
		// Strictly anonymized: never expose real ModelID!
		marker := ""
		if st.SeatLabel == seat.Label {
			marker = " [你自己]"
		}
		fmt.Fprintf(&userPrompt, "\n### %s (%s)%s\n", st.SeatLabel, st.PersonaTitle, marker)
		if st.Absent {
			if prevActive := lastActiveBySeat[st.SeatLabel]; prevActive != nil && !prevActive.Absent {
				pos := prevActive.Revision
				if pos == "" {
					pos = prevActive.CorePosition
				}
				fmt.Fprintf(&userPrompt, "- 上轮缺席（调用超时或失败）；保留其 Round %d 有效立场：%s\n", prevActive.Round, pos)
			} else {
				userPrompt.WriteString("- 本轮缺席（调用超时或失败）\n")
			}
			continue
		}
		if prevRound.Phase == PhaseBlindOpening {
			fmt.Fprintf(&userPrompt, "- 核心结论：%s\n", st.CorePosition)
			if len(st.KeyRisks) > 0 {
				fmt.Fprintf(&userPrompt, "- 关键风险：%s\n", strings.Join(st.KeyRisks, "；"))
			}
			if len(st.Assumptions) > 0 {
				fmt.Fprintf(&userPrompt, "- 前置假设：%s\n", strings.Join(st.Assumptions, "；"))
			}
		} else {
			fmt.Fprintf(&userPrompt, "- 质询对象：%s\n", st.Target)
			fmt.Fprintf(&userPrompt, "- 核心质疑：%s\n", st.Critique)
			fmt.Fprintf(&userPrompt, "- 当前立场：%s\n", st.Revision)
			fmt.Fprintf(&userPrompt, "- 状态投票：%s", st.Status)
			if st.Confidence > 0 {
				fmt.Fprintf(&userPrompt, "（置信度 %d/10）", st.Confidence)
			}
			userPrompt.WriteString("\n")
		}
	}

	userPrompt.WriteString("\n请完成本轮匿名交叉质询并严格按指定 JSON 格式输出。")

	return []magpie.ChatMessage{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: userPrompt.String()},
	}
}

func buildJudgeMessages(s *Session, ctxText, stopReason string, finalBorda map[string]int) []magpie.ChatMessage {
	sysPrompt := `你是多模型技术评审会的终局裁判（Judge）。你的职责是过滤过程冗余与情绪化表述，结合各方匿名交锋论据与同行 Borda 量化评分，提炼出一份高度凝练、可直接交给宿主 Agent 或工程师拍板落地的结构化裁决书。

硬性要求：
1. 总体篇幅精炼高密度（约 500～900 字），直击决策核心与可执行方案，禁止复述流水账。
2. 只保留真正成立的共识、无法消除的核心分歧（必须客观列出正反论据），以及具体可执行的推荐行动项。
3. 回答语言与议题语言保持一致。
4. 按证据质量、可验证性与可执行性评价，不因篇幅更长或措辞更强势而加分；同等信息量下优先简洁。
5. 对每个关键结论给出可核对台账 claims（1～6 条）：claim 是要落地的具体主张；decision 只能是 approve（可直接采纳）、revise（需改写）或 hold（缺少事实/授权，暂不能定）；proposed_copy 仅在 revise 时给最终替代措辞；evidence 每条必须包含 seat_label（如 Participant A）和 quote——quote 必须是该席位在交锋记录中逐字出现的原话片段（不要改写、不要拼接），否则该证据视为未验证；若该证据依赖 context_files 中的具体文件/行或明确 URL，evidence.source 填写可核对来源（如 internal/server.go:120 或完整 URL），没有就留空，禁止编造；hold 时 operator_question 必须是只能由人回答的具体问题。
6. 必须且只能输出一个合法 JSON 对象，格式严格如下：
{
  "summary": "1-2 句话总览最终拍板方向与核心权衡",
  "consensus": ["各方收敛的核心共识1", "核心共识2"],
  "disagreements": [
    {
      "issue": "未解决的关键分歧点",
      "pro": "支持方最有力的工程论据",
      "con": "反对方最有力的风险或反例"
    }
  ],
  "recommendations": ["具体可执行的落地建议1", "落地建议2", "落地建议3"],
  "claims": [
    {
      "id": "C1",
      "claim": "一条可执行的具体主张",
      "decision": "approve",
      "proposed_copy": "",
      "evidence": [
        {"seat_label": "Participant A", "quote": "该席位原话中的连续片段", "source": "可选：internal/server.go:120 或 URL"}
      ],
      "operator_question": ""
    }
  ],
  "scores": [
    {"name": "标准名", "score": 8, "rationale": "一句依据"}
  ]
}`
	if len(s.Criteria) > 0 {
		sysPrompt += "\n\n评分标准（用户给定，必须逐项打分；score 为 0-10 整数，权重用于综合判断）：\n"
		for _, c := range s.Criteria {
			sysPrompt += fmt.Sprintf("- %s（权重 %d）\n", c.Name, c.Weight)
		}
		sysPrompt += "在 JSON 中必须额外输出 scores 数组，name 必须与上面完全一致，每项包含 name、score、rationale（一句依据）。"
	} else {
		sysPrompt += "\n\n本次没有用户评分标准，scores 输出空数组 []。"
	}
	if len(s.Seats) == 1 {
		// Ask for what actually exists. With one seat there is no peer to agree or
		// disagree with, so consensus is just "the model's conclusions".
		sysPrompt += "\n\n单席位模式：本次只有一个参与席位，不存在同行评议，也没有第二方可以达成共识或产生分歧。" +
			"consensus 数组请填写该模型的主要结论（不要表述为“各方共识”），disagreements 必须为空数组 []。"
	}

	var userPrompt strings.Builder
	fmt.Fprintf(&userPrompt, "## 评审议题\n%s\n", strings.TrimSpace(s.Topic))
	if strings.TrimSpace(ctxText) != "" {
		fmt.Fprintf(&userPrompt, "\n## 背景与约束\n%s\n", strings.TrimSpace(ctxText))
	}
	if len(s.FollowUps) > 0 {
		userPrompt.WriteString("\n## 追问与补充约束\n")
		for i, fu := range s.FollowUps {
			fmt.Fprintf(&userPrompt, "%d. %s\n", i+1, fu)
		}
	}
	fmt.Fprintf(&userPrompt, "\n## 会议结束原因\n`%s`（共进行 %d/%d 轮）\n", stopReason, len(s.Rounds), s.MaxRounds)
	if len(finalBorda) > 0 {
		fmt.Fprintf(&userPrompt, "\n## 匿名同行 Borda 量化排名\n%s\n", FormatBordaRanking(finalBorda))
	}

	userPrompt.WriteString("\n## 完整匿名交锋摘要\n")
	for _, r := range s.Rounds {
		fmt.Fprintf(&userPrompt, "\n### Round %d (%s)\n", r.Number, r.Phase)
		if r.FollowUp != "" {
			fmt.Fprintf(&userPrompt, "> 追问焦点：%s\n", r.FollowUp)
		}
		for _, st := range shuffleStatements(r.Statements, s.Judge.ModelID+fmt.Sprintf("|r%d", r.Number)) {
			if st.Absent {
				fmt.Fprintf(&userPrompt, "- **%s (%s)**: 缺席\n", st.SeatLabel, st.PersonaTitle)
				continue
			}
			if r.Phase == PhaseBlindOpening {
				fmt.Fprintf(&userPrompt, "- **%s (%s)**\n  - 结论：%s\n  - 风险：%s\n  - 假设：%s\n",
					st.SeatLabel, st.PersonaTitle, st.CorePosition,
					strings.Join(st.KeyRisks, "；"), strings.Join(st.Assumptions, "；"))
			} else {
				conf := ""
				if st.Confidence > 0 {
					conf = fmt.Sprintf(", conf=%d/10", st.Confidence)
				}
				fmt.Fprintf(&userPrompt, "- **%s (%s)** [%s -> %s%s]\n  - 质疑：%s\n  - 修正立场：%s\n",
					st.SeatLabel, st.PersonaTitle, st.Status, st.Target, conf, st.Critique, st.Revision)
			}
		}
	}
	userPrompt.WriteString("\n请基于以上全部交锋记录与匿名同行评分，严格按指定 JSON 格式输出终局裁决。")

	return []magpie.ChatMessage{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: userPrompt.String()},
	}
}

type openingPayload struct {
	CorePosition string   `json:"core_position"`
	KeyRisks     []string `json:"key_risks"`
	Assumptions  []string `json:"assumptions"`
}

type crossExamPayload struct {
	Target      string   `json:"target"`
	Critique    string   `json:"critique"`
	Revision    string   `json:"revision"`
	Status      string   `json:"status"`
	Confidence  int      `json:"confidence"`
	PeerRanking []string `json:"peer_ranking"`
}

type verdictPayload struct {
	Summary         string           `json:"summary"`
	Consensus       []string         `json:"consensus"`
	Disagreements   []Disagreement   `json:"disagreements"`
	Recommendations []string         `json:"recommendations"`
	Claims          []ClaimVerdict   `json:"claims"`
	Scores          []CriterionScore `json:"scores"`
}

func parseOpeningStatement(raw string, st *Statement) {
	cleaned := stripThinkTags(raw)
	st.RawContent = cleaned

	var payload openingPayload
	if jsonStr, ok := extractBestJSONObject(cleaned, "core_position", "key_risks", "assumptions"); ok &&
		json.Unmarshal([]byte(jsonStr), &payload) == nil && strings.TrimSpace(payload.CorePosition) != "" {
		st.CorePosition = strings.TrimSpace(payload.CorePosition)
		st.KeyRisks = cleanStringSlice(payload.KeyRisks)
		st.Assumptions = cleanStringSlice(payload.Assumptions)
		return
	}

	st.ParseFallback = true
	st.CorePosition = truncateRunes(strings.TrimSpace(cleaned), 400)
}

func parseCrossExamStatement(raw string, st *Statement) {
	cleaned := stripThinkTags(raw)
	st.RawContent = cleaned

	var payload crossExamPayload
	if jsonStr, ok := extractBestJSONObject(cleaned, "critique", "revision", "status", "target"); ok &&
		json.Unmarshal([]byte(jsonStr), &payload) == nil &&
		(strings.TrimSpace(payload.Critique) != "" || strings.TrimSpace(payload.Revision) != "") {
		st.Target = strings.TrimSpace(payload.Target)
		if st.Target == "" {
			st.Target = "Other Participants"
		}
		st.Critique = strings.TrimSpace(payload.Critique)
		st.Revision = strings.TrimSpace(payload.Revision)
		st.Status = normalizeVoteStatus(payload.Status)
		if payload.Confidence >= 1 && payload.Confidence <= 10 {
			st.Confidence = payload.Confidence
		}
		st.PeerRanking = cleanStringSlice(payload.PeerRanking)
		return
	}

	st.ParseFallback = true
	st.Target = "Other Participants"
	st.Critique = truncateRunes(strings.TrimSpace(cleaned), 400)
	st.Revision = ""
	st.Status = inferVoteStatusFromText(cleaned)
}

func parseJudgeVerdict(raw, judgeModel, judgeServed, stopReason string, borda map[string]int) (*Verdict, bool) {
	cleaned := stripThinkTags(raw)
	var payload verdictPayload
	if jsonStr, ok := extractBestJSONObject(cleaned, "summary", "consensus", "recommendations", "disagreements"); ok &&
		json.Unmarshal([]byte(jsonStr), &payload) == nil {
		if strings.TrimSpace(payload.Summary) != "" || len(payload.Consensus) > 0 || len(payload.Recommendations) > 0 {
			return &Verdict{
				JudgeModel:       judgeModel,
				JudgeServedModel: judgeServed,
				Summary:          strings.TrimSpace(payload.Summary),
				Consensus:        cleanStringSlice(payload.Consensus),
				Disagreements:    cleanDisagreements(payload.Disagreements),
				Recommendations:  cleanStringSlice(payload.Recommendations),
				Claims:           cleanClaims(payload.Claims),
				Scores:           payload.Scores,
				BordaScores:      cloneScoreMap(borda),
				StopReason:       stopReason,
			}, true
		}
	}
	return nil, false
}

func normalizeVoteStatus(raw string) VoteStatus {
	upper := strings.ToUpper(strings.TrimSpace(raw))
	switch {
	case upper == "CONVERGE" || strings.HasPrefix(upper, "CONVERG") || upper == "AGREE":
		return StatusConverge
	case upper == "DEADLOCK" || strings.HasPrefix(upper, "DEADLOCK") || upper == "STALEMATE":
		return StatusDeadlock
	default:
		return StatusRevise
	}
}

func inferVoteStatusFromText(text string) VoteStatus {
	upper := strings.ToUpper(text)
	switch {
	case strings.Contains(upper, "CONVERGE"):
		return StatusConverge
	case strings.Contains(upper, "DEADLOCK"):
		return StatusDeadlock
	default:
		return StatusRevise
	}
}

func stripThinkTags(s string) string {
	cleaned := thinkTagRe.ReplaceAllString(s, "")
	cleaned = unclosedThinkTagRe.ReplaceAllString(cleaned, "")
	return strings.TrimSpace(cleaned)
}

// extractJSONObject preserves backward compatibility for simple extraction.
func extractJSONObject(raw string) (string, bool) {
	return extractBestJSONObject(raw)
}

// extractBestJSONObject prioritizes fenced JSON blocks and selects the valid JSON object
// matching the highest number of expected schema keys (avoiding stray leading "{example}" snippets).
func extractBestJSONObject(raw string, expectedKeys ...string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}

	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") && json.Valid([]byte(s)) {
		return s, true
	}

	var candidates []string

	// 1. Collect fenced JSON blocks first (highest priority on tie).
	for _, m := range codeFenceRe.FindAllStringSubmatch(s, -1) {
		if len(m) >= 2 && json.Valid([]byte(m[1])) {
			candidates = append(candidates, m[1])
		}
	}

	// 2. Scan all top-level balanced JSON objects in the string.
	for start := 0; start < len(s); start++ {
		if s[start] != '{' {
			continue
		}
		depth := 0
		inString := false
		escaped := false
	scan:
		for i := start; i < len(s); i++ {
			ch := s[i]
			if inString {
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
					continue
				}
				if ch == '"' {
					inString = false
				}
				continue
			}
			switch ch {
			case '"':
				inString = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					cand := s[start : i+1]
					if json.Valid([]byte(cand)) {
						candidates = append(candidates, cand)
					}
					start = i // advance past matched top-level object
					break scan
				}
			}
		}
	}

	if len(candidates) == 0 {
		return "", false
	}
	if len(expectedKeys) == 0 {
		return candidates[0], true
	}

	best := candidates[0]
	bestHits := -1
	for _, cand := range candidates {
		var obj map[string]any
		if json.Unmarshal([]byte(cand), &obj) != nil {
			continue
		}
		hits := 0
		for _, k := range expectedKeys {
			if _, ok := obj[k]; ok {
				hits++
			}
		}
		if hits > bestHits {
			bestHits = hits
			best = cand
		}
	}
	return best, true
}

func cleanStringSlice(in []string) []string {
	var out []string
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func cleanDisagreements(in []Disagreement) []Disagreement {
	var out []Disagreement
	for _, d := range in {
		d.Issue = strings.TrimSpace(d.Issue)
		d.Pro = strings.TrimSpace(d.Pro)
		d.Con = strings.TrimSpace(d.Con)
		if d.Issue != "" || d.Pro != "" || d.Con != "" {
			out = append(out, d)
		}
	}
	return out
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

func cloneScoreMap(in map[string]int) map[string]int {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
