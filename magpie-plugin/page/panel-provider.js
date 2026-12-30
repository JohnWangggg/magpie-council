// Magpie Provider editor panel for Magpie Council.
// Runs in Magpie's strict sandbox (connect-src 'none') and uses only the
// bridge's context.provider and usage:summary permission.
(() => {
  const TEXT = {
    en: {
      loading: "Reading 7-day provider activity…",
      noProvider: "Open a saved provider to inspect its 7-day council readiness.",
      ready: (name) => `Ready for multi-model council debates with ${name}.`,
      noRecent: (name) => `No 7-day gateway traffic recorded for ${name} yet.`,
      calls: (n) => `${n} calls (7d)`,
      cost: (v) => `$${v}`,
      modelsLabel: (n) => `${n} active model${n === 1 ? "" : "s"}`,
      copy: "Copy CLI",
      copied: "Copied",
      hint: "Tip: right-click this provider in Magpie → Convene Council to launch a debate across all its models.",
    },
    "zh-Hans": {
      loading: "正在读取近 7 天供应商用量…",
      noProvider: "打开已保存的供应商即可查看其议会就绪状态。",
      ready: (name) => `${name} 已可用于多模型议会辩论。`,
      noRecent: (name) => `${name} 近 7 天暂无网关调用记录。`,
      calls: (n) => `近 7 天 ${n} 次调用`,
      cost: (v) => `$${v}`,
      modelsLabel: (n) => `${n} 个活跃模型`,
      copy: "复制命令",
      copied: "已复制",
      hint: "提示：在左侧供应商列表右键点击该供应商 →「召开多模型议会」，即可直接用它的全部模型开会。",
    },
    "zh-Hant": {
      loading: "正在讀取近 7 天供應商用量…",
      noProvider: "開啟已儲存的供應商即可檢視其議會就緒狀態。",
      ready: (name) => `${name} 已可用於多模型議會辯論。`,
      noRecent: (name) => `${name} 近 7 天尚無閘道呼叫紀錄。`,
      calls: (n) => `近 7 天 ${n} 次呼叫`,
      cost: (v) => `$${v}`,
      modelsLabel: (n) => `${n} 個活躍模型`,
      copy: "複製指令",
      copied: "已複製",
      hint: "提示：在左側供應商列表右鍵點擊該供應商 →「召開多模型議會」，即可直接以全部模型開會。",
    },
  };

  function resolveLocale(raw) {
    const norm = String(raw || navigator.language || "en")
      .toLowerCase()
      .replaceAll("_", "-");
    const parts = norm.split("-");
    if (parts[0] === "zh") {
      if (parts.includes("hant") || (!parts.includes("hans") && parts.some((p) => ["tw", "hk", "mo"].includes(p)))) {
        return "zh-Hant";
      }
      return "zh-Hans";
    }
    return "en";
  }

  function formatUSD(v) {
    const n = Number(v);
    if (!Number.isFinite(n) || n <= 0) return "0.00";
    if (n < 0.01) return n.toFixed(4);
    return n.toFixed(2);
  }

  function extractModels(summary) {
    if (!summary || typeof summary !== "object") return [];
    const list = summary.models || summary.topModels || summary.top_models || summary.byModel || [];
    return Array.isArray(list) ? list : [];
  }

  function matchProviderModels(summary, providerId) {
    const id = String(providerId || "").trim().toLowerCase();
    if (!id) return [];
    const prefix = id + "/";
    return extractModels(summary)
      .map((item) => {
        const modelId = String(item?.model || item?.id || item?.name || "").trim();
        const itemProv = String(item?.provider || "").trim().toLowerCase();
        const calls = Number(item?.calls ?? item?.requests ?? item?.count ?? 0) || 0;
        const cost = Number(item?.cost ?? item?.cost_usd ?? item?.usd ?? 0) || 0;
        return { modelId, itemProv, calls, cost };
      })
      .filter((m) => m.modelId && (m.itemProv === id || m.modelId.toLowerCase().startsWith(prefix)))
      .slice(0, 5);
  }

  function quoteArg(v) {
    const s = String(v || "").trim();
    if (/^[A-Za-z0-9._:@/-]+$/.test(s)) return s;
    return JSON.stringify(s);
  }

  const statusEl = document.getElementById("status");
  const statsEl = document.getElementById("stats");
  const modelsEl = document.getElementById("models");
  const cmdRowEl = document.getElementById("cmdRow");
  const cmdEl = document.getElementById("cmd");
  const copyBtn = document.getElementById("copyBtn");
  const hintEl = document.getElementById("hint");

  let locale = resolveLocale(navigator.language);
  let state = { provider: null, matches: [], loaded: false };

  function render() {
    const t = TEXT[locale] || TEXT.en;
    document.documentElement.lang = locale;
    if (hintEl) hintEl.textContent = t.hint;
    if (!state.loaded) {
      if (statusEl) statusEl.textContent = t.loading;
      return;
    }
    const prov = state.provider;
    if (!prov?.id) {
      if (statusEl) statusEl.textContent = t.noProvider;
      if (statsEl) statsEl.hidden = true;
      if (modelsEl) modelsEl.hidden = true;
      if (cmdRowEl) cmdRowEl.hidden = true;
      return;
    }

    const displayName = prov.name || prov.id;
    const matches = state.matches;
    if (statusEl) {
      statusEl.textContent = matches.length ? t.ready(displayName) : t.noRecent(displayName);
    }

    if (statsEl) {
      statsEl.textContent = "";
      if (matches.length) {
        const totalCalls = matches.reduce((a, m) => a + m.calls, 0);
        const totalCost = matches.reduce((a, m) => a + m.cost, 0);
        const addChip = (label, muted = false) => {
          const span = document.createElement("span");
          span.className = muted ? "chip muted" : "chip";
          span.textContent = label;
          statsEl.appendChild(span);
        };
        addChip(t.modelsLabel(matches.length));
        if (totalCalls > 0) addChip(t.calls(totalCalls), true);
        if (totalCost > 0) addChip(t.cost(formatUSD(totalCost)), true);
        statsEl.hidden = false;
      } else {
        statsEl.hidden = true;
      }
    }

    if (modelsEl) {
      modelsEl.textContent = "";
      for (const m of matches) {
        const row = document.createElement("div");
        row.className = "model-row";
        const name = document.createElement("span");
        name.className = "model-id";
        name.textContent = m.modelId;
        const meta = document.createElement("span");
        meta.className = "model-meta";
        const parts = [];
        if (m.calls > 0) parts.push(`${m.calls}×`);
        if (m.cost > 0) parts.push(t.cost(formatUSD(m.cost)));
        meta.textContent = parts.join(" · ");
        row.appendChild(name);
        row.appendChild(meta);
        modelsEl.appendChild(row);
      }
      modelsEl.hidden = matches.length === 0;
    }

    const cliCmd = `magpie-council debate --provider ${quoteArg(prov.id)} --all-models "<topic>"`;
    if (cmdEl) cmdEl.textContent = cliCmd;
    if (copyBtn) {
      copyBtn.textContent = t.copy;
      copyBtn.onclick = async () => {
        try {
          if (navigator.clipboard?.writeText) {
            await navigator.clipboard.writeText(cliCmd);
            copyBtn.textContent = t.copied;
            setTimeout(() => {
              copyBtn.textContent = (TEXT[locale] || TEXT.en).copy;
            }, 1400);
          }
        } catch {}
      };
    }
    if (cmdRowEl) cmdRowEl.hidden = false;
  }

  (async () => {
    render();
    const ready = await Promise.resolve(window.magpie?.ready).catch(() => null);
    if (ready?.lang) locale = resolveLocale(ready.lang);
    window.magpie?.onTheme?.((t) => {
      if (t?.lang) {
        locale = resolveLocale(t.lang);
        render();
      }
    });

    const prov = window.magpie?.context?.provider || null;
    let summary = null;
    if (prov?.id && typeof window.magpie?.read === "function") {
      try {
        summary = await window.magpie.read("usage:summary", { period: "7d" });
      } catch {}
    }
    state = {
      provider: prov,
      matches: prov?.id ? matchProviderModels(summary, prov.id) : [],
      loaded: true,
    };
    render();
  })();
})();
