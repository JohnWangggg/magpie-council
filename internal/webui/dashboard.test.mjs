import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const html = readFileSync(new URL('./dashboard.html', import.meta.url), 'utf8');
const script = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace('__COUNCIL_CONFIG_PLACEHOLDER__', '{}');

function dashboard(lang, stubs = {}) {
  // Run the embedded dashboard without boot requests, timers, or a gateway.
  const startup = script.indexOf('  // Smooth 1s elapsed timer');
  assert.ok(startup > 0);
  const elements = new Map();
  const listeners = new Map();
  const dispatch = (type, event) => Promise.all((listeners.get(type) || []).map(fn => fn(event)));
  const getElementById = (id) => {
    if (!elements.has(id)) elements.set(id, {
      dataset: {}, innerHTML: '', hidden: true, querySelectorAll: () => [], setAttribute() {}, classList: { toggle() {} },
      querySelector(selector) {
        const retry = this.innerHTML.match(/data-load-retry="(list|detail)"/);
        return selector === '[data-load-retry]' && retry
          ? (this.retry = { dataset: { loadRetry: retry[1] } }) : null;
      },
    });
    return elements.get(id);
  };
  const ctx = vm.createContext({
    URLSearchParams, location: { search: `?lang=${lang}&theme=light` },
    window: { matchMedia: () => ({ matches: true, addEventListener() {} }) },
    setTimeout() {},
    ...stubs,
    document: {
      getElementById, documentElement: { dataset: {} }, querySelectorAll: () => [],
      addEventListener(type, fn) { listeners.set(type, [...(listeners.get(type) || []), fn]); },
      body: { classList: { remove() {}, contains() { return false; } } }, ...stubs.document,
    },
  });
  vm.runInContext(script.slice(0, startup) + `
    Object.assign(globalThis, { loadSessions, selectSession, refreshActiveSession, renderStage, connectMagpieBridge, mergeProvidersList, openRunModal, applyRunPreset, renderHostUsage, getProviders: () => providers });
    globalThis.render = (items, filter, detail) => {
      listLoaded = true;
      sessions = items;
      railFilter = filter;
      activeSession = detail;
      activeID = detail?.id;
      renderRail();
      if (detail) renderStage(true);
    };
  })();`, ctx);
  return { ...ctx, getElementById, dispatch };
}

for (const [lang, live, interrupted, pending, filterLabel] of [
  ['en', 'Active runner (lock held)', 'Interrupted', 'No runner lock detected yet', 'Live (1)'],
  ['zh', '执行中（持锁）', '运行中断', '暂未检测到执行锁', '活跃 (1)'],
]) {
  test(`dashboard distinguishes saved running sessions (${lang})`, () => {
    const { render, getElementById } = dashboard(lang);
    const items = [
      { id: 'held', status: 'running', runner_active: true },
      { id: 'stale', status: 'running', orphaned: true },
      { id: 'fresh', status: 'running' },
    ];
    render(items, 'all');
    const rows = getElementById('sessionList').innerHTML;
    for (const label of [live, interrupted, pending]) assert.ok(rows.includes(label), rows);
    render(items, 'running');
    assert.equal(getElementById('fltRunning').textContent, filterLabel);
    const filtered = getElementById('sessionList').innerHTML;
    assert.match(filtered, /data-id="held"/);
    assert.doesNotMatch(filtered, /data-id="(?:stale|fresh)"/);
  });
}

test('interrupted detail explains zero rounds and the existing +1 action', () => {
  const { render, getElementById } = dashboard('en');
  const interrupted = { id: 'stale', status: 'running', orphaned: true, seats: [{ label: 'A' }] };
  render([interrupted], 'all', interrupted);
  assert.match(getElementById('stage').innerHTML, /No round records were saved/);
  assert.doesNotMatch(getElementById('stage').innerHTML, /id="toggleFuBtn"/);
  const saved = { ...interrupted, rounds: [{ number: 1, statements: [] }] };
  render([saved], 'all', saved);
  const detail = getElementById('stage').innerHTML;
  assert.match(detail, /id="toggleFuBtn"/);
  assert.match(detail, /adds one round, then runs the judge/);
  assert.match(detail, /does not replay/);
  assert.match(detail, /may be partial/);
});

const ok = (data) => ({ ok: true, json: async () => data });

test('list distinguishes loading, first failure and verified empty; preserves successful rows on failure', async () => {
  let reply = { ok: false, status: 503, json: async () => ({}) };
  const ui = dashboard('en', { fetch: async () => reply });
  const list = ui.getElementById('sessionList');
  const status = ui.getElementById('sessionListStatus');
  const stage = ui.getElementById('stage');
  const first = ui.loadSessions();
  assert.match(status.innerHTML, /Loading sessions/);
  await first;
  assert.match(status.innerHTML, /Could not load sessions.*Retry/s);
  assert.match(stage.innerHTML, /Could not load sessions.*Retry/s);
  assert.doesNotMatch(list.innerHTML, /No sessions yet/);
  reply = { ok: true, json: async () => { throw new SyntaxError('not JSON'); } };
  await ui.loadSessions();
  assert.match(status.innerHTML, /Could not load sessions/);
  reply = ok({ sessions: [] });
  await stage.retry.onclick();
  assert.match(list.innerHTML, /No sessions yet/);
  assert.match(stage.innerHTML, /class="empty-state"/);
  reply = ok({ sessions: [{ id: 'a', status: 'completed' }] });
  await ui.loadSessions();
  assert.match(list.innerHTML, /data-id="a"/);
  reply = { ok: false, status: 503, json: async () => ({}) };
  await ui.loadSessions();
  assert.match(list.innerHTML, /data-id="a"/);
  assert.match(status.innerHTML, /out of date/);
  reply = ok({ sessions: [] });
  await ui.loadSessions();
  assert.match(list.innerHTML, /No sessions yet/);
  assert.equal(status.innerHTML, '');
});

test('detail failure offers retry and an older request cannot replace a newer selection', async () => {
  let resolveA;
  let failB = true;
  const ui = dashboard('en', { fetch: (url) => {
    if (url.endsWith('/a')) return new Promise(resolve => { resolveA = resolve; });
    return Promise.resolve(failB ? { ok: false, status: 503, json: async () => ({}) }
      : ok({ id: 'b', status: 'completed', topic: 'Current B' }));
  } });
  const a = ui.selectSession('a');
  const stage = ui.getElementById('stage');
  assert.match(stage.innerHTML, /Loading session details/);
  await ui.selectSession('b');
  assert.match(stage.innerHTML, /Could not load session details.*Retry/s);
  assert.doesNotMatch(stage.innerHTML, /class="empty-state"/);
  failB = false;
  await stage.retry.onclick();
  assert.match(stage.innerHTML, /Current B/);
  resolveA(ok({ id: 'a', status: 'completed', topic: 'Old A' }));
  await a;
  assert.match(stage.innerHTML, /Current B/);
  assert.doesNotMatch(stage.innerHTML, /Old A/);
});

test('a session missing from the recent list stays selected until its detail is confirmed missing', async () => {
  const a = { id: 'a', status: 'completed', topic: 'Current older session' };
  const b = { id: 'b', status: 'completed', topic: 'Remaining session' };
  let recent = [a, b];
  let detailA = ok(a);
  let detailReads = 0;
  const ui = dashboard('en', { fetch: async url => {
    if (url.endsWith('/a')) { detailReads++; return detailA; }
    if (url.endsWith('/b')) return ok(b);
    return ok({ sessions: recent });
  } });
  const stage = ui.getElementById('stage');
  await ui.loadSessions();
  await ui.refreshActiveSession();
  assert.match(stage.innerHTML, /Current older session/);

  // An empty recent list is not enough to conclude the selected record is gone.
  recent = [];
  const before = detailReads;
  await ui.loadSessions(true);
  assert.equal(detailReads, before + 1);
  await ui.refreshActiveSession();
  assert.match(stage.innerHTML, /Current older session/);

  recent = [b];
  detailA = { ok: false, status: 500, json: async () => ({ error: 'read failed' }) };
  await ui.loadSessions(true);
  await ui.refreshActiveSession();
  assert.match(stage.innerHTML, /Current older session/);

  detailA = { ok: false, status: 404, json: async () => ({ code: 'session_not_found' }) };
  await ui.loadSessions(true);
  await ui.refreshActiveSession();
  assert.match(stage.innerHTML, /Remaining session/);
  assert.doesNotMatch(stage.innerHTML, /Current older session/);
});

for (const [lang, manual] of [['en', /copy manually/i], ['zh', /手动复制/]]) {
  test(`empty-state copy handles rejection, false fallback and fallback cleanup (${lang})`, async () => {
    const button = { dataset: { copy: 'synthetic command' } };
    let fallbackResult = false;
    const attached = new Set();
    const ui = dashboard(lang, {
      navigator: { clipboard: { writeText: async () => { throw new Error('denied'); } } },
      document: {
        body: { appendChild: (node) => attached.add(node), removeChild: (node) => attached.delete(node) },
        createElement: () => ({ style: {}, select() {} }),
        execCommand: () => { if (fallbackResult === null) throw new Error('denied'); return fallbackResult; },
        querySelectorAll: (selector) => selector === '.copy-btn' ? [button] : [],
      },
      fetch: async () => ok({ sessions: [] }),
    });
    await ui.loadSessions();
    ui.renderStage();
    for (fallbackResult of [false, null]) {
      await button.onclick();
      assert.match(button.textContent, manual);
      assert.equal(attached.size, 0);
    }
    fallbackResult = true;
    await button.onclick();
    assert.equal(button.textContent, lang === 'en' ? 'Copied' : '已复制');
    assert.equal(attached.size, 0);
  });
}

for (const [lang, more, audit] of [['en', 'More', 'Audit'], ['zh', '更多', '审计']]) {
  test(`verdict keeps Audit at the first level and groups secondary actions in More (${lang})`, () => {
    const ui = dashboard(lang);
    const s = { id: 'v', status: 'completed', verdict: { summary: 'Synthetic verdict' }, receipt_url: 'receipt?token=stub' };
    ui.render([s], 'all', s);
    const content = ui.getElementById('stage').innerHTML;
    const disclosure = content.match(/<details[^>]*id="verdictMore"[^>]*>([\s\S]*?)<\/details>/);
    assert.ok(disclosure, content);
    assert.doesNotMatch(disclosure[0].split('>')[0], /\bopen\b/);
    assert.match(disclosure[1], new RegExp(`<summary[^>]*>${more}</summary>`));
    for (const id of ['shareImageBtn', 'copyVerdictBtn', 'exportAdrBtn']) {
      assert.match(disclosure[1], new RegExp(`id="${id}"`));
      assert.doesNotMatch(content.replace(disclosure[0], ''), new RegExp(`id="${id}"`));
    }
    assert.match(content.replace(disclosure[0], ''), new RegExp(`id="auditBtn"[^>]*>${audit}</button>`));
    for (const kind of ['receipt', 'report']) assert.match(content, new RegExp(`data-link="${kind}"`));
  });
}

test('More closes on Escape and outside clicks without taking focus from an outside control', async () => {
  const ui = dashboard('en');
  const more = ui.getElementById('verdictMore');
  const toggle = ui.getElementById('verdictMoreToggle');
  const inside = { closest: () => null };
  const outside = { closest: () => null };
  more.contains = el => el === inside;
  toggle.focus = () => { ui.document.activeElement = toggle; };
  more.open = true;
  ui.document.activeElement = inside;
  await ui.dispatch('click', { target: inside });
  assert.equal(more.open, true);
  await ui.dispatch('keydown', { key: 'Escape', target: inside, preventDefault() {} });
  assert.equal(more.open, false);
  assert.equal(ui.document.activeElement, toggle);
  more.open = true;
  ui.document.activeElement = outside;
  await ui.dispatch('click', { target: outside });
  assert.equal(more.open, false);
  assert.equal(ui.document.activeElement, outside);
});

test('unchanged list and detail refreshes do not replace their DOM', async () => {
  const s = { id: 'stable', status: 'completed', updated_at: '2025-01-01T00:00:00Z', verdict: { summary: 'Stable verdict' } };
  const ui = dashboard('en', { fetch: async url => ok(url.endsWith('/stable') ? s : { sessions: [s] }) });
  await ui.loadSessions();
  await ui.refreshActiveSession();
  for (const id of ['sessionList', 'stage']) {
    const el = ui.getElementById(id);
    const before = el.innerHTML;
    assert.match(before, id === 'stage' ? /Stable verdict/ : /data-id="stable"/);
    Object.defineProperty(el, 'innerHTML', { get: () => before, set: () => assert.fail(`${id} DOM was replaced`) });
  }
  await ui.loadSessions(true);
  await ui.refreshActiveSession();
});

test('mergeProvidersList enriches display names and keeps bridge-only providers selectable', () => {
  const ui = dashboard('en');
  const merged = ui.mergeProvidersList(
    [{ provider: 'anthropic', display_name: 'anthropic', model_count: 3, quota_status: 'healthy' }],
    [
      { id: 'anthropic', name: 'Claude 订阅' },
      { id: 'deepseek', name: 'DeepSeek 官方' },
    ],
  );
  assert.equal(merged.length, 2);
  assert.equal(merged[0].provider, 'anthropic');
  assert.equal(merged[0].display_name, 'Claude 订阅');
  assert.equal(merged[0].model_count, 3);
  assert.equal(merged[1].provider, 'deepseek');
  assert.equal(merged[1].display_name, 'DeepSeek 官方');
  assert.equal(merged[1].model_count, 0);
});

test('Magpie bridge reads providers:list and usage:summary and handles live provider/agent actions', async () => {
  const winListeners = new Map();
  const sent = [];
  let postReply;
  const parentWin = {
    postMessage(msg) {
      sent.push(msg);
      if (msg.method === 'hello') {
        postReply({ magpie: 1, id: msg.id, result: { dark: false, lang: 'en', tokens: { bg: '#ffffff' } } });
      } else if (msg.method === 'read' && msg.params?.name === 'providers:list') {
        postReply({ magpie: 1, id: msg.id, result: [{ id: 'openai', name: 'OpenAI Team' }] });
      } else if (msg.method === 'read' && msg.params?.name === 'usage:summary') {
        postReply({ magpie: 1, id: msg.id, result: { calls: 14, cost: 0.42 } });
      }
    },
  };
  const winObj = {
    parent: parentWin,
    matchMedia: () => ({ matches: true, addEventListener() {} }),
    addEventListener(type, fn) { winListeners.set(type, [...(winListeners.get(type) || []), fn]); },
  };
  postReply = (data) => {
    for (const fn of winListeners.get('message') || []) fn({ source: parentWin, data });
  };

  const ui = dashboard('en', {
    window: winObj,
    clearTimeout() {},
    document: {
      documentElement: { dataset: {}, style: { setProperty() {} } },
    },
  });
  // Make select options inspectable when openRunModal runs.
  for (const id of ['runProvider', 'runMode', 'runPreset', 'runCost']) {
    const el = ui.getElementById(id);
    el.options = [];
    el.insertAdjacentHTML = () => {};
  }

  const connected = await ui.connectMagpieBridge();
  assert.equal(connected, true);
  assert.equal(ui.getProviders().some(p => p.provider === 'openai' && p.display_name === 'OpenAI Team'), true);

  const usageCard = ui.getElementById('hostUsageCard');
  assert.equal(usageCard.hidden, false);
  assert.match(usageCard.innerHTML, /Magpie today/);
  assert.match(usageCard.innerHTML, /\$0\.42/);
  assert.match(usageCard.innerHTML, /14 calls/);

  // Live agent menu action opens Quick Run prefilled for that agent with scenario cards.
  postReply({ magpie: 1, event: 'action', data: { id: 'debate-agent', agent: { id: 'claude-code', name: 'Claude Code' } } });
  assert.equal(ui.getElementById('runModal').hidden, false);
  assert.match(ui.getElementById('runContext').value, /Claude Code/);
  assert.match(ui.getElementById('runPresetGrid').innerHTML, /data-preset="code_review"/);
  assert.match(ui.getElementById('runPresetGrid').innerHTML, /data-preset="security"/);

  // Switching preset updates topic placeholder to the chosen scenario.
  ui.applyRunPreset('security');
  assert.equal(ui.getElementById('runPreset').value, 'security');
  assert.match(ui.getElementById('runTopic').placeholder, /Audit/i);
});

test('verdict renders host_position and claim override requires a reason while agreeing stays one-click', async () => {
  const posts = [];
  const session = {
    id: 's-prior',
    status: 'completed',
    topic: 'SQLite vs Postgres',
    host_position: 'Leaning SQLite before seeing any seat.',
    git_diff_spec: 'staged',
    seats: [
      { label: 'Participant A', persona: 'Architect', persona_title: 'Architect', stance: 'for', model_id: 'm/a' },
      { label: 'Participant B', persona: 'RedTeam', persona_title: 'RedTeam', stance: 'against', model_id: 'm/b' },
    ],
    verdict: {
      judge_model: 'judge/a',
      summary: 'Start on SQLite.',
      claims: [{ id: 'C1', claim: 'SQLite handles single-node writes', decision: 'approve' }],
    },
  };
  const ui = dashboard('en', {
    window: { matchMedia: () => ({ matches: true, addEventListener() {} }), prompt: () => 'alice' },
    fetch: async (url, init) => {
      posts.push({ url, body: JSON.parse(init.body) });
      return ok({ ...session, verdict: { ...session.verdict, claims: [{ ...session.verdict.claims[0], operator_decision: JSON.parse(init.body).decision, operator_note: JSON.parse(init.body).note }] } });
    },
  });
  ui.render([session], 'all', session);
  const stageHTML = ui.getElementById('stage').innerHTML;
  assert.match(stageHTML, /Pre-debate stance/);
  assert.match(stageHTML, /Leaning SQLite before seeing any seat\./);
  assert.match(stageHTML, /git diff: staged/);
  assert.match(stageHTML, /stance-pill for[^>]*>For</);
  assert.match(stageHTML, /stance-pill against[^>]*>Against</);

  // Build minimal DOM handles for clicking claim resolve buttons.
  const classes = new Set();
  let focused = false;
  const noteInput = {
    value: '',
    classList: { add: (c) => classes.add(c), remove: (c) => classes.delete(c) },
    focus: () => { focused = true; },
    closest: (sel) => sel === '[data-claim-note]' ? noteInput : (sel === '.claim-card' ? card : null),
  };
  const hintEl = { hidden: true, textContent: '' };
  const card = {
    querySelector: (sel) => sel === '[data-claim-note]' ? noteInput : (sel === '[data-claim-reason-hint]' ? hintEl : null),
  };
  const makeBtn = (decision) => ({
    dataset: { claimResolve: decision, claimIdx: '0' },
    closest: (sel) => sel === '[data-claim-resolve]' ? makeBtn(decision) : (sel === '.claim-card' ? card : null),
  });

  // 1) Overriding approve -> hold with empty note is blocked and prompts for reason.
  await ui.dispatch('click', { target: makeBtn('hold') });
  assert.equal(posts.length, 0);
  assert.equal(hintEl.hidden, false);
  assert.match(hintEl.textContent, /requires a brief reason/i);
  assert.equal(classes.has('needs-reason'), true);
  assert.equal(focused, true);

  // 2) Typing a reason clears the warning and allows the override POST.
  noteInput.value = 'Need multi-region writes next quarter';
  await ui.dispatch('input', { target: noteInput });
  assert.equal(classes.has('needs-reason'), false);
  assert.equal(hintEl.hidden, true);

  await ui.dispatch('click', { target: makeBtn('hold') });
  assert.equal(posts.length, 1);
  assert.equal(posts[0].body.decision, 'hold');
  assert.equal(posts[0].body.note, 'Need multi-region writes next quarter');

  // 3) Agreeing with the judge (approve) works with an empty note in one click.
  noteInput.value = '';
  await ui.dispatch('click', { target: makeBtn('approve') });
  assert.equal(posts.length, 2);
  assert.equal(posts[1].body.decision, 'approve');
});
