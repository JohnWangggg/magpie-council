# Karpathy llm-council issue replies (2026-12-05)

Three open threads map directly to features shipped in v0.2.16. These are **not** patches to
`karpathy/llm-council` and do not ask the author to maintain anything — the repo is explicitly
unmaintained. Post only where the reply adds a concrete, tested answer; do not paste the same text
into unrelated threads.

Repo: https://github.com/JohnWangggg/magpie-council (MIT, v0.2.16)
Card: `site/assets/share-card.png` (1840×2124, real dashboard export)

---

## #3 — Chairman over-influence in council system

https://github.com/karpathy/llm-council/issues/3

> For anyone still landing here: the chairman problem is real, but I don't think weighting the
> chairman's prose is the strongest lever. The chairman can still rewrite the consensus.
>
> What worked for me was changing the output contract instead:
>
> - Peer ranking is anonymous and feeds a Borda score, so the judge sees a ranking signal that is
>   independent of its own preference.
> - The judge must emit claims, each tied to a **verbatim quote** from a named seat + round. A quote
>   that doesn't match is marked as a miss, not silently accepted. Optional `file:line` sources are
>   checked against the session's context files; external URLs are shown but never marked verified.
> - The judge's recommendation is immutable. A human can adopt / revise / hold each claim; that
>   decision, note, and timestamp are persisted beside the judge's call and rendered into the
>   transcript and ADR.
> - Optional rubric weights (`security=40,performance=30`) force an explicit 0–10 score and a
>   one-line rationale per criterion, so "the chairman liked it" is not the whole record.
>
> That turns the chairman from "decider" into "editor whose edits are checkable". Separate
> implementation, not a fork or a patch to this repo:
> https://github.com/JohnWangggg/magpie-council — the dashboard exports a 2x PNG of the ledger if
> you want to see the format without running it.

Why this fits: the issue's proposals #3 (Borda), #5 (justification), #8 (fact-checking) and the
transparency goal. It does **not** claim chairman-weight normalization or multiple chairmen.

---

## #9 — A 10X improvement feature (rubric + iterative review)

https://github.com/karpathy/llm-council/issues/9

> The rubric is the highest-leverage piece here, and it is cheap to add: weighted criteria, a 0–10
> score per criterion, and a one-line rationale. I shipped that as
> `--criteria "security=40,performance=30,maintainability=30"`; the judge has to fill the scores and
> they are rendered into the verdict.
>
> The expensive part of your loop is the iterative redraft/refute cycle. I kept a cheaper subset:
> blind openings, anonymous cross-exam, then a claim ledger with verbatim quotes. Best-of-N
> (`--drafts 2` / `3`) covers some of the sampling benefit at N+1 opening calls per seat, but it is
> not the same as multiple revision rounds.
>
> If you want to experiment: https://github.com/JohnWangggg/magpie-council (separate project, MIT,
> v0.2.16). I'd be curious whether the rubric alone gets most of the gain in your workflow, or
> whether the redraft loop is doing the real work.

Why this fits: the issue is exactly rubric + multi-round review. Be explicit that only the rubric and
one-shot Best-of-N are implemented; do not imply the 95%-convergence loop exists.

---

## #13 — Multi-sample "Drafts" per model with UI slider

https://github.com/karpathy/llm-council/issues/13

> I implemented this as a CLI/MCP option rather than a UI slider: `--drafts 2` (range 1–3) generates
> N blind openings per seat, then the **same seat** picks its strongest draft with a short rationale.
> All drafts (truncated), the chosen index, and the reason are persisted in `session.json`, so you
> can audit why one was picked.
>
> Cost is explicit: N+1 opening calls per seat (the selector call included), default 1. On a 3-seat
> council, opening calls go from 3 to 9 with `--drafts 2`. I kept it off by default because the
> quality gain is task-dependent and the bill is real.
>
> One design difference from the proposal: I don't pass all N drafts to the judge. Each seat
> self-selects first, then the selected draft enters the debate. Passing 12 drafts to the judge is
> possible, but it makes the judge's context and cost explode, and it weakens the blind-opening
> property.
>
> MCP exposes the same field (`drafts`). A slider would be easy on top of the field if someone wants
> to wire the UI. Separate project, not a patch to this repo:
> https://github.com/JohnWangggg/magpie-council.

Why this fits: the issue asks for Best-of-N drafts. Ours is 1–3, opt-in, N+1 calls, with audited
selection. It is **not** a UI slider and does not pass all drafts to the chairman; say so.

---

## Posting rules

1. Reply only if the thread is still open and the last comment is not already pointing at a better
   answer. #3 has a fork link (`gmgeorg/llm-council-ranking-members`); acknowledge that ranking is a
   valid approach, don't pretend ours is the only one.
2. Disclose that this is a separate project in the first reply; never imply it is a PR.
3. Do not mass-post the same text. Each reply above is specific to its issue.
4. Link the repo once per reply, not the demo GIF, landing page, npm, and MCP registry all at once.
5. If someone asks for a direct comparison, point to the table in `README.md` and the landing page,
   not to a wall of claims.
