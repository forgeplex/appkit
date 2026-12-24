import { initI18n, t, groupLabel, groupDesc } from '/i18n.js';

const state = {
  snap: null,
  groupMode: 'swimlanes',
  drillTarget: null,
  selectedNodeId: null,
  activeTarget: 'all',
  edges: { compose: false, contract: true, event: true },
  pan: { x: 0, y: 0, scale: 1 },
  routeViewMode: 'grouped',
  contractKindFilter: 'all',
  selectedContractOrEvent: null,
  selectedSchemaRepo: null,
  schemaScope: 'all', // 'all' | 'local' | 'shared'
  highlightTable: null,
  expandedRouteIds: new Set(),
  checkReport: null,
  checkStatusByRepo: new Map(),
  selectedCheckRepo: null,
  activePlan: null,
  runtimeData: null,
  runtimeIsDemo: false,
  outboxData: null,
  scaffoldData: null,
  selectedScaffoldFile: null,
};

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

function esc(str) {
  return String(str ?? '')
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

function truncate(s, maxLen) {
  if (!s || s.length <= maxLen) return s || '';
  return s.slice(0, maxLen - 1) + '…';
}

/* ============================================================
   1. Dark Mode Toggle (modern-web-guidance: dark-mode-toggle)
   ============================================================ */
function initThemeToggle() {
  const meta = document.querySelector('meta[name="color-scheme"]');
  const btn = $('#btnThemeToggle');

  function currentSystemScheme() {
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }
  function currentRenderedScheme() {
    let stored = null;
    try { stored = localStorage.getItem('color-scheme'); } catch (_) {}
    if (stored === 'light' || stored === 'dark') return stored;
    return currentSystemScheme();
  }
  function syncFromStorage() {
    let stored = null;
    try { stored = localStorage.getItem('color-scheme'); } catch (_) {}
    meta.content = (stored === 'light' || stored === 'dark') ? stored : 'light dark';
  }

  btn.addEventListener('click', () => {
    const target = currentRenderedScheme() === 'dark' ? 'light' : 'dark';
    if (target === currentSystemScheme()) {
      try { localStorage.removeItem('color-scheme'); } catch (_) {}
      meta.content = 'light dark';
    } else {
      try { localStorage.setItem('color-scheme', target); } catch (_) {}
      meta.content = target;
    }
  });
  window.addEventListener('storage', (e) => {
    if (e.key === 'color-scheme') syncFromStorage();
  });
}

/* ============================================================
   2. Tabs (modern-web-guidance: tabs)
   ============================================================ */
function initTabs() {
  const tablist = $('.tablist');
  const tabs = $$('[role="tab"]', tablist);
  const panels = $$('[role="tabpanel"]');

  function selectTab(targetTab, focusTab = false) {
    const panelId = targetTab.dataset.panel;
    for (const tab of tabs) {
      const active = tab === targetTab;
      tab.setAttribute('aria-selected', String(active));
      tab.toggleAttribute('focusgroupstart', active);
    }
    for (const panel of panels) {
      const active = panel.id === panelId;
      if (active) {
        panel.removeAttribute('hidden');
        panel.setAttribute('tabindex', '0');
      } else {
        panel.setAttribute('hidden', 'until-found');
        panel.removeAttribute('tabindex');
      }
    }
    targetTab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    if (focusTab) targetTab.focus();
    if (panelId === 'panel-topology') {
      requestAnimationFrame(() => fitTopology());
    }
  }

  tabs.forEach((tab, idx) => {
    tab.addEventListener('click', () => selectTab(tab));
    tab.addEventListener('keydown', (e) => {
      if (['ArrowRight', 'ArrowLeft', 'Home', 'End'].includes(e.key)) {
        e.preventDefault();
        let next = idx;
        if (e.key === 'ArrowRight') next = (idx + 1) % tabs.length;
        if (e.key === 'ArrowLeft') next = (idx - 1 + tabs.length) % tabs.length;
        if (e.key === 'Home') next = 0;
        if (e.key === 'End') next = tabs.length - 1;
        selectTab(tabs[next], true);
      }
    });
  });

  panels.forEach((panel) => {
    panel.addEventListener('beforematch', () => {
      const tab = tabs.find((t) => t.dataset.panel === panel.id);
      if (tab) selectTab(tab);
    });
  });

  return { selectTabById: (id) => { const tab = document.getElementById(id); if (tab) selectTab(tab); } };
}

/* ============================================================
   3. Light-Dismiss Modal Dialogs (modern-web-guidance)
   ============================================================ */
function wireLightDismissFallback(dialog) {
  if (!('closedBy' in HTMLDialogElement.prototype)) {
    dialog.addEventListener('click', (event) => {
      if (event.target !== dialog) return;
      const rect = dialog.getBoundingClientRect();
      const inside = (
        rect.top <= event.clientY && event.clientY <= rect.top + rect.height &&
        rect.left <= event.clientX && event.clientX <= rect.left + rect.width
      );
      if (!inside) dialog.close();
    });
  }
}

function initDialogs() {
  const planDialog = $('#planDialog');
  $('#btnClosePlanDialog').addEventListener('click', () => planDialog.close());
  wireLightDismissFallback(planDialog);

  $('#btnCopyApplyCmd').addEventListener('click', async () => {
    const cmd = $('#planApplyCmd').textContent;
    if (!cmd) return;
    try {
      await navigator.clipboard.writeText(cmd);
      const btn = $('#btnCopyApplyCmd');
      btn.textContent = t('action.copied');
      setTimeout(() => { btn.textContent = t('plan.copyCmd'); }, 1400);
    } catch (_) {}
  });

  const searchDialog = $('#searchDialog');
  $('#btnCloseSearchDialog').addEventListener('click', () => searchDialog.close());
  wireLightDismissFallback(searchDialog);

  const scaffoldDialog = $('#scaffoldDialog');
  $('#btnCloseScaffoldDialog').addEventListener('click', () => scaffoldDialog.close());
  wireLightDismissFallback(scaffoldDialog);

  // Plan Apply checkbox gating
  $('#chkConfirmApply').addEventListener('change', (e) => {
    $('#btnApplyPlan').disabled = !e.target.checked;
  });
  $('#btnApplyPlan').addEventListener('click', executePlanApply);
}

/* ============================================================
   4. Global Quick Search (⌘K)
   ============================================================ */
function initQuickSearch() {
  const dialog = $('#searchDialog');
  const input = $('#globalSearchInput');
  const resultsEl = $('#globalSearchResults');
  let activeIndex = 0;
  let currentMatches = [];

  function openSearch() {
    dialog.showModal();
    input.value = '';
    activeIndex = 0;
    renderResults('');
    input.focus();
  }

  function buildSearchIndex() {
    const s = state.snap;
    if (!s) return [];
    const items = [];
    for (const r of s.repos || []) {
      items.push({
        type: r.kind === 'system' ? t('search.type.system') : t('search.type.domain'),
        badgeClass: r.kind === 'system' ? 'badge-accent' : 'badge-ok',
        title: r.name,
        sub: `${groupLabel(r.category)} · ${(r.routes || []).length} routes · ${(r.tables || []).length} tables`,
        hay: `${r.name} ${r.domain} ${r.category} ${groupLabel(r.category)} ${r.module}`.toLowerCase(),
        action: () => jumpToDomain(r.name, true),
      });
    }
    for (const sub of s.subsystems || []) {
      items.push({
        type: sub.role,
        badgeClass: 'badge-accent',
        title: sub.name,
        sub: `${sub.relPath} · ${sub.goFiles}f · ${sub.lines}L`,
        hay: `${sub.name} ${sub.role} ${sub.relPath} ${(sub.contractDeps || []).join(' ')}`.toLowerCase(),
        action: () => {
          tabApi.selectTabById('tab-topology');
          state.drillTarget = sub.repo;
          state.selectedNodeId = sub.id;
          resetPan();
          renderTopology();
          renderInspector(sub.id);
        },
      });
    }
    for (const c of s.contracts || []) {
      items.push({
        type: t('search.type.contract'),
        badgeClass: 'badge-violet',
        title: c.package,
        sub: `${(c.methods || []).length} RPC · ${c.provider || 'external'}`,
        hay: `${c.package} ${c.system} ${c.provider || ''}`.toLowerCase(),
        action: () => jumpToContract(c.package),
      });
      for (const m of c.methods || []) {
        items.push({
          type: t('search.type.rpc'),
          badgeClass: 'badge-violet',
          title: `${c.package}.${m.name}`,
          sub: `${m.path} ${m.doc ? '· ' + m.doc : ''}`,
          hay: `${c.package} ${m.name} ${m.path} ${m.doc || ''}`.toLowerCase(),
          action: () => jumpToContract(c.package),
        });
      }
    }
    for (const r of s.repos || []) {
      for (const rt of r.routes || []) {
        items.push({
          type: t('search.type.route'),
          badgeClass: rt.security === 'public' ? 'badge-warn' : 'badge-ok',
          title: `${rt.method} ${rt.pattern}`,
          sub: `${rt.domain || rt.repo} · ${rt.permission || rt.security}`,
          hay: `${rt.method} ${rt.pattern} ${rt.domain} ${rt.permission || ''} ${rt.handler || ''}`.toLowerCase(),
          action: () => jumpToRoutes(rt.domain || rt.repo, rt.pattern),
        });
      }
      for (const tbl of r.tables || []) {
        items.push({
          type: t('search.type.table'),
          badgeClass: tbl.enableRls && tbl.forceRls ? 'badge-ok' : '',
          title: tableKey(tbl.schema, tbl.name),
          sub: `${(tbl.columns || []).length} cols · ${tbl.hasTenantId ? (tbl.enableRls && tbl.forceRls ? 'FORCE RLS' : 'RLS GAP') : t('schema.systemShared')}`,
          hay: `${tbl.schema} ${tbl.name} ${r.name}`.toLowerCase(),
          action: () => jumpToSchema(r.name, tableKey(tbl.schema, tbl.name)),
        });
      }
    }
    for (const ext of s.externalDomains || []) {
      for (const tbl of ext.tables || []) {
        items.push({
          type: t('search.type.table'),
          badgeClass: tbl.enableRls && tbl.forceRls ? 'badge-ok' : 'badge-cyan',
          title: tableKey(tbl.schema, tbl.name),
          sub: `shared domain-${ext.name} · ${(tbl.columns || []).length} cols`,
          hay: `${tbl.schema} ${tbl.name} domain-${ext.name} ${ext.name}`.toLowerCase(),
          action: () => jumpToSchema('ext:' + ext.name, tableKey(tbl.schema, tbl.name)),
        });
      }
    }
    for (const e of s.sharedEvents || []) {
      items.push({
        type: t('search.type.event'),
        badgeClass: 'badge-cyan',
        title: e.topic,
        sub: `${(e.publishers || []).join(', ') || 'inferred'} → ${(e.subscribers || []).join(', ') || '—'}`,
        hay: `${e.topic} ${e.constName || ''}`.toLowerCase(),
        action: () => jumpToEvent(e.topic),
      });
    }
    return items;
  }

  function renderResults(query) {
    const idx = buildSearchIndex();
    const q = query.trim().toLowerCase();
    currentMatches = (q ? idx.filter((it) => it.hay.includes(q)) : idx.slice(0, 16)).slice(0, 24);
    activeIndex = 0;

    if (!currentMatches.length) {
      resultsEl.innerHTML = `<div class="empty-hint"><p>${esc(t('search.empty', { q: query }))}</p></div>`;
      return;
    }

    resultsEl.innerHTML = currentMatches.map((m, i) => `
      <button type="button" class="search-result-btn ${i === 0 ? 'active' : ''}" data-idx="${i}">
        <span class="search-result-main">
          <span class="search-result-title">${esc(m.title)}</span>
          <span class="search-result-sub">${esc(m.sub)}</span>
        </span>
        <span class="badge ${m.badgeClass}">${esc(m.type)}</span>
      </button>
    `).join('');

    $$('.search-result-btn', resultsEl).forEach((btn) => {
      btn.addEventListener('click', () => {
        const item = currentMatches[Number(btn.dataset.idx)];
        dialog.close();
        item?.action();
      });
    });
  }

  input.addEventListener('input', () => renderResults(input.value));
  input.addEventListener('keydown', (e) => {
    if (!currentMatches.length) return;
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      activeIndex = (activeIndex + 1) % currentMatches.length;
      updateActive();
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      activeIndex = (activeIndex - 1 + currentMatches.length) % currentMatches.length;
      updateActive();
    } else if (e.key === 'Enter') {
      e.preventDefault();
      const item = currentMatches[activeIndex];
      dialog.close();
      item?.action();
    }
  });

  function updateActive() {
    $$('.search-result-btn', resultsEl).forEach((btn, i) => {
      btn.classList.toggle('active', i === activeIndex);
      if (i === activeIndex) btn.scrollIntoView({ block: 'nearest' });
    });
  }

  $('#btnQuickSearch').addEventListener('click', openSearch);
  window.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      if (dialog.open) dialog.close();
      else openSearch();
    }
  });
}

/* ============================================================
   5. Cross-View Navigation Helpers
   ============================================================ */
function jumpToDomain(repoName, drill = false) {
  tabApi.selectTabById('tab-topology');
  state.selectedNodeId = repoName;
  state.drillTarget = drill ? repoName : null;
  resetPan();
  renderTopology();
  renderInspector(repoName);
}

function jumpToRoutes(domain, query = '') {
  tabApi.selectTabById('tab-routes');
  $('#routeDomainFilter').value = domain || '';
  $('#routeSearch').value = query || '';
  updateRoutesView();
}

function jumpToContract(pkg) {
  tabApi.selectTabById('tab-contracts');
  state.selectedContractOrEvent = { kind: 'contract', id: pkg };
  renderContractsPanel(state.snap);
}

function jumpToEvent(topic) {
  tabApi.selectTabById('tab-contracts');
  state.selectedContractOrEvent = { kind: 'event', id: topic };
  renderContractsPanel(state.snap);
}

function tableKey(schema, name) {
  return schema ? `${schema}.${name}` : name;
}

function jumpToSchema(repoName, tableName = null) {
  tabApi.selectTabById('tab-schema');
  state.selectedSchemaRepo = repoName;
  state.highlightTable = tableName;
  renderSchemaPanel(state.snap);
  if (tableName) {
    requestAnimationFrame(() => {
      const card = document.querySelector(`.table-card[data-table="${CSS.escape(tableName)}"]`);
      if (card) {
        card.scrollIntoView({ behavior: 'smooth', block: 'center' });
        card.classList.add('highlight-flash');
        setTimeout(() => card.classList.remove('highlight-flash'), 1800);
      }
    });
  }
}

/* ============================================================
   6. Data Loading & KPI Strip
   ============================================================ */
async function loadWorkspace(refresh = false) {
  const btn = $('#btnRescan');
  btn.disabled = true;
  btn.textContent = refresh ? t('action.scanning') : t('action.loading');
  try {
    const res = await fetch(`/api/workspace${refresh ? '?refresh=1' : ''}`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    state.snap = await res.json();
    renderAll(true);
  } catch (err) {
    $('#workspaceRootLabel').textContent = `Scan error: ${err.message}`;
  } finally {
    btn.disabled = false;
    btn.textContent = t('action.rescan');
  }
}

function renderAll(resetView = false) {
  const s = state.snap;
  if (!s) return;

  $('#workspaceRootLabel').textContent = s.rootPath;
  $('#cliVersionBadge').textContent = s.appkitCliVersion || 'appkit';
  $('#count-routes').textContent = s.summary.routeCount;
  $('#count-contracts').textContent = s.summary.contractCount + s.summary.eventTopicCount;
  $('#count-schema').textContent = s.summary.tableCount;

  renderKPIs(s);
  renderTargetSwitcher(s);
  if (resetView) resetPan();
  renderTopology();
  renderRoutesPanel(s);
  renderContractsPanel(s);
  renderSchemaPanel(s);
  if (state.selectedNodeId) renderInspector(state.selectedNodeId);
  else renderEmptyInspector();

  if (state.checkReport) renderChecksReport();
  else renderChecksEmptyState();
  renderRouteDocLintCard(s);

  populateOutboxSchemaSelect(s);
  if (state.runtimeData) renderRuntimeProbeResult(state.runtimeData, state.runtimeIsDemo);
  if (state.outboxData) renderOutboxResult(state.outboxData);
}

function renderEmptyInspector() {
  $('#topologySidePanel').innerHTML = `
    <div class="empty-hint">
      <h3>${esc(t('topo.emptyTitle'))}</h3>
      <p>${t('topo.emptyBody')}</p>
      <p class="muted-note">${t('topo.emptyTip')}</p>
    </div>
  `;
}

function renderChecksEmptyState() {
  $('#checksTableBody').innerHTML = `
    <tr><td colspan="6" class="table-empty">${t('checks.emptyTable')}</td></tr>
  `;
}

function renderKPIs(s) {
  const tenantTotal = s.summary.tenantTableCount || 0;
  const rlsOk = tenantTotal - (s.summary.rlsGapCount || 0);
  const rlsPct = tenantTotal > 0 ? Math.round((rlsOk / tenantTotal) * 100) : 100;
  const cards = [
    { label: t('kpi.system'), val: `${s.summary.systemCount} + ${s.summary.subsystemCount}`, sub: t('kpi.systemSub', { sys: s.summary.systemCount, sub: s.summary.subsystemCount }) },
    { label: t('kpi.domains'), val: `${s.summary.domainCount} + ${s.summary.externalDomainCount}`, sub: t('kpi.domainsSub', { local: s.summary.domainCount, shared: s.summary.externalDomainCount }) },
    { label: t('kpi.contracts'), val: s.summary.contractCount, sub: t('kpi.contractsSub', { methods: s.summary.methodCount }) },
    { label: t('kpi.routes'), val: s.summary.routeCount, sub: t('kpi.routesSub', { decl: s.permAudit.totalDeclared, bound: s.permAudit.totalBound }) },
    { label: t('kpi.events'), val: s.summary.eventTopicCount, sub: t('kpi.eventsSub') },
    { label: t('kpi.rls'), val: `${rlsPct}%`, sub: t('kpi.rlsSub', { ok: rlsOk, total: tenantTotal }) },
  ];

  $('#kpiStrip').innerHTML = cards.map((c) => `
    <div class="kpi-card">
      <span class="kpi-label">${esc(c.label)}</span>
      <span class="kpi-val">${esc(c.val)}</span>
      <span class="kpi-sub">${esc(c.sub)}</span>
    </div>
  `).join('');
}

/* ============================================================
   7. Topology Canvas (Swimlanes / Targets / Layers + Drill-Down)
   ============================================================ */
function renderTargetSwitcher(s) {
  const el = $('#targetRoleSwitch');
  const roles = ['all', ...(s.targets || []).map((tRole) => tRole.name)];
  if (!roles.includes(state.activeTarget)) state.activeTarget = 'all';

  el.innerHTML = roles.map((r) => `
    <button type="button" class="seg-btn" data-role="${esc(r)}" aria-pressed="${r === state.activeTarget}">
      ${esc(r)}
    </button>
  `).join('');

  el.querySelectorAll('.seg-btn').forEach((btn) => {
    btn.addEventListener('click', () => {
      state.activeTarget = btn.dataset.role;
      el.querySelectorAll('.seg-btn').forEach((b) => b.setAttribute('aria-pressed', String(b === btn)));
      renderTopology();
      if (state.selectedNodeId) renderInspector(state.selectedNodeId);
    });
  });
}

function getActiveTargetModuleSet() {
  if (state.activeTarget === 'all' || !state.snap) return null;
  const spec = (state.snap.targets || []).find((tr) => tr.name === state.activeTarget);
  return spec ? new Set(spec.modules) : null;
}

function isNodeInTarget(node, targetSet) {
  if (!targetSet) return true;
  if (node.kind === 'system') return true;
  const domainKey = node.domain || node.name.replace(/^ext:/, '').replace(/^sub:/, '');
  return targetSet.has(domainKey);
}

function resetPan() {
  state.pan = { x: 0, y: 0, scale: 1 };
}

let currentLayout = null;

function renderBreadcrumb() {
  const bar = $('#breadcrumbBar');
  const inDrill = Boolean(state.drillTarget);

  $('#groupByControl').hidden = inDrill;
  $('#targetControl').hidden = inDrill || state.groupMode === 'targets';
  $('#edgesControl').hidden = inDrill;

  if (!inDrill) {
    bar.innerHTML = `<span class="crumb-current">${esc(t('topo.overview'))}</span>`;
    $('#canvasLegend').innerHTML = t('topo.legend.overview');
  } else {
    bar.innerHTML = `
      <div class="breadcrumb-bar">
        <button type="button" class="crumb-btn" id="btnExitDrill">${esc(t('topo.backWorkspace'))}</button>
        <span class="crumb-sep">/</span>
        <span class="crumb-current">${esc(state.drillTarget)} (${esc(t('topo.internalArch'))})</span>
      </div>
    `;
    $('#btnExitDrill').addEventListener('click', () => {
      state.drillTarget = null;
      resetPan();
      renderTopology();
      if (state.selectedNodeId) renderInspector(state.selectedNodeId);
    });
    $('#canvasLegend').innerHTML = t('topo.legend.drill');
  }
}

function renderTopology() {
  const snap = state.snap;
  if (!snap) return;
  renderBreadcrumb();

  if (state.drillTarget) {
    renderDrillDownTopology(snap, state.drillTarget);
    return;
  }

  let layout;
  if (state.groupMode === 'swimlanes') layout = buildSwimlaneLayout(snap);
  else if (state.groupMode === 'targets') layout = buildTargetGroupsLayout(snap);
  else layout = buildLayersLayout(snap);

  currentLayout = layout;
  const svg = $('#topologySvg');
  const targetSet = state.groupMode === 'targets' ? null : getActiveTargetModuleSet();

  const visibleEdges = (snap.edges || []).filter((e) => {
    if (!state.edges[e.kind]) return false;
    return layout.nodeMap.has(e.from) && layout.nodeMap.has(e.to);
  });

  const defs = buildSvgDefs();
  const swimlaneRects = layout.lanes.map((lane) => `
    <g class="swimlane">
      <rect class="swimlane-box" x="${lane.x}" y="${lane.y}" width="${lane.w}" height="${lane.h}" rx="12" ry="12"/>
      <rect class="swimlane-accent-${esc(lane.accent || 'accent')}" x="${lane.x}" y="${lane.y + 10}" width="3.5" height="${Math.max(16, lane.h - 20)}" rx="2"/>
      <text class="swimlane-title" x="${lane.x + 14}" y="${lane.y + 22}">${esc(lane.title)}</text>
      <text class="swimlane-count" x="${lane.x + lane.w - 14}" y="${lane.y + 22}" text-anchor="end">${esc(lane.countLabel)}</text>
      ${lane.desc ? `<text class="swimlane-desc" x="${lane.x + 14}" y="${lane.y + 37}">${esc(lane.desc)}</text>` : ''}
    </g>
  `).join('');

  const edgeGeom = visibleEdges.map((e, idx) => {
    const from = layout.nodeMap.get(e.from);
    const to = layout.nodeMap.get(e.to);
    return { edge: e, ...computeEdgePath(from, to, e.kind, idx) };
  });

  const edgePaths = edgeGeom.map(({ edge: e, d }) => {
    const cls = ['topo-edge', `edge-${e.kind}`, e.optional ? 'edge-optional' : ''].filter(Boolean).join(' ');
    const title = `${e.kind}: ${e.from} → ${e.to}\n${(e.details || [e.label]).join(', ')}`;
    return `<path class="${cls}" data-id="${esc(e.id)}" data-from="${esc(e.from)}" data-to="${esc(e.to)}" data-kind="${esc(e.kind)}" d="${d}" marker-end="url(#arrow-${e.kind})"><title>${esc(title)}</title></path>`;
  }).join('');

  const edgePills = edgeGeom.map(({ edge: e, mx, my }) => {
    const txt = truncate(e.label || e.kind, 22);
    const pw = Math.max(54, txt.length * 6.4 + 14);
    return `
      <g class="edge-pill" data-from="${esc(e.from)}" data-to="${esc(e.to)}" transform="translate(${mx.toFixed(1)},${my.toFixed(1)})" style="display:none;pointer-events:none">
        <rect class="edge-pill-bg" x="${(-pw / 2).toFixed(1)}" y="-10" width="${pw.toFixed(1)}" height="20" rx="10"/>
        <text class="edge-pill-text" x="0" y="3.5" text-anchor="middle">${esc(txt)}</text>
      </g>
    `;
  }).join('');

  const nodeEls = layout.nodes.map((n) => {
    const inTarget = isNodeInTarget(n, targetSet);
    const cls = [
      'topo-node',
      `kind-${n.kind}`,
      inTarget ? 'in-target' : 'outside-target',
      state.selectedNodeId === n.id ? 'selected' : '',
    ].filter(Boolean).join(' ');

    const checkStatus = state.checkStatusByRepo.get(n.id);
    const statusDotColor = checkStatus === 'healthy' ? 'var(--ok)'
      : checkStatus === 'drift' ? 'var(--warn)'
      : checkStatus === 'error' ? 'var(--err)'
      : checkStatus === 'advisory' ? 'var(--accent)' : '';

    const badgeText = targetSet
      ? (inTarget ? (n.kind === 'system' ? `target=${state.activeTarget}` : t('topo.inProcess')) : t('topo.remoteOff'))
      : n.badge;
    const badgeColor = targetSet
      ? (inTarget ? 'var(--ok)' : 'var(--text-faint)')
      : (n.badgeColor || 'var(--text-muted)');

    return `
      <g class="${cls}" data-id="${esc(n.id)}" data-drillable="${n.drillable ? '1' : '0'}" transform="translate(${n.x},${n.y})" tabindex="0" role="button" aria-label="${esc(n.title)}">
        <rect class="node-bg" width="${n.w}" height="${n.h}" rx="8" ry="8"></rect>
        ${statusDotColor ? `<circle cx="${n.w - 11}" cy="13" r="4" fill="${statusDotColor}"><title>${esc(checkStatus)}</title></circle>` : ''}
        <text class="node-title" x="11" y="20">${esc(truncate(n.title, n.maxChars || 22))}</text>
        <text class="node-badge" x="11" y="35" fill="${badgeColor}">${esc(truncate(badgeText, n.maxChars || 24))}</text>
        <text class="node-meta" x="11" y="${n.h - 10}">${esc(truncate(n.subtitle, (n.maxChars || 24) + 5))}</text>
      </g>
    `;
  }).join('');

  svg.innerHTML = `
    ${defs}
    <g id="topoCamera" transform="translate(${state.pan.x},${state.pan.y}) scale(${state.pan.scale})">
      <g class="lanes-layer">${swimlaneRects}</g>
      <g class="edges-layer">${edgePaths}</g>
      <g class="nodes-layer">${nodeEls}</g>
      <g class="edge-pills-layer">${edgePills}</g>
    </g>
  `;

  bindTopologyNodeEvents(svg);

  if (state.pan.x === 0 && state.pan.y === 0 && state.pan.scale === 1) {
    fitTopology();
  }
}

function buildSwimlaneLayout(snap) {
  const lanes = [];
  const nodes = [];
  const nodeMap = new Map();

  const groupDefs = snap.groups || [];
  const padX = 28;
  const laneGapX = 24;
  const laneGapY = 20;

  const membersByGroup = new Map(groupDefs.map((g) => [g.id, []]));

  for (const r of snap.repos) {
    const arr = membersByGroup.get(r.category) || membersByGroup.get('infra');
    arr.push(makeRepoNodeData(r));
    if (r.kind === 'system') {
      const entrySubs = (snap.subsystems || []).filter((sub) => sub.repo === r.name && (sub.role === 'gateway' || sub.role === 'bff'));
      for (const sub of entrySubs) {
        arr.push(makeSubsystemNodeData(sub));
      }
    }
  }
  for (const ext of snap.externalDomains || []) {
    const arr = membersByGroup.get(ext.category) || membersByGroup.get('infra');
    arr.push(makeExtNodeData(ext));
  }

  const totalColW = 620;
  const fullW = totalColW * 2 + laneGapX;
  const entryDef = groupDefs.find((g) => g.id === 'entry');
  let curY = 24;

  if (entryDef) {
    const items = membersByGroup.get('entry') || [];
    const cardW = 196, cardH = 62, gx = 12, gy = 12;
    const cols = Math.max(1, Math.floor((fullW - 28 + gx) / (cardW + gx)));
    const rows = Math.max(1, Math.ceil(items.length / cols));
    const laneH = 54 + rows * cardH + (rows - 1) * gy + 16;
    lanes.push({
      id: 'entry',
      title: `01 · ${groupLabel('entry', entryDef.label)}`,
      desc: groupDesc('entry', entryDef.description),
      accent: entryDef.accent,
      countLabel: t('topo.nodesCount', { n: items.length }),
      x: padX, y: curY, w: fullW, h: laneH,
    });
    items.forEach((it, idx) => {
      const c = idx % cols, r = Math.floor(idx / cols);
      const node = { ...it, x: padX + 16 + c * (cardW + gx), y: curY + 50 + r * (cardH + gy), w: cardW, h: cardH, maxChars: 21 };
      nodes.push(node);
      nodeMap.set(node.id, node);
    });
    curY += laneH + laneGapY;
  }

  const otherGroups = groupDefs.filter((g) => g.id !== 'entry' && (membersByGroup.get(g.id) || []).length > 0);
  const colY = [curY, curY];
  const cardW = 186, cardH = 68, gx = 12, gy = 12;
  const laneCols = 3;
  const laneW = 32 + laneCols * cardW + (laneCols - 1) * gx;

  otherGroups.forEach((g, idx) => {
    const colIdx = colY[0] <= colY[1] ? 0 : 1;
    const lx = padX + colIdx * (laneW + laneGapX);
    const ly = colY[colIdx];
    const items = membersByGroup.get(g.id) || [];
    const rows = Math.max(1, Math.ceil(items.length / laneCols));
    const laneH = 54 + rows * cardH + (rows - 1) * gy + 16;

    const localCount = items.filter((i) => i.kind === 'domain').length;
    const sharedCount = items.filter((i) => i.kind === 'ext').length;
    lanes.push({
      id: g.id,
      title: `0${idx + 2} · ${groupLabel(g.id, g.label)}`,
      desc: groupDesc(g.id, g.description),
      accent: g.accent,
      countLabel: t('topo.localSharedCount', { local: localCount, shared: sharedCount }),
      x: lx, y: ly, w: laneW, h: laneH,
    });

    items.forEach((it, i) => {
      const c = i % laneCols, r = Math.floor(i / laneCols);
      const node = { ...it, x: lx + 16 + c * (cardW + gx), y: ly + 50 + r * (cardH + gy), w: cardW, h: cardH, maxChars: 20 };
      nodes.push(node);
      nodeMap.set(node.id, node);
    });

    colY[colIdx] = ly + laneH + laneGapY;
  });

  const totalW = padX * 2 + Math.max(fullW, laneW * 2 + laneGapX);
  const totalH = Math.max(colY[0], colY[1]) + 40;
  return { lanes, nodes, nodeMap, totalW, totalH };
}

function buildTargetGroupsLayout(snap) {
  const lanes = [];
  const nodes = [];
  const nodeMap = new Map();

  const repoByDomain = new Map();
  for (const r of snap.repos) {
    if (r.domain) repoByDomain.set(r.domain, r);
  }
  const extByName = new Map((snap.externalDomains || []).map((e) => [e.name, e]));

  const targets = snap.targets || [];
  const padX = 28;
  const cardW = 178, cardH = 62, gx = 12, gy = 12;
  const cols = 6;
  const laneW = 32 + cols * cardW + (cols - 1) * gx;
  let curY = 24;
  const accents = ['ok', 'accent', 'warn', 'violet', 'cyan'];

  targets.forEach((tr, tIdx) => {
    const items = [];
    for (const modName of tr.modules || []) {
      if (repoByDomain.has(modName)) {
        const r = repoByDomain.get(modName);
        items.push({ ...makeRepoNodeData(r), id: `${tr.name}::${r.name}`, realId: r.name });
      } else if (extByName.has(modName)) {
        const ext = extByName.get(modName);
        items.push({ ...makeExtNodeData(ext), id: `${tr.name}::ext:${ext.name}`, realId: `ext:${ext.name}` });
      } else {
        items.push({
          id: `${tr.name}::mod:${modName}`,
          realId: modName,
          kind: 'sub',
          title: modName,
          domain: modName,
          badge: 'wiring / worker',
          badgeColor: 'var(--accent)',
          subtitle: 'composition module',
          drillable: false,
        });
      }
    }
    const rows = Math.max(1, Math.ceil(items.length / cols));
    const laneH = 52 + rows * cardH + (rows - 1) * gy + 16;
    lanes.push({
      id: tr.name,
      title: `-target=${tr.name}`,
      desc: t('topo.targetLaneDesc'),
      accent: accents[tIdx % accents.length],
      countLabel: t('topo.modulesCount', { n: items.length }),
      x: padX, y: curY, w: laneW, h: laneH,
    });
    items.forEach((it, i) => {
      const c = i % cols, r = Math.floor(i / cols);
      const node = { ...it, x: padX + 16 + c * (cardW + gx), y: curY + 48 + r * (cardH + gy), w: cardW, h: cardH, maxChars: 19 };
      nodes.push(node);
      nodeMap.set(node.id, node);
    });
    curY += laneH + 20;
  });

  return { lanes, nodes, nodeMap, totalW: padX * 2 + laneW, totalH: curY + 40 };
}

function buildLayersLayout(snap) {
  const lanes = [];
  const nodes = [];
  const nodeMap = new Map();

  const systems = snap.repos.filter((r) => r.kind === 'system');
  const domains = snap.repos.filter((r) => r.kind !== 'system');
  const exts = snap.externalDomains || [];

  const padX = 28;
  const cardW = 204, cardH = 68, gx = 16, gy = 14;
  const cols = 5;
  const laneW = 32 + cols * cardW + (cols - 1) * gx;
  let curY = 24;

  const pushLane = (title, desc, accent, items) => {
    const rows = Math.max(1, Math.ceil(items.length / cols));
    const laneH = 52 + rows * cardH + (rows - 1) * gy + 16;
    lanes.push({ title, desc, accent, countLabel: t('topo.reposCount', { n: items.length }), x: padX, y: curY, w: laneW, h: laneH });
    items.forEach((it, i) => {
      const c = i % cols, r = Math.floor(i / cols);
      const node = { ...it, x: padX + 16 + c * (cardW + gx), y: curY + 48 + r * (cardH + gy), w: cardW, h: cardH, maxChars: 22 };
      nodes.push(node);
      nodeMap.set(node.id, node);
    });
    curY += laneH + 20;
  };

  pushLane(t('topo.layer1Title'), t('topo.layer1Desc'), 'accent', systems.map(makeRepoNodeData));
  pushLane(t('topo.layer2Title'), t('topo.layer2Desc'), 'ok', domains.map(makeRepoNodeData));
  pushLane(t('topo.layer3Title'), t('topo.layer3Desc'), 'cyan', exts.map(makeExtNodeData));

  return { lanes, nodes, nodeMap, totalW: padX * 2 + laneW, totalH: curY + 40 };
}

function makeRepoNodeData(r) {
  const routes = (r.routes || []).length;
  const tables = (r.tables || []).length;
  const rpcCount = (state.snap.contracts || []).find((c) => c.provider === r.name)?.methods?.length || 0;
  const isSys = r.kind === 'system';
  return {
    id: r.name,
    kind: isSys ? 'system' : 'domain',
    title: r.name,
    domain: r.domain || r.name,
    badge: isSys ? `SYSTEM · ${(r.cmdBinaries || []).length} cmds` : `schema:${r.domain}${rpcCount ? ` · ${rpcCount} RPC` : ''}`,
    badgeColor: isSys ? 'var(--accent)' : 'var(--ok)',
    subtitle: isSys ? `${(state.snap.subsystems || []).length} sub · ${r.appkitVersion || ''}` : `${routes} routes · ${tables} tbls · ${(r.layers || []).length}L`,
    drillable: true,
    repo: r,
  };
}

function makeSubsystemNodeData(sub) {
  return {
    id: sub.id,
    kind: 'sub',
    title: sub.name,
    domain: sub.name,
    badge: `${sub.role.toUpperCase()} · ${sub.goFiles}f`,
    badgeColor: 'var(--accent)',
    subtitle: `${sub.lines}L · ${(sub.contractDeps || []).length} contracts`,
    drillable: false,
    subsystem: sub,
  };
}

function makeExtNodeData(ext) {
  const tCount = (ext.tables || []).length;
  return {
    id: 'ext:' + ext.name,
    kind: 'ext',
    title: ext.name,
    domain: ext.name,
    badge: ext.hasContract ? 'shared · contract' : 'shared domain',
    badgeColor: 'var(--text-muted)',
    subtitle: `${ext.version}${tCount ? ` · ${tCount} tbls` : ''}`,
    drillable: false,
    ext,
  };
}

/* ============================================================
   8. Fine-Grained Drill-Down Architecture Canvas
   ============================================================ */
function renderDrillDownTopology(snap, repoName) {
  const repo = snap.repos.find((r) => r.name === repoName);
  if (!repo) {
    state.drillTarget = null;
    renderTopology();
    return;
  }

  if (repo.kind === 'system') {
    renderSystemDrillDown(snap, repo);
    return;
  }

  const svg = $('#topologySvg');
  const colX = [36, 420, 804];
  const colW = 336;
  const lanes = [
    { title: t('drill.col1Title'), desc: t('drill.col1Desc'), accent: 'accent', x: colX[0] - 14, y: 24, w: colW + 28, h: 560 },
    { title: t('drill.col2Title'), desc: t('drill.col2Desc'), accent: 'ok', x: colX[1] - 14, y: 24, w: colW + 28, h: 560 },
    { title: t('drill.col3Title'), desc: t('drill.col3Desc'), accent: 'violet', x: colX[2] - 14, y: 24, w: colW + 28, h: 560 },
  ];

  const nodes = [];
  const edges = [];

  let y1 = 80;
  const routeGroups = repo.routeGroups || [];
  const httpLayer = (repo.layers || []).find((l) => l.name === 'http');
  nodes.push({
    id: 'drill:http', kind: 'drill-box', x: colX[0], y: y1, w: colW, h: Math.max(96, 62 + Math.min(5, routeGroups.length) * 18),
    title: t('drill.httpTitle', { n: (repo.routes || []).length }),
    badge: httpLayer ? `${httpLayer.goFiles}f · ${httpLayer.lines}L` : 'internal/http',
    badgeColor: 'var(--accent)',
    lines: routeGroups.slice(0, 5).map((g) => `${g.prefix}  (${g.count})`),
    onClick: () => jumpToRoutes(repo.domain || repo.name),
  });
  y1 += nodes[nodes.length - 1].h + 18;

  const providedContract = (snap.contracts || []).find((c) => c.provider === repo.name);
  if (providedContract) {
    nodes.push({
      id: 'drill:contract-in', kind: 'drill-box', x: colX[0], y: y1, w: colW, h: 92,
      title: t('drill.contractInTitle', { pkg: providedContract.package }),
      badge: `${(providedContract.methods || []).length} RPCs · ${(providedContract.types || []).length} types`,
      badgeColor: 'var(--violet)',
      lines: [
        t('drill.consumers', { list: (providedContract.consumers || []).join(', ') || 'composition root' }),
        t('drill.clickBrowseRpc'),
      ],
      onClick: () => jumpToContract(providedContract.package),
    });
    y1 += 110;
  }

  const inboxLayer = (repo.layers || []).find((l) => l.name === 'inbox');
  const subs = repo.subscribedTopics || [];
  nodes.push({
    id: 'drill:inbox', kind: 'drill-box', x: colX[0], y: y1, w: colW, h: Math.max(88, 56 + Math.min(4, Math.max(1, subs.length)) * 17),
    title: t('drill.inboxTitle', { n: subs.length }),
    badge: inboxLayer ? `${inboxLayer.goFiles}f · ${inboxLayer.lines}L` : 'internal/inbox',
    badgeColor: 'var(--cyan)',
    lines: subs.length ? subs.slice(0, 4) : [t('drill.inboxEmpty')],
    onClick: () => subs[0] && jumpToEvent(subs[0]),
  });

  let y2 = 80;
  const modLayer = (repo.layers || []).find((l) => l.name === 'module');
  nodes.push({
    id: 'drill:module', kind: 'drill-box', x: colX[1], y: y2, w: colW, h: 112,
    title: t('drill.moduleTitle'),
    badge: modLayer ? `${modLayer.goFiles}f · ${modLayer.lines}L` : 'appkit.Module',
    badgeColor: 'var(--accent)',
    lines: [
      `Provides: ${(repo.provides || []).length} · Consumes: ${(repo.consumes || []).length}`,
      `Workers: ${(repo.workers || []).join(', ') || (repo.features.hasWorker ? 'managed worker' : 'none')}`,
      `Health: ${(repo.healthChecks || []).join(', ') || 'none'}`,
    ],
  });
  y2 += 130;

  const domLayer = (repo.layers || []).find((l) => l.name === 'domain');
  nodes.push({
    id: 'drill:domain', kind: 'drill-core', x: colX[1], y: y2, w: colW, h: 162,
    title: t('drill.domainTitle', { domain: repo.domain }),
    badge: domLayer ? `${domLayer.goFiles}f · ${domLayer.lines}L · ${domLayer.testFiles}t` : 'pure domain',
    badgeColor: 'var(--ok)',
    lines: [
      `Symbols: ${(domLayer?.keySymbols || []).slice(0, 4).join(', ') || 'Service'}`,
      `Permissions: ${(repo.permissions || []).length} · Errors: ${(repo.errorCodes || []).length}`,
      domLayer?.maxFileLines > 400 ? `⚠ Hotspot: ${domLayer.maxFile} (${domLayer.maxFileLines}L > 400)` : `Largest: ${domLayer?.maxFile || '—'} (${domLayer?.maxFileLines || 0}L)`,
      t('drill.noDriverNote'),
    ],
  });
  y2 += 180;

  if ((repo.permissions || []).length) {
    nodes.push({
      id: 'drill:perms', kind: 'drill-box', x: colX[1], y: y2, w: colW, h: Math.max(82, 54 + Math.min(4, repo.permissions.length) * 17),
      title: t('drill.permTitle', { n: repo.permissions.length }),
      badge: 'reg.Permissions()',
      badgeColor: 'var(--ok)',
      lines: repo.permissions.slice(0, 4).map((p) => `${p.code}  (${p.boundRoutes})`),
      onClick: () => jumpToRoutes(repo.domain || repo.name),
    });
  }

  let y3 = 80;
  const pgLayer = (repo.layers || []).find((l) => l.name === 'postgres');
  const tables = repo.tables || [];
  const tenantTbls = tables.filter((tbl) => tbl.hasTenantId);
  const forceTbls = tenantTbls.filter((tbl) => tbl.enableRls && tbl.forceRls);
  nodes.push({
    id: 'drill:postgres', kind: 'drill-store', x: colX[2], y: y3, w: colW, h: 146,
    title: t('drill.pgTitle', { domain: repo.domain, n: tables.length }),
    badge: `Tenant RLS: ${forceTbls.length}/${tenantTbls.length} FORCE`,
    badgeColor: forceTbls.length === tenantTbls.length ? 'var(--ok)' : 'var(--err)',
    lines: [
      pgLayer ? `Store: ${pgLayer.goFiles}f · ${pgLayer.lines}L · ${(repo.queryFiles || []).length} SQL` : `${(repo.migrations || []).length} migrations`,
      `Tables: ${tables.slice(0, 4).map((tbl) => tbl.name).join(', ')}${tables.length > 4 ? '…' : ''}`,
      t('drill.clickSchema'),
    ],
    onClick: () => jumpToSchema(repo.name),
  });
  y3 += 164;

  const pubs = repo.publishedTopics || [];
  nodes.push({
    id: 'drill:outbox', kind: 'drill-box', x: colX[2], y: y3, w: colW, h: Math.max(88, 56 + Math.min(4, Math.max(1, pubs.length)) * 17),
    title: t('drill.outboxTitle', { n: pubs.length }),
    badge: repo.features.hasOutboxRelay ? t('drill.outboxRelay') : t('drill.outboxPubOnly'),
    badgeColor: 'var(--cyan)',
    lines: pubs.length ? pubs.slice(0, 4) : [t('drill.outboxEmpty')],
  });
  y3 += nodes[nodes.length - 1].h + 18;

  const downstreamEdges = (snap.edges || []).filter((e) => e.from === repo.name && e.kind === 'contract');
  if (downstreamEdges.length) {
    nodes.push({
      id: 'drill:downstream', kind: 'drill-ext', x: colX[2], y: y3, w: colW, h: Math.max(88, 56 + downstreamEdges.length * 18),
      title: t('drill.downstreamTitle', { n: downstreamEdges.length }),
      badge: 'appkit.Resolve()',
      badgeColor: 'var(--violet)',
      lines: downstreamEdges.map((e) => `→ ${e.to.replace(/^ext:/, 'domain-')}  (${e.label}${e.optional ? ', opt' : ''})`),
      onClick: () => {
        const firstLocal = downstreamEdges.find((e) => !e.to.startsWith('ext:'));
        if (firstLocal) jumpToDomain(firstLocal.to, true);
      },
    });
    y3 += nodes[nodes.length - 1].h + 18;
  }

  const maxH = Math.max(y1, y2, y3) + 28;
  lanes.forEach((l) => { l.h = maxH - 24; });

  const nodeMap = new Map(nodes.map((n) => [n.id, n]));
  const link = (from, to, kind) => {
    if (nodeMap.has(from) && nodeMap.has(to)) edges.push({ from, to, kind });
  };
  link('drill:http', 'drill:domain', 'contract');
  link('drill:contract-in', 'drill:domain', 'contract');
  link('drill:inbox', 'drill:domain', 'event');
  link('drill:module', 'drill:domain', 'compose');
  link('drill:domain', 'drill:postgres', 'compose');
  link('drill:domain', 'drill:outbox', 'event');
  link('drill:domain', 'drill:downstream', 'contract');

  currentLayout = { lanes, nodes, nodeMap, totalW: colX[2] + colW + 40, totalH: maxH + 72 };
  renderDrillSvg(svg, currentLayout, edges);
  renderInspector(repo.name);
}

function renderSystemDrillDown(snap, repo) {
  const svg = $('#topologySvg');
  const subs = snap.subsystems || [];
  const roleGroups = [
    { role: 'gateway', title: t('drill.sys1'), accent: 'accent' },
    { role: 'bff', title: t('drill.sys2'), accent: 'ok' },
    { role: 'orchestrator', title: t('drill.sys3'), accent: 'violet' },
    { role: 'wiring', title: t('drill.sys4'), accent: 'warn' },
    { role: 'infra', title: t('drill.sys5'), accent: 'cyan' },
  ];

  const padX = 28;
  const cardW = 212, cardH = 66, gx = 14, gy = 12, cols = 5;
  const laneW = 32 + cols * cardW + (cols - 1) * gx;
  let curY = 24;
  const lanes = [], nodes = [];
  const nodeMap = new Map();

  for (const rg of roleGroups) {
    const items = subs.filter((s) => s.role === rg.role);
    if (!items.length) continue;
    const rows = Math.ceil(items.length / cols);
    const laneH = 48 + rows * cardH + (rows - 1) * gy + 14;
    lanes.push({ title: rg.title, accent: rg.accent, countLabel: t('drill.packagesCount', { n: items.length }), x: padX, y: curY, w: laneW, h: laneH });
    items.forEach((sub, i) => {
      const c = i % cols, r = Math.floor(i / cols);
      const n = {
        id: sub.id, kind: 'drill-box', x: padX + 16 + c * (cardW + gx), y: curY + 44 + r * (cardH + gy), w: cardW, h: cardH,
        title: sub.name,
        badge: `${sub.goFiles}f · ${sub.lines}L${sub.routeCount ? ` · ${sub.routeCount}h` : ''}`,
        badgeColor: 'var(--accent)',
        lines: [(sub.contractDeps || []).length ? `contracts: ${sub.contractDeps.slice(0, 3).join(', ')}` : sub.relPath],
        onClick: () => renderInspector(sub.id),
      };
      nodes.push(n);
      nodeMap.set(n.id, n);
    });
    curY += laneH + 18;
  }

  currentLayout = { lanes, nodes, nodeMap, totalW: padX * 2 + laneW, totalH: curY + 64 };
  renderDrillSvg(svg, currentLayout, []);
  renderInspector(repo.name);
}

function renderDrillSvg(svg, layout, edges) {
  const defs = buildSvgDefs();
  const lanesHTML = layout.lanes.map((l) => `
    <g>
      <rect class="swimlane-box" x="${l.x}" y="${l.y}" width="${l.w}" height="${l.h}" rx="12"/>
      <rect class="swimlane-accent-${esc(l.accent)}" x="${l.x}" y="${l.y + 10}" width="3.5" height="${Math.max(16, l.h - 20)}" rx="2"/>
      <text class="swimlane-title" x="${l.x + 14}" y="${l.y + 22}">${esc(l.title)}</text>
      ${l.countLabel ? `<text class="swimlane-count" x="${l.x + l.w - 14}" y="${l.y + 22}" text-anchor="end">${esc(l.countLabel)}</text>` : ''}
      ${l.desc ? `<text class="swimlane-desc" x="${l.x + 14}" y="${l.y + 37}">${esc(l.desc)}</text>` : ''}
    </g>
  `).join('');

  const edgesHTML = edges.map((e) => {
    const a = layout.nodeMap.get(e.from), b = layout.nodeMap.get(e.to);
    const sx = a.x + a.w, sy = a.y + a.h / 2;
    const ex = b.x, ey = b.y + b.h / 2;
    const sameCol = Math.abs(a.x - b.x) < 20;
    const d = sameCol
      ? `M ${a.x + a.w / 2} ${a.y + a.h} L ${b.x + b.w / 2} ${b.y}`
      : `M ${sx} ${sy} C ${(sx + ex) / 2} ${sy}, ${(sx + ex) / 2} ${ey}, ${ex} ${ey}`;
    return `<path class="topo-edge edge-${e.kind}" d="${d}" marker-end="url(#arrow-${e.kind})"/>`;
  }).join('');

  const nodesHTML = layout.nodes.map((n) => `
    <g class="topo-node kind-${n.kind}" data-id="${esc(n.id)}" transform="translate(${n.x},${n.y})" tabindex="0" role="button">
      <rect class="node-bg" width="${n.w}" height="${n.h}" rx="9"/>
      <text class="node-title" x="12" y="21">${esc(truncate(n.title, 38))}</text>
      <text class="node-badge" x="12" y="37" fill="${n.badgeColor || 'var(--text-muted)'}">${esc(truncate(n.badge || '', 42))}</text>
      ${(n.lines || []).map((ln, idx) => `<text class="node-meta" x="12" y="${55 + idx * 17}">${esc(truncate(ln, 44))}</text>`).join('')}
    </g>
  `).join('');

  svg.innerHTML = `
    ${defs}
    <g id="topoCamera" transform="translate(${state.pan.x},${state.pan.y}) scale(${state.pan.scale})">
      ${lanesHTML}
      ${edgesHTML}
      ${nodesHTML}
    </g>
  `;

  svg.querySelectorAll('.topo-node').forEach((el) => {
    const n = layout.nodeMap.get(el.dataset.id);
    if (n?.onClick) {
      el.addEventListener('click', (e) => { e.stopPropagation(); n.onClick(); });
    }
  });

  fitTopology();
}

function buildSvgDefs() {
  return `
    <defs>
      <marker id="arrow-compose" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="5" markerHeight="5" orient="auto-start-reverse">
        <path d="M 0 1.5 L 8 5 L 0 8.5 z" fill="var(--border-strong)"/>
      </marker>
      <marker id="arrow-contract" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
        <path d="M 0 1.5 L 8 5 L 0 8.5 z" fill="var(--violet)"/>
      </marker>
      <marker id="arrow-event" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
        <path d="M 0 1.5 L 8 5 L 0 8.5 z" fill="var(--cyan)"/>
      </marker>
    </defs>
  `;
}

function bindTopologyNodeEvents(svg) {
  const allNodes = svg.querySelectorAll('.topo-node');
  const allEdges = svg.querySelectorAll('.topo-edge');
  const allPills = svg.querySelectorAll('.edge-pill');

  function highlightNode(nodeId) {
    if (!nodeId) {
      allNodes.forEach((el) => el.classList.remove('dimmed'));
      allEdges.forEach((el) => el.classList.remove('dimmed', 'highlighted'));
      allPills.forEach((el) => { el.style.display = 'none'; });
      return;
    }
    const connected = new Set([nodeId]);
    allEdges.forEach((el) => {
      const match = el.dataset.from === nodeId || el.dataset.to === nodeId;
      el.classList.toggle('highlighted', match);
      el.classList.toggle('dimmed', !match);
      if (match) {
        connected.add(el.dataset.from);
        connected.add(el.dataset.to);
      }
    });
    allPills.forEach((el) => {
      const match = el.dataset.from === nodeId || el.dataset.to === nodeId;
      el.style.display = match ? 'block' : 'none';
    });
    allNodes.forEach((el) => {
      el.classList.toggle('dimmed', !connected.has(el.dataset.id));
    });
  }

  allNodes.forEach((el) => {
    const id = el.dataset.id;
    const nodeObj = currentLayout.nodeMap.get(id);
    const inspectId = nodeObj?.realId || id;
    el.addEventListener('mouseenter', () => highlightNode(id));
    el.addEventListener('mouseleave', () => highlightNode(null));
    el.addEventListener('click', (e) => {
      e.stopPropagation();
      state.selectedNodeId = inspectId;
      allNodes.forEach((n) => n.classList.toggle('selected', n.dataset.id === id));
      renderInspector(inspectId);
    });
    el.addEventListener('dblclick', (e) => {
      e.stopPropagation();
      if (el.dataset.drillable === '1') {
        state.drillTarget = inspectId;
        state.selectedNodeId = inspectId;
        resetPan();
        renderTopology();
      }
    });
    el.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        state.selectedNodeId = inspectId;
        renderInspector(inspectId);
      }
    });
  });
}

function computeEdgePath(from, to, kind, idx) {
  const fx = from.x + from.w / 2;
  const fy = from.y + from.h / 2;
  const tx = to.x + to.w / 2;
  const ty = to.y + to.h / 2;

  const dx = tx - fx;
  const dy = ty - fy;
  const dist = Math.hypot(dx, dy) || 1;
  const curve = (kind === 'event' ? -1 : 1) * Math.min(72, Math.max(20, dist * 0.14)) + ((idx % 3) - 1) * 7;
  const cx = (fx + tx) / 2 - (dy / dist) * curve;
  const cy = (fy + ty) / 2 + (dx / dist) * curve;

  const sx = fx + (dx / dist) * Math.min(from.w * 0.44, 65);
  const sy = fy + (dy / dist) * Math.min(from.h * 0.45, 28);
  const ex = tx - (dx / dist) * Math.min(to.w * 0.46, 72);
  const ey = ty - (dy / dist) * Math.min(to.h * 0.46, 30);

  const mx = 0.25 * sx + 0.5 * cx + 0.25 * ex;
  const my = 0.25 * sy + 0.5 * cy + 0.25 * ey;
  return { d: `M ${sx.toFixed(1)} ${sy.toFixed(1)} Q ${cx.toFixed(1)} ${cy.toFixed(1)}, ${ex.toFixed(1)} ${ey.toFixed(1)}`, mx, my };
}

function applyCamera() {
  const cam = $('#topoCamera');
  if (cam) {
    cam.setAttribute('transform', `translate(${state.pan.x.toFixed(1)},${state.pan.y.toFixed(1)}) scale(${state.pan.scale.toFixed(3)})`);
  }
  $('#zoomReadout').textContent = `${Math.round(state.pan.scale * 100)}%`;
}

function fitTopology() {
  if (!currentLayout) return;
  const vp = $('#topologyViewport');
  const rect = vp.getBoundingClientRect();
  if (rect.width < 50 || rect.height < 50) return;
  const padX = 24;
  const padBottom = 46;
  const sx = (rect.width - padX) / currentLayout.totalW;
  const sy = (rect.height - padBottom) / currentLayout.totalH;
  const scale = Math.min(1.05, Math.max(0.38, Math.min(sx, sy)));
  state.pan.scale = scale;
  state.pan.x = (rect.width - currentLayout.totalW * scale) / 2;
  state.pan.y = Math.max(10, (rect.height - padBottom - currentLayout.totalH * scale) / 2);
  applyCamera();
}

function initTopologyInteractions() {
  const vp = $('#topologyViewport');
  let dragging = false, startX = 0, startY = 0;

  vp.addEventListener('pointerdown', (e) => {
    if (e.target.closest('.topo-node')) return;
    dragging = true;
    startX = e.clientX - state.pan.x;
    startY = e.clientY - state.pan.y;
    vp.classList.add('dragging');
    vp.setPointerCapture(e.pointerId);
  });
  vp.addEventListener('pointermove', (e) => {
    if (!dragging) return;
    state.pan.x = e.clientX - startX;
    state.pan.y = e.clientY - startY;
    applyCamera();
  });
  vp.addEventListener('pointerup', () => { dragging = false; vp.classList.remove('dragging'); });
  vp.addEventListener('wheel', (e) => {
    e.preventDefault();
    const rect = vp.getBoundingClientRect();
    const mx = e.clientX - rect.left, my = e.clientY - rect.top;
    const factor = e.deltaY < 0 ? 1.1 : 0.9;
    const nextScale = Math.min(2.2, Math.max(0.32, state.pan.scale * factor));
    const ratio = nextScale / state.pan.scale;
    state.pan.x = mx - (mx - state.pan.x) * ratio;
    state.pan.y = my - (my - state.pan.y) * ratio;
    state.pan.scale = nextScale;
    applyCamera();
  }, { passive: false });

  $('#btnZoomIn').addEventListener('click', () => { state.pan.scale = Math.min(2.2, state.pan.scale * 1.15); applyCamera(); });
  $('#btnZoomOut').addEventListener('click', () => { state.pan.scale = Math.max(0.32, state.pan.scale * 0.87); applyCamera(); });
  $('#btnZoomFit').addEventListener('click', () => fitTopology());

  $('#edgeToggleCompose').addEventListener('change', (e) => { state.edges.compose = e.target.checked; renderTopology(); });
  $('#edgeToggleContract').addEventListener('change', (e) => { state.edges.contract = e.target.checked; renderTopology(); });
  $('#edgeToggleEvent').addEventListener('change', (e) => { state.edges.event = e.target.checked; renderTopology(); });

  $$('#groupModeSwitch .seg-btn').forEach((btn) => {
    btn.addEventListener('click', () => {
      state.groupMode = btn.dataset.mode;
      $$('#groupModeSwitch .seg-btn').forEach((b) => b.setAttribute('aria-pressed', String(b === btn)));
      resetPan();
      renderTopology();
    });
  });
}

/* ============================================================
   9. Side Inspector
   ============================================================ */
function renderInspector(nodeId) {
  const dock = $('#topologySidePanel');
  const snap = state.snap;
  if (!snap) return;

  if (nodeId.startsWith('sub:')) {
    const sub = (snap.subsystems || []).find((s) => s.id === nodeId);
    if (!sub) return;
    dock.innerHTML = `
      <div class="insp-header">
        <div class="insp-title-row">
          <h3 class="insp-title">${esc(sub.name)}</h3>
          <span class="badge badge-accent">${esc(sub.role)}</span>
        </div>
        <div class="insp-module">${esc(sub.repo)}/${esc(sub.relPath)}</div>
        <div class="chip-list">
          <span class="badge">${sub.goFiles}f</span>
          <span class="badge">${sub.lines}L</span>
          <span class="badge">${sub.testFiles}t</span>
          ${sub.routeCount ? `<span class="badge badge-ok">${sub.routeCount} handlers</span>` : ''}
        </div>
      </div>
      ${(sub.contractDeps || []).length ? `
        <div class="insp-section">
          <h4>${esc(t('insp.contractDeps', { n: sub.contractDeps.length }))}</h4>
          <div class="chip-list">
            ${sub.contractDeps.map((c) => `<button type="button" class="badge badge-violet link-chip" data-jump-contract="${esc(c)}">${esc(c)} →</button>`).join('')}
          </div>
        </div>
      ` : ''}
      ${(sub.keyTypes || []).length ? `
        <div class="insp-section">
          <h4>${esc(t('insp.keyTypes'))}</h4>
          <div class="chip-list">${sub.keyTypes.map((kt) => `<span class="badge">${esc(kt)}</span>`).join('')}</div>
        </div>
      ` : ''}
    `;
    bindInspectorLinks(dock);
    return;
  }

  if (nodeId.startsWith('ext:')) {
    const extName = nodeId.slice(4);
    const ext = snap.externalDomains.find((d) => d.name === extName);
    if (!ext) return;
    const inbound = snap.edges.filter((e) => e.to === nodeId);
    const extTables = ext.tables || [];
    dock.innerHTML = `
      <div class="insp-header">
        <div class="insp-title-row">
          <h3 class="insp-title">domain-${esc(ext.name)}</h3>
          <span class="badge badge-cyan">${esc(groupLabel(ext.category))}</span>
        </div>
        <div class="insp-module">${esc(ext.module)} @ ${esc(ext.version)}</div>
        ${ext.schemaSource ? `<div class="chip-list"><span class="badge">${esc(ext.schemaSource)}</span><span class="badge">${extTables.length} tbls</span></div>` : ''}
      </div>
      ${extTables.length ? `
        <div class="insp-section">
          <h4>${esc(t('insp.tables', { n: extTables.length }))}</h4>
          <div class="chip-list">
            ${extTables.slice(0, 12).map((tbl) => `<button type="button" class="badge link-chip ${tbl.enableRls && tbl.forceRls ? 'badge-ok' : ''}" data-jump-schema="ext:${esc(ext.name)}" data-jump-table="${esc(tableKey(tbl.schema, tbl.name))}">${esc(tableKey(tbl.schema, tbl.name))}</button>`).join('')}
            ${extTables.length > 12 ? `<button type="button" class="badge link-chip" data-jump-schema="ext:${esc(ext.name)}">${esc(t('insp.more', { n: extTables.length - 12 }))}</button>` : ''}
          </div>
        </div>
      ` : ''}
      <div class="insp-section">
        <h4>${esc(t('insp.referencedBy', { n: inbound.length }))}</h4>
        <ul class="mini-list">
          ${inbound.map((e) => `<li><span>${esc(e.from)}</span><span class="badge">${esc(e.label || e.kind)}</span></li>`).join('') || `<li>${esc(t('insp.usedViaRoot'))}</li>`}
        </ul>
      </div>
    `;
    bindInspectorLinks(dock);
    return;
  }

  const repo = snap.repos.find((r) => r.name === nodeId);
  if (!repo) return;

  const isDrilled = state.drillTarget === repo.name;
  const featureBadges = [
    repo.features.hasVerifyTenantRls && '<span class="badge badge-ok">VerifyTenantRLS</span>',
    repo.features.hasOutboxPublisher && '<span class="badge badge-cyan">Outbox Publisher</span>',
    repo.features.hasOutboxRelay && '<span class="badge badge-cyan">Outbox Relay</span>',
    repo.features.hasMigrations && '<span class="badge">Migrations</span>',
    repo.features.hasWorker && '<span class="badge">Managed Worker</span>',
  ].filter(Boolean).join('');

  const providedContract = (snap.contracts || []).find((c) => c.provider === repo.name);

  dock.innerHTML = `
    <div class="insp-header">
      <div class="insp-title-row">
        <h3 class="insp-title">${esc(repo.name)}</h3>
        <span class="badge ${repo.kind === 'system' ? 'badge-accent' : 'badge-ok'}">${esc(groupLabel(repo.category))}</span>
      </div>
      <div class="insp-module">${esc(repo.module || repo.relPath)}</div>
      <div class="chip-list">
        ${repo.goVersion ? `<span class="badge">go ${esc(repo.goVersion)}</span>` : ''}
        ${repo.appkitVersion ? `<span class="badge badge-accent">appkit ${esc(repo.appkitVersion)}</span>` : ''}
        <span class="badge">${repo.totalGoFiles}f · ${(repo.totalGoLines / 1000).toFixed(1)}kL</span>
      </div>
      <div class="insp-actions">
        <button type="button" class="btn btn-sm btn-primary" id="inspBtnDrill">
          ${esc(isDrilled ? t('insp.backBtn') : t('insp.drillBtn'))}
        </button>
        ${repo.kind === 'domain' ? `<button type="button" class="btn btn-sm" id="inspBtnPlan">${esc(t('insp.syncPlanBtn'))}</button>` : ''}
        <button type="button" class="btn btn-sm btn-ghost" id="inspBtnCheck">${esc(t('insp.checkBtn'))}</button>
      </div>
    </div>

    ${featureBadges ? `<div class="insp-section"><h4>${esc(t('insp.capabilities'))}</h4><div class="chip-list">${featureBadges}</div></div>` : ''}

    ${(repo.layers || []).length ? `
      <div class="insp-section">
        <h4>${esc(t('insp.layers', { n: repo.layers.length }))}</h4>
        <div class="layer-bar-list">
          ${repo.layers.map((l) => `
            <div class="layer-row">
              <div class="layer-row-top">
                <strong>internal/${esc(l.name === 'domain' ? repo.domain : l.name)}</strong>
                <span class="muted-note">${l.goFiles}f · ${l.lines}L${l.testFiles ? ` · ${l.testFiles}t` : ''}</span>
              </div>
              <div class="layer-row-sub">
                ${l.maxFileLines > 400 ? `<span style="color:var(--warn)">⚠ ${esc(l.maxFile)} (${l.maxFileLines}L &gt; 400)</span>` : (l.keySymbols?.slice(0, 3).join(', ') || l.path)}
              </div>
            </div>
          `).join('')}
        </div>
      </div>
    ` : ''}

    ${providedContract ? `
      <div class="insp-section">
        <h4>${esc(t('insp.exposedContract'))}</h4>
        <div class="chip-list">
          <button type="button" class="badge badge-violet link-chip" data-jump-contract="${esc(providedContract.package)}">
            ${esc(providedContract.package)} (${(providedContract.methods || []).length} RPCs) →
          </button>
        </div>
      </div>
    ` : ''}

    ${(repo.consumes || []).length ? `
      <div class="insp-section">
        <h4>${esc(t('insp.consumes', { n: repo.consumes.length }))}</h4>
        <ul class="mini-list">
          ${repo.consumes.map((c) => `<li><span>${esc(c.type)}</span><span class="badge ${c.optional ? 'badge-warn' : ''}">${esc(c.optional ? t('insp.optional') : t('insp.required'))}</span></li>`).join('')}
        </ul>
      </div>
    ` : ''}

    ${(repo.surfaces || []).length ? `
      <div class="insp-section">
        <h4>${esc(t('insp.surfaces', { n: repo.surfaces.length }))}</h4>
        <ul class="mini-list">
          ${repo.surfaces.map((sf) => `
            <li>
              <span class="badge badge-surface">${esc(sf.name)}</span>
              <span class="muted-note mono">${esc(sf.addr || '—')} · ${sf.routeCount}</span>
            </li>
          `).join('')}
        </ul>
      </div>
    ` : ''}

    ${(repo.lifecycles || []).length ? `
      <div class="insp-section">
        <h4>${esc(t('insp.lifecycle'))}</h4>
        ${repo.lifecycles.map(l => `
          <details open>
            <summary>${esc(l.name)} · ${esc((l.axes || []).join(' / '))}</summary>
            ${(l.gaps || []).length ? `<p>${esc(t('insp.lifecycleGap'))} · ${esc(l.gaps.join(', '))}</p>` : ''}
            <ul class="mini-list">${(l.edges || []).map(edge => `<li>${esc(edge)}</li>`).join('')}</ul>
          </details>`).join('')}
        <p>${esc(t('insp.lifecycleStatic'))}</p>
      </div>
    ` : ''}

    ${(repo.routeGroups || []).length ? `
      <div class="insp-section">
        <h4>${esc(t('insp.routeGroups', { n: (repo.routes || []).length }))}</h4>
        <ul class="mini-list">
          ${repo.routeGroups.map((g) => `
            <li>
              <button type="button" class="badge link-chip" data-jump-routes="${esc(repo.domain || repo.name)}" data-jump-q="${esc(g.prefix)}">${esc(g.prefix)}</button>
              <span class="muted-note">${g.count}</span>
            </li>
          `).join('')}
        </ul>
      </div>
    ` : ''}

    ${(repo.tables || []).length ? `
      <div class="insp-section">
        <h4>${esc(t('insp.tables', { n: repo.tables.length }))}</h4>
        <div class="chip-list">
          ${repo.tables.slice(0, 12).map((tbl) => `<button type="button" class="badge link-chip ${tbl.enableRls && tbl.forceRls ? 'badge-ok' : (tbl.hasTenantId ? 'badge-err' : '')}" data-jump-schema="${esc(repo.name)}" data-jump-table="${esc(tableKey(tbl.schema, tbl.name))}">${esc(tableKey(tbl.schema, tbl.name))}</button>`).join('')}
          ${repo.tables.length > 12 ? `<button type="button" class="badge link-chip" data-jump-schema="${esc(repo.name)}">${esc(t('insp.more', { n: repo.tables.length - 12 }))}</button>` : ''}
        </div>
      </div>
    ` : ''}

    ${(repo.errorCodes || []).length ? `
      <div class="insp-section">
        <h4>${esc(t('insp.errorCodes', { n: repo.errorCodes.length }))}</h4>
        <div class="chip-list">${repo.errorCodes.slice(0, 8).map((ec) => `<span class="badge">${esc(ec)}</span>`).join('')}</div>
      </div>
    ` : ''}
  `;

  $('#inspBtnDrill')?.addEventListener('click', () => {
    state.drillTarget = isDrilled ? null : repo.name;
    resetPan();
    renderTopology();
    renderInspector(repo.name);
  });
  $('#inspBtnPlan')?.addEventListener('click', () => openPlanPreview(repo.name));
  $('#inspBtnCheck')?.addEventListener('click', async () => {
    tabApi.selectTabById('tab-doctor');
    await runChecks(repo.name);
  });
  bindInspectorLinks(dock);
}

function bindInspectorLinks(root) {
  $$('[data-jump-contract]', root).forEach((el) => {
    el.addEventListener('click', () => jumpToContract(el.dataset.jumpContract));
  });
  $$('[data-jump-routes]', root).forEach((el) => {
    el.addEventListener('click', () => jumpToRoutes(el.dataset.jumpRoutes, el.dataset.jumpQ || ''));
  });
  $$('[data-jump-schema]', root).forEach((el) => {
    el.addEventListener('click', () => jumpToSchema(el.dataset.jumpSchema, el.dataset.jumpTable || null));
  });
}

/* ============================================================
   10. Routes & Security Panel
   ============================================================ */
function renderRoutesPanel(s) {
  const domainSel = $('#routeDomainFilter');
  const prev = domainSel.value;
  const domains = [...new Set(s.repos.flatMap((r) => (r.routes || []).map((rt) => rt.domain || r.name)))].sort();
  domainSel.innerHTML = `<option value="">${esc(t('routes.allDomains', { n: domains.length }))}</option>` +
    domains.map((d) => `<option value="${esc(d)}">${esc(d)}</option>`).join('');
  domainSel.value = prev;

  const surfSel = $('#routeSurfaceFilter');
  if (surfSel) {
    const prevSurf = surfSel.value;
    const namedSurfaces = [...new Set(s.repos.flatMap((r) => [
      ...(r.surfaces || []).map((sf) => sf.name),
      ...(r.routes || []).map((rt) => rt.surface).filter(Boolean),
    ]))].sort();
    const hasDefaultRoutes = s.repos.some((r) => (r.routes || []).some((rt) => !rt.surface));
    if (namedSurfaces.length > 0) {
      surfSel.hidden = false;
      const totalOpts = namedSurfaces.length + (hasDefaultRoutes ? 1 : 0);
      surfSel.innerHTML = `<option value="">${esc(t('routes.allSurfaces', { n: totalOpts }))}</option>` +
        (hasDefaultRoutes ? `<option value="__default__">${esc(t('routes.defaultSurface'))}</option>` : '') +
        namedSurfaces.map((sf) => `<option value="${esc(sf)}">${esc(sf)}</option>`).join('');
      surfSel.value = prevSurf;
    } else {
      surfSel.hidden = true;
      surfSel.value = '';
    }
  }

  const pa = s.permAudit || {};
  const aa = s.authAudit || {};
  const banner = $('#permAuditBanner');
  const unused = pa.unusedDeclared || [];
  const undecl = pa.undeclaredBound || [];
  const authPill = (aa.totalSchemes || aa.totalBoundRoutes)
    ? `<span class="badge badge-cyan">${esc(t('routes.authAuditSummary', { schemes: aa.totalSchemes || 0, policies: aa.totalPolicies || 0, routes: aa.totalBoundRoutes || 0 }))}</span>`
    : '';
  banner.hidden = false;
  if (undecl.length === 0 && unused.length === 0) {
    banner.className = 'audit-banner audit-ok';
    banner.innerHTML = `<div class="audit-banner-items"><span>${t('routes.permAuditOk', { n: pa.totalDeclared })}</span>${authPill}</div>`;
  } else {
    banner.className = undecl.length > 0 ? 'audit-banner' : 'audit-banner audit-ok';
    banner.innerHTML = `
      <div class="audit-banner-items">
        <strong>${esc(t('routes.permAuditLabel'))}</strong>
        <span class="badge">${esc(t('routes.declared', { n: pa.totalDeclared }))}</span>
        <span class="badge badge-ok">${esc(t('routes.bound', { n: pa.totalBound }))}</span>
        ${authPill}
        ${undecl.length ? `
          <span class="muted-note" style="font-size:12px">${esc(t('routes.undeclaredLabel', { n: undecl.length }))}</span>
          ${undecl.map((code) => `<button type="button" class="badge badge-err link-chip" data-filter-perm="${esc(code)}">${esc(code)} →</button>`).join('')}
        ` : ''}
      </div>
      ${unused.length ? `
        <details class="lint-spec-details">
          <summary>${esc(t('routes.unusedToggle', { n: unused.length }))}</summary>
          <div class="chip-list" style="margin-top:6px">
            ${unused.map((code) => `<button type="button" class="badge link-chip" data-filter-perm="${esc(code)}">${esc(code)}</button>`).join('')}
          </div>
        </details>
      ` : ''}
    `;
    $$('[data-filter-perm]', banner).forEach((btn) => {
      btn.addEventListener('click', () => {
        $('#routeDomainFilter').value = '';
        if ($('#routeSurfaceFilter')) $('#routeSurfaceFilter').value = '';
        $('#routeSecurityFilter').value = '';
        if ($('#routeDocFilter')) $('#routeDocFilter').value = '';
        $('#routeSearch').value = btn.dataset.filterPerm;
        updateRoutesView();
        // Auto-expand the matching route so user immediately sees it
        const firstRow = document.querySelector('#routesGroupedContainer [data-toggle-route], #routesTableBody [data-toggle-route]');
        if (firstRow) {
          firstRow.scrollIntoView({ behavior: 'smooth', block: 'center' });
        }
      });
    });
  }

  updateRoutesView();
  renderRouteDocLintBanner(s);
  renderPermissionCatalog(s);
}

function renderRouteDocLintBanner(s) {
  const rep = s.routeDocLint;
  const el = $('#routeDocLintBanner');
  if (!rep || !el) return;
  const checked = rep.totalRoutes - rep.exemptRoutes;
  const allOk = rep.missingRoutes === 0 && rep.invalidRoutes === 0;
  el.hidden = false;
  el.className = allOk ? 'audit-banner audit-ok' : 'audit-banner';

  const specExample = `# contract/contract.yaml
version: 1
operations:
  - name: GetItem
    kind: query
    method: GET
    path: /catalog/v1/items/{id}
    input: {id: path.id}
    output: [id, title]
    permission: catalog:read
    success: 200

# AI Agent
make gen
make verify
# AI Agent / Pre-commit Incremental Lint (Permissions + RLS + @route):
appkit viz -root . -lint -changed -fail-on warning
# Full Workspace Error Gate (CI):
appkit viz -root . -lint -fail-on error`;

  el.innerHTML = `
    <div class="audit-banner-items">
      <strong>${esc(t('rdoc.lintLabel'))}</strong>
      <span class="badge ${allOk ? 'badge-ok' : 'badge-warn'}">${esc(t('rdoc.coverage', { pct: rep.coveragePct, doc: rep.documentedRoutes, checked }))}</span>
      ${rep.missingRoutes ? `<span class="badge badge-warn">${esc(t('rdoc.missingCount', { n: rep.missingRoutes }))}</span>` : ''}
      ${rep.exemptRoutes ? `<span class="badge">${esc(t('rdoc.exemptCount', { n: rep.exemptRoutes }))}</span>` : ''}
    </div>
    <details class="lint-spec-details">
      <summary>${esc(t('rdoc.specToggle'))}</summary>
      <pre class="route-stub-pre">${esc(specExample)}</pre>
    </details>
  `;
}

function updateRoutesView() {
  const s = state.snap;
  if (!s) return;
  const q = ($('#routeSearch').value || '').trim().toLowerCase();
  const dom = $('#routeDomainFilter').value;
  const surf = $('#routeSurfaceFilter')?.value || '';
  const sec = $('#routeSecurityFilter').value;
  const docFilter = $('#routeDocFilter')?.value || '';

  const allRoutes = s.repos.flatMap((r) => r.routes || []);
  const filtered = allRoutes.filter((r) => {
    if (dom && (r.domain || r.repo) !== dom) return false;
    if (surf === '__default__' && r.surface) return false;
    if (surf && surf !== '__default__' && r.surface !== surf) return false;
    if (sec && r.security !== sec) return false;
    if (docFilter) {
      if (docFilter === 'missing' && r.docStatus !== 'missing' && r.docStatus !== 'invalid') return false;
      if (docFilter !== 'missing' && r.docStatus !== docFilter) return false;
    }
    if (q) {
      const hay = `${r.domain} ${r.repo} ${r.surface || ''} ${(r.applications || []).join(' ')} ${r.method} ${r.pattern} ${r.permission || ''} ${r.authScheme || ''} ${r.authPolicy || ''} ${r.handler || ''} ${r.summary || ''} ${r.description || ''} ${r.file}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });

  const counts = { public: 0, 'api-auth': 0, permission: 0, 'internal-service': 0, auth: 0, mount: 0 };
  filtered.forEach((r) => { counts[r.security] = (counts[r.security] || 0) + 1; });
  $('#routeSecuritySummary').innerHTML = `
    <span class="badge badge-warn">${esc(t('routes.secBadge.public'))}: ${counts.public}</span>
    ${counts['api-auth'] ? `<span class="badge badge-cyan">${esc(t('routes.secBadge.apiAuth'))}: ${counts['api-auth']}</span>` : ''}
    <span class="badge badge-ok">${esc(t('routes.secBadge.permission'))}: ${counts.permission}</span>
    <span class="badge badge-violet">${esc(t('routes.secBadge.internal'))}: ${counts['internal-service']}</span>
    <span class="badge badge-accent">${esc(t('routes.secBadge.auth'))}: ${counts.auth}</span>
  `;

  const isGrouped = state.routeViewMode === 'grouped';
  $('#routesGroupedContainer').hidden = !isGrouped;
  $('#routesTableContainer').hidden = isGrouped;

  if (isGrouped) renderGroupedRoutes(filtered);
  else renderFlatRoutesTable(filtered);
}

function routeSpecSummaryText(r) {
  const sp = r.spec;
  if (!sp) return '';
  if (sp.contractPkg) return sp.contractPkg;
  const parts = [];
  const reqCount = (sp.pathParams?.length || 0) + (sp.queryParams?.length || 0) + (sp.requestBody?.length || 0);
  const resCount = sp.responseBody?.length || 0;
  if (reqCount > 0) parts.push(`Req ${reqCount}`);
  if (sp.responses?.length) parts.push(sp.responses.map(res => res.status).join(' / '));
  else if (resCount > 0) parts.push(`Res ${resCount}`);
  return parts.join(' · ');
}

function renderParamFieldList(fields, isRequest) {
  return `
    <div class="param-list">
      ${(fields || []).map((f) => {
        const reqBadge = isRequest
          ? (f.required
              ? `<span class="req-pill is-required">${esc(t('rspec.required'))}</span>`
              : `<span class="req-pill is-optional">${esc(t('rspec.optional'))}</span>`)
          : (f.required
              ? `<span class="req-pill is-always">${esc(t('rspec.always'))}</span>`
              : `<span class="req-pill is-optional">${esc(t('rspec.optional'))}</span>`);
        const nullBadge = f.nullable ? `<span class="req-pill is-optional">${esc(t('rspec.nullable'))}</span>` : '';
        const enumRow = (f.enumValues || []).length
          ? `<div class="enum-row">
               <span class="enum-label">${esc(t('rspec.allowedValues'))}:</span>
               ${f.enumValues.map((v) => `<span class="enum-val">${esc(v)}</span>`).join('')}
             </div>`
          : '';
        const docRow = f.doc ? `<div class="param-doc">${esc(f.doc)}</div>` : '';
        const nested = (f.children || []).length
          ? `<details class="nested-fields">
               <summary>${esc(t('rspec.nestedFields', { n: f.children.length }))}</summary>
               ${renderParamFieldList(f.children, isRequest)}
             </details>`
          : '';
        return `
          <div class="param-row">
            <div class="param-row-top">
              <span class="param-left">
                <span class="param-name">${esc(f.name)}</span>
                <span class="param-type">${esc(f.type)}</span>
              </span>
              <span class="param-right">${nullBadge}${reqBadge}</span>
            </div>
            ${enumRow}
            ${docRow}
            ${nested}
          </div>
        `;
      }).join('')}
    </div>
  `;
}

function buildSampleJSON(fields) {
  const obj = {};
  for (const f of fields || []) {
    if ((f.children || []).length) {
      const childObj = buildSampleJSON(f.children);
      obj[f.name] = String(f.type || '').startsWith('[]') ? [childObj] : childObj;
    } else if ((f.enumValues || []).length) {
      obj[f.name] = f.enumValues[0];
    } else {
      const ft = String(f.type || '').toLowerCase();
      if (ft.startsWith('[]')) obj[f.name] = [];
      else if (ft.startsWith('map[')) obj[f.name] = {};
      else if (ft.includes('bool')) obj[f.name] = false;
      else if (ft.includes('int') || ft.includes('float')) obj[f.name] = 0;
      else if (ft.includes('decimal')) obj[f.name] = '100.00';
      else if (ft.includes('timestamp')) obj[f.name] = '2026-01-01T00:00:00Z';
      else if (ft === 'json') obj[f.name] = [];
      else obj[f.name] = '';
    }
  }
  return obj;
}

function renderRouteDocBox(r) {
  const status = r.docStatus || 'missing';
  const badgeMap = {
    ok: `<span class="badge badge-ok">${esc(t('rdoc.documented'))}</span>`,
    missing: `<span class="badge badge-warn">${esc(t('rdoc.missing'))}</span>`,
    invalid: `<span class="badge badge-err">${esc(t('rdoc.invalid'))}</span>`,
    exempt: `<span class="badge">${esc(t('rdoc.exempt'))}</span>`,
  };
  const statusBadge = badgeMap[status] || '';
  const issuesHtml = (r.docIssues || []).map((iss) => `
    <div class="muted-note" style="font-size:11.5px">
      <span class="badge ${iss.severity === 'error' ? 'badge-warn' : 'badge-accent'}">${esc(iss.rule)}</span>
      <span>${esc(iss.message)}</span>
    </div>
  `).join('');

  if (status === 'ok') {
    return `
      <div class="route-doc-box is-ok">
        <div class="route-doc-top">
          <span><strong>${esc(r.summary)}</strong> ${r.tag ? `<span class="badge">${esc(r.tag)}</span>` : ''} ${r.deprecated ? `<span class="badge badge-err">DEPRECATED: ${esc(r.deprecated)}</span>` : ''}</span>
          ${statusBadge}
        </div>
        ${r.description ? `<div class="muted-note">${esc(r.description)}</div>` : ''}
        ${issuesHtml}
      </div>
    `;
  }
  if (status === 'exempt') {
    return '';
  }

  return `
    <div class="route-doc-box is-missing">
      <div class="route-doc-top">
        <span class="chip-list">${statusBadge} <span class="muted-note" style="font-size:11.5px">${esc(t('rdoc.stubHint', { file: r.file, line: r.line }))}</span></span>
        ${r.docStub ? `<button type="button" class="btn btn-sm btn-ghost btn-copy-stub" data-stub="${esc(r.docStub)}">${esc(t('rdoc.copyStub'))}</button>` : ''}
      </div>
      ${issuesHtml}
      ${r.docStub ? `<pre class="route-stub-pre">${esc(r.docStub)}</pre>` : ''}
    </div>
  `;
}

function renderRouteAuthBox(r) {
  if (r.security !== 'api-auth' && !r.authScheme && !r.authPolicy) return '';
  const snap = state.snap;
  let schemeMeta = null;
  let policyMeta = null;
  if (snap && snap.repos) {
    for (const repo of snap.repos) {
      if (!schemeMeta && repo.authSchemes) {
        schemeMeta = repo.authSchemes.find((sc) => sc.name === r.authScheme) || null;
      }
      if (!policyMeta && repo.authPolicies) {
        policyMeta = repo.authPolicies.find((p) => p.scheme === r.authScheme && p.code === r.authPolicy) || null;
      }
    }
  }
  const scopesHtml = (policyMeta?.scopes || []).length
    ? `<span class="route-auth-kv"><span class="muted-note">${esc(t('rspec.authScopes'))}:</span> ${policyMeta.scopes.map((sc) => `<span class="badge">${esc(sc)}</span>`).join('')}</span>`
    : '';
  const flagsHtml = (policyMeta?.flags || []).length
    ? `<span class="route-auth-kv"><span class="muted-note">${esc(t('rspec.authFlags'))}:</span> ${policyMeta.flags.map((fl) => `<span class="badge badge-cyan">${esc(fl)}</span>`).join('')}</span>`
    : '';
  return `
    <div class="route-auth-box">
      <div class="route-auth-row">
        <span class="route-auth-kv">
          <span class="muted-note">${esc(t('rspec.authScheme'))}:</span>
          <span class="badge badge-cyan">${esc(r.authScheme || 'api-auth')}</span>
          ${schemeMeta?.displayName ? `<strong>${esc(schemeMeta.displayName)}</strong>` : ''}
        </span>
        <span class="route-auth-kv">
          <span class="muted-note">${esc(t('rspec.authPolicy'))}:</span>
          <span class="badge badge-accent">${esc(r.authPolicy || '—')}</span>
          ${policyMeta?.name ? `<span>${esc(policyMeta.name)}</span>` : ''}
        </span>
        ${schemeMeta?.mechanism ? `<span class="route-auth-kv"><span class="muted-note">${esc(t('rspec.authMechanism'))}:</span> <code class="mono" style="font-size:11px">${esc(schemeMeta.mechanism)}</code></span>` : ''}
      </div>
      ${(scopesHtml || flagsHtml) ? `<div class="route-auth-row">${scopesHtml}${flagsHtml}</div>` : ''}
    </div>
  `;
}

function renderRouteSpecPanel(r) {
  const apps = r.applications?.length
    ? `<div class="muted-note">${esc(t('routes.applications'))} · ${esc(r.applications.join(', '))}</div>`
    : '';
  const docBox = apps + renderRouteDocBox(r);
  const authBox = renderRouteAuthBox(r);
  const sp = r.spec;
  if (!sp) {
    return `
      <div class="route-expand-panel">
        ${docBox}
        ${authBox}
        <span class="muted-note">${esc(t('rspec.noSpec', { file: r.file, line: r.line }))}</span>
      </div>
    `;
  }

  // Left Pane: Request
  const pathCount = sp.pathParams?.length || 0;
  const queryCount = sp.queryParams?.length || 0;
  const bodyCount = sp.requestBody?.length || 0;
  const hasAnyReq = pathCount + queryCount + bodyCount > 0;

  const reqSections = [];
  if (pathCount) {
    reqSections.push(`
      <div>
        <div class="spec-subhead"><span>${esc(t('rspec.pathParams'))}</span><span>${pathCount}</span></div>
        ${renderParamFieldList(sp.pathParams, true)}
      </div>
    `);
  }
  if (queryCount) {
    reqSections.push(`
      <div>
        <div class="spec-subhead"><span>${esc(t('rspec.queryParams'))}</span><span>${queryCount}</span></div>
        ${renderParamFieldList(sp.queryParams, true)}
      </div>
    `);
  }
  if (bodyCount) {
    reqSections.push(`
      <div>
        <div class="spec-subhead">
          <span>${esc(t('rspec.bodyFields'))}</span>
          <span>${sp.requestOptionalBody ? esc(t('rspec.optBodyNote')) + ' · ' : ''}${bodyCount}</span>
        </div>
        ${renderParamFieldList(sp.requestBody, true)}
      </div>
    `);
  }
  if (!hasAnyReq) {
    reqSections.push(`<div class="muted-note">${esc(t('rspec.noReqBody'))}</div>`);
  }

  // Right Pane: Response
  const statusCode = sp.responseStatus || 200;
  const statusClass = statusCode >= 200 && statusCode < 300 ? 'badge-ok' : 'badge-warn';
  const resCount = sp.responseBody?.length || 0;

  let resBodyHTML = '';
  const declared = sp.responses?.length > 0;
  if (declared) {
    resBodyHTML = sp.responses.map(res => {
      const type = (res.array ? '[]' : '') + (res.type || '');
      const headers = Object.entries(res.headers || {}).map(([k, v]) =>
        `<div class="muted-note">${esc(k)}: ${esc(v || 'string')}</div>`).join('');
      const fields = res.fields?.length ? renderParamFieldList(res.fields, false) : '';
      return `<div><div class="spec-subhead">
        <span>HTTP ${esc(res.status)}</span>
        <span>${esc(res.kind)} ${esc(type)}${res.open ? ', …' : ''}</span>
      </div>${headers}${fields}</div>`;
    }).join('');
  } else if (sp.contractPkg) {
    resBodyHTML = `
      <div class="muted-note">${esc(t('rspec.contractMountHint'))}</div>
      <div>
        <button type="button" class="badge badge-violet link-chip" data-open-contract="${esc(sp.contractPkg)}">
          ${esc(sp.contractPkg)} · ${esc(t('rspec.openContract'))}
        </button>
      </div>
    `;
  } else if (resCount > 0) {
    resBodyHTML = `
      <div>
        <div class="spec-subhead"><span>${esc(t('rspec.resFields'))}</span><span>${resCount}</span></div>
        ${renderParamFieldList(sp.responseBody, false)}
      </div>
    `;
  } else {
    resBodyHTML = `<div class="muted-note">${esc(t('rspec.noResBody'))}</div>`;
  }

  const reqSampleAttr = bodyCount > 0 ? esc(JSON.stringify(buildSampleJSON(sp.requestBody), null, 2)) : '';
  const branch = sp.responses?.[0];
  let sample = resCount > 0 ? buildSampleJSON(sp.responseBody) : null;
  if (sample && branch?.array) sample = [sample];
  if (sample && branch?.kind === 'data') sample = {data: sample};
  const resSampleAttr = sample ? esc(JSON.stringify(sample, null, 2)) : '';

  return `
    <div class="route-expand-panel">
      ${docBox}
      ${authBox}
      <div class="route-split-grid">
        <div class="spec-pane">
          <div class="spec-pane-head">
            <span class="spec-pane-title">
              <span>${esc(t('rspec.request'))}</span>
              ${sp.requestType ? `<span class="badge badge-accent">${esc(sp.requestType)}</span>` : ''}
            </span>
            <span class="chip-list">
              ${reqSampleAttr ? `<button type="button" class="btn btn-sm btn-ghost btn-copy-sample" data-json="${reqSampleAttr}">${esc(t('rspec.copyJson'))}</button>` : ''}
            </span>
          </div>
          <div class="spec-pane-body">${reqSections.join('')}</div>
        </div>

        <div class="spec-pane">
          <div class="spec-pane-head">
            <span class="spec-pane-title">
              <span>${esc(t('rspec.response'))}</span>
              ${declared ? '' : `<span class="badge ${statusClass}">HTTP ${statusCode}</span>`}
              ${sp.responseType ? `<span class="badge badge-violet">${esc(sp.responseType)}</span>` : ''}
            </span>
            <span class="chip-list">
              ${resSampleAttr ? `<button type="button" class="btn btn-sm btn-ghost btn-copy-sample" data-json="${resSampleAttr}">${esc(t('rspec.copyJson'))}</button>` : ''}
            </span>
          </div>
          <div class="spec-pane-body">${resBodyHTML}</div>
        </div>
      </div>
    </div>
  `;
}

function bindExpandedPanelActions(root) {
  $$('.btn-copy-sample', root).forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      try {
        await navigator.clipboard.writeText(btn.dataset.json || '{}');
        btn.textContent = t('action.copied');
        setTimeout(() => { btn.textContent = t('rspec.copyJson'); }, 1400);
      } catch (_) {}
    });
  });
  $$('.btn-copy-stub', root).forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      try {
        await navigator.clipboard.writeText(btn.dataset.stub || '');
        btn.textContent = t('action.copied');
        setTimeout(() => { btn.textContent = t('rdoc.copyStub'); }, 1400);
      } catch (_) {}
    });
  });
  $$('[data-open-contract]', root).forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      jumpToContract(btn.dataset.openContract);
    });
  });
}

function renderGroupedRoutes(routes) {
  const el = $('#routesGroupedContainer');
  if (!routes.length) {
    el.innerHTML = `<div class="empty-hint"><p>${esc(t('routes.empty'))}</p></div>`;
    return;
  }

  const byDomain = new Map();
  for (const r of routes) {
    const domName = r.domain || r.repo;
    const key = r.surface ? `${domName}::${r.surface}` : domName;
    if (!byDomain.has(key)) byDomain.set(key, { domain: domName, surface: r.surface || '', repo: r.repo, category: r.category, prefixes: new Map(), total: 0 });
    const dg = byDomain.get(key);
    dg.total++;
    const pref = r.group || '/';
    if (!dg.prefixes.has(pref)) dg.prefixes.set(pref, []);
    dg.prefixes.get(pref).push(r);
  }

  el.innerHTML = Array.from(byDomain.values()).map((dg, idx) => {
    const openAttr = idx < 3 || byDomain.size <= 3 ? 'open' : '';
    const prefixHTML = Array.from(dg.prefixes.entries()).map(([prefix, list]) => `
      <div class="route-prefix-block">
        <div class="route-prefix-head">
          <span>${esc(prefix)}</span>
          <span>${esc(t('routes.endpoints', { n: list.length }))}</span>
        </div>
        ${list.map((r) => {
          const rid = r.id || `${r.repo}|${r.method}|${r.pattern}`;
          const isOpen = state.expandedRouteIds.has(rid);
          const specSum = routeSpecSummaryText(r);
          return `
            <div class="route-item-wrap ${isOpen ? 'expanded' : ''}" data-rid="${esc(rid)}">
              <div class="route-item-row clickable" role="button" tabindex="0" aria-expanded="${isOpen}" data-toggle-route="${esc(rid)}">
                <span class="route-chevron" aria-hidden="true">▸</span>
                <span class="method-pill method-${esc(r.method)}">${esc(r.method)}</span>
                <span class="mono">
                  ${esc(r.pattern)}
                  ${r.summary ? `<span class="route-summary-sub">${esc(r.summary)}</span>` : ''}
                </span>
                <span>${securityBadgeHTML(r.security)}</span>
                <span class="mono">${routePolicyCellHTML(r)}</span>
                <span class="mono muted-note" title="${esc(r.file)}:${r.line}">${esc(truncate(r.handler || `${r.file}:${r.line}`, 30))}</span>
                <span class="route-spec-pill">${specSum ? `<span class="badge">${esc(specSum)}</span>` : ''}</span>
              </div>
              ${isOpen ? renderRouteSpecPanel(r) : ''}
            </div>
          `;
        }).join('')}
      </div>
    `).join('');

    return `
      <details class="route-domain-group" ${openAttr}>
        <summary class="route-domain-summary">
          <span class="route-domain-title">
            <span>▸ ${esc(dg.domain)}</span>
            ${dg.surface ? `<span class="badge badge-surface">${esc(dg.surface)}</span>` : ''}
            <span class="badge">${esc(groupLabel(dg.category || 'infra'))}</span>
          </span>
          <span class="chip-list">
            <span class="badge">${esc(t('routes.groups', { n: dg.prefixes.size }))}</span>
            <span class="badge badge-accent">${esc(t('routes.routesCount', { n: dg.total }))}</span>
          </span>
        </summary>
        ${prefixHTML}
      </details>
    `;
  }).join('');

  $$('[data-toggle-route]', el).forEach((row) => {
    const toggle = () => {
      const rid = row.dataset.toggleRoute;
      if (state.expandedRouteIds.has(rid)) state.expandedRouteIds.delete(rid);
      else state.expandedRouteIds.add(rid);
      updateRoutesView();
    };
    row.addEventListener('click', toggle);
    row.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        toggle();
      }
    });
  });
  bindExpandedPanelActions(el);
}

function renderFlatRoutesTable(filtered) {
  const tbody = $('#routesTableBody');
  if (!filtered.length) {
    tbody.innerHTML = `<tr><td colspan="6" class="table-empty">${esc(t('routes.empty'))}</td></tr>`;
    return;
  }
  tbody.innerHTML = filtered.map((r) => {
    const rid = r.id || `${r.repo}|${r.method}|${r.pattern}`;
    const isOpen = state.expandedRouteIds.has(rid);
    const specSum = routeSpecSummaryText(r);
    return `
      <tr class="table-route-row" data-toggle-route="${esc(rid)}">
        <th scope="row" class="mono">${isOpen ? '▾ ' : '▸ '}${esc(r.domain || r.repo)}${r.surface ? ` <span class="badge badge-surface">${esc(r.surface)}</span>` : ''}</th>
        <td><span class="method-pill method-${esc(r.method)}">${esc(r.method)}</span></td>
        <td class="mono">${esc(r.pattern)} ${specSum ? `<span class="badge" style="margin-left:6px">${esc(specSum)}</span>` : ''}</td>
        <td>${securityBadgeHTML(r.security)}</td>
        <td class="mono">${routePolicyCellHTML(r)}</td>
        <td class="mono muted-note">${esc(r.handler ? `${r.handler} · ` : '')}${esc(r.file)}:${r.line}</td>
      </tr>
      ${isOpen ? `<tr class="table-expand-row"><td colspan="6">${renderRouteSpecPanel(r)}</td></tr>` : ''}
    `;
  }).join('');

  $$('[data-toggle-route]', tbody).forEach((row) => {
    row.addEventListener('click', () => {
      const rid = row.dataset.toggleRoute;
      if (state.expandedRouteIds.has(rid)) state.expandedRouteIds.delete(rid);
      else state.expandedRouteIds.add(rid);
      updateRoutesView();
    });
  });
  bindExpandedPanelActions(tbody);
}

function renderPermissionCatalog(s) {
  const seen = new Set();
  const perms = [];
  const addPerm = (p) => {
    if (!p || !p.code || seen.has(p.code)) return;
    seen.add(p.code);
    perms.push(p);
  };
  (s.repos || []).forEach((r) => (r.permissions || []).forEach(addPerm));
  (s.externalDomains || []).forEach((ext) => (ext.permissions || []).forEach(addPerm));
  perms.sort((a, b) => (b.boundRoutes - a.boundRoutes) || a.code.localeCompare(b.code));
  $('#permCatalogCount').textContent = t('routes.permCatalogCount', { n: perms.length });
  $('#permCatalogGrid').innerHTML = perms.map((p) => `
    <div class="perm-card">
      <div class="perm-card-head">
        <span class="perm-code">${esc(p.code)}</span>
        <span class="chip-list">
          <span class="badge ${p.boundRoutes > 0 ? 'badge-ok' : 'badge-warn'}">${esc(t('routes.routesCount', { n: p.boundRoutes }))}</span>
          <span class="badge">${esc(p.domain || p.repo)}</span>
        </span>
      </div>
      <div class="perm-desc"><strong>${esc(p.name || p.constName || '')}</strong>${p.description ? ` — ${esc(p.description)}` : ''}</div>
    </div>
  `).join('') || `<div class="muted-note">${esc(t('routes.empty'))}</div>`;
}

function routePolicyCellHTML(r) {
  if (r.permission) {
    return `<span class="badge badge-accent">${esc(r.permission)}</span>`;
  }
  const policyLabel = r.authPolicy || r.authPolicyRaw;
  if (policyLabel) {
    const schemeLabel = r.authScheme || r.authSchemeRaw || '';
    const title = schemeLabel ? `${schemeLabel} / ${policyLabel}` : policyLabel;
    return `<span class="badge badge-cyan" title="${esc(title)}">${esc(policyLabel)}</span>`;
  }
  return '<span class="muted-note">—</span>';
}

function securityBadgeHTML(sec) {
  switch (sec) {
    case 'public': return `<span class="badge badge-warn">${esc(t('routes.secBadge.public'))}</span>`;
    case 'api-auth': return `<span class="badge badge-cyan">${esc(t('routes.secBadge.apiAuth'))}</span>`;
    case 'permission': return `<span class="badge badge-ok">${esc(t('routes.secBadge.permission'))}</span>`;
    case 'internal-service': return `<span class="badge badge-violet">${esc(t('routes.secBadge.internal'))}</span>`;
    case 'auth': return `<span class="badge badge-accent">${esc(t('routes.secBadge.auth'))}</span>`;
    default: return `<span class="badge">${esc(sec)}</span>`;
  }
}

/* ============================================================
   11. Contracts & Events Panel
   ============================================================ */
function renderContractsPanel(s) {
  const q = ($('#contractSearch').value || '').trim().toLowerCase();
  const mode = state.contractKindFilter;

  const contracts = (mode === 'events' ? [] : (s.contracts || [])).filter((c) => {
    if (!q) return true;
    const methodMatch = (c.methods || []).some((m) => m.name.toLowerCase().includes(q) || m.path.toLowerCase().includes(q));
    return c.package.toLowerCase().includes(q) || (c.system || '').toLowerCase().includes(q) || methodMatch;
  });
  const events = (mode === 'contracts' ? [] : (s.sharedEvents || [])).filter((e) =>
    !q || e.topic.toLowerCase().includes(q) || (e.constName || '').toLowerCase().includes(q)
  );

  if (!state.selectedContractOrEvent) {
    if (contracts.length) state.selectedContractOrEvent = { kind: 'contract', id: contracts[0].package };
    else if (events.length) state.selectedContractOrEvent = { kind: 'event', id: events[0].topic };
  }

  const tree = $('#contractSidebarTree');
  let html = '';

  if (contracts.length) {
    const byCat = groupBy(contracts, (c) => c.category || 'infra');
    html += `<div class="sidebar-section-label">${esc(t('contracts.sectionContracts', { n: contracts.length }))}</div>`;
    for (const [cat, list] of byCat.entries()) {
      html += `
        <div class="sidebar-group-block">
          <div class="sidebar-group-head"><span>${esc(groupLabel(cat))}</span><span>${list.length}</span></div>
          <ul class="nav-list">
            ${list.map((c) => {
              const active = state.selectedContractOrEvent?.kind === 'contract' && state.selectedContractOrEvent.id === c.package;
              return `
                <li>
                  <button type="button" class="nav-item-btn ${active ? 'active' : ''}" data-kind="contract" data-id="${esc(c.package)}">
                    <span class="nav-item-title">${esc(c.package)}</span>
                    <span class="badge">${(c.methods || []).length}m</span>
                  </button>
                </li>
              `;
            }).join('')}
          </ul>
        </div>
      `;
    }
  }

  if (events.length) {
    const byCat = groupBy(events, (e) => e.category || 'infra');
    html += `<div class="sidebar-section-label">${esc(t('contracts.sectionEvents', { n: events.length }))}</div>`;
    for (const [cat, list] of byCat.entries()) {
      html += `
        <div class="sidebar-group-block">
          <div class="sidebar-group-head"><span>${esc(groupLabel(cat))}</span><span>${list.length}</span></div>
          <ul class="nav-list">
            ${list.map((e) => {
              const active = state.selectedContractOrEvent?.kind === 'event' && state.selectedContractOrEvent.id === e.topic;
              return `
                <li>
                  <button type="button" class="nav-item-btn ${active ? 'active' : ''}" data-kind="event" data-id="${esc(e.topic)}">
                    <span class="nav-item-title" title="${esc(e.topic)}">${esc(e.topic)}</span>
                    <span class="badge badge-cyan">${(e.subscribers || []).length}s</span>
                  </button>
                </li>
              `;
            }).join('')}
          </ul>
        </div>
      `;
    }
  }

  tree.innerHTML = html || `<div class="muted-note" style="padding:8px">${esc(t('contracts.empty'))}</div>`;
  $$('.nav-item-btn', tree).forEach((btn) => {
    btn.addEventListener('click', () => {
      state.selectedContractOrEvent = { kind: btn.dataset.kind, id: btn.dataset.id };
      renderContractsPanel(state.snap);
    });
  });

  renderContractOrEventDetail(s);
}

function renderContractOrEventDetail(s) {
  const pane = $('#contractDetailPane');
  const sel = state.selectedContractOrEvent;
  if (!sel) return;

  if (sel.kind === 'contract') {
    const c = (s.contracts || []).find((x) => x.package === sel.id);
    if (!c) return;
    pane.innerHTML = `
      <div class="detail-header">
        <div>
          <h2>${esc(c.package)}</h2>
          <div class="muted-note mono">${esc(c.relPath)}</div>
        </div>
        <div class="chip-list">
          ${c.provider
            ? `<button type="button" class="badge badge-ok link-chip" data-jump-domain="${esc(c.provider)}">${esc(t('contracts.provider', { name: c.provider }))}</button>`
            : `<span class="badge">${esc(t('contracts.providerExt'))}</span>`}
          ${(c.consumers || []).map((cn) => `<button type="button" class="badge badge-violet link-chip" data-jump-domain="${esc(cn)}">${esc(t('contracts.consumer', { name: cn }))}</button>`).join('')}
        </div>
      </div>

      <div class="compat-bar">
        <strong>${esc(t('compat.label'))}</strong>
        <label class="muted-note" for="compatBaseRefSel">${esc(t('compat.baseRef'))}:</label>
        <select id="compatBaseRefSel" class="select" style="height:28px;font-size:12px">
          <option value="HEAD">HEAD</option>
        </select>
        <button type="button" class="btn btn-sm" id="btnRunCompatCheck">${esc(t('compat.runBtn'))}</button>
        <span class="muted-note mono" id="compatRepoHint"></span>
      </div>
      <div id="compatResultArea" class="compat-result" hidden></div>

      <div class="insp-section">
        <h4>${esc(t('contracts.rpcMethods', { n: (c.methods || []).length }))}</h4>
        <div class="method-list">
          ${(c.methods || []).map((m) => `
            <div class="method-card">
              <div class="method-card-head">
                <div>
                  <span class="method-name">${esc(m.name)}</span>
                  <span class="method-path"> · ${esc(m.path)}</span>
                </div>
                <span class="badge ${m.idempotent ? 'badge-ok' : 'badge-warn'}">${esc(m.idempotent ? t('contracts.idempotent') : t('contracts.mutation'))}</span>
              </div>
              <div class="method-body">
                ${m.doc ? `<p class="method-doc">${esc(m.doc)}</p>` : ''}
                <div class="io-grid">
                  <div class="io-box">
                    <h5>${esc(t('contracts.request', { n: (m.request || []).length }))}</h5>
                    ${(m.request || []).map((f) => `
                      <div class="field-row">
                        <span>${esc(f.name)}${f.required ? '<span class="field-req">*</span>' : ''}</span>
                        <span class="field-type">${esc(f.type)}</span>
                      </div>
                    `).join('') || '<span class="muted-note">—</span>'}
                  </div>
                  <div class="io-box">
                    <h5>${esc(t('contracts.response', { n: (m.response || []).length }))}</h5>
                    ${(m.response || []).map((f) => `
                      <div class="field-row">
                        <span>${esc(f.name)}${f.required ? '<span class="field-req">*</span>' : ''}</span>
                        <span class="field-type">${esc(f.type)}</span>
                      </div>
                    `).join('') || '<span class="muted-note">—</span>'}
                  </div>
                </div>
              </div>
            </div>
          `).join('')}
        </div>
      </div>

      ${(c.types || []).length ? `
        <div class="insp-section">
          <h4>${esc(t('contracts.sharedTypes', { n: c.types.length }))}</h4>
          <div class="schema-tables-grid">
            ${c.types.map((ct) => `
              <div class="table-card">
                <div class="table-card-head">
                  <div class="table-card-head-row">
                    <span class="table-card-title" title="${esc(ct.name)}">${esc(ct.name)}</span>
                    <span class="badge">${esc(t('contracts.fieldsCount', { n: (ct.fields || []).length }))}</span>
                  </div>
                </div>
                <div class="table-card-cols">
                  ${ct.doc ? `<p class="muted-note" style="margin:4px 0 8px">${esc(ct.doc)}</p>` : ''}
                  ${(ct.fields || []).map((f) => `
                    <div class="col-row">
                      <span>${esc(f.name)}${f.required ? '<span class="field-req">*</span>' : ''}</span>
                      <span class="field-type">${esc(f.type)}</span>
                    </div>
                  `).join('')}
                </div>
              </div>
            `).join('')}
          </div>
        </div>
      ` : ''}
    `;
  } else {
    const e = (s.sharedEvents || []).find((x) => x.topic === sel.id);
    if (!e) return;
    pane.innerHTML = `
      <div class="detail-header">
        <div>
          <h2>${esc(e.topic)}</h2>
          <div class="muted-note mono">${esc(e.constName || '')} ${e.sourceFile ? `· ${esc(e.sourceFile)}` : ''}</div>
        </div>
        <span class="badge badge-cyan">${esc(t('contracts.eventTopicBadge'))}</span>
      </div>
      <div class="io-grid">
        <div class="io-box">
          <h5>${esc(t('contracts.publishers', { n: (e.publishers || []).length }))}</h5>
          <div class="chip-list">
            ${(e.publishers || []).map((p) => `<button type="button" class="badge badge-ok link-chip" data-jump-domain="${esc(p)}">${esc(p)} →</button>`).join('') || `<span class="muted-note">${esc(t('contracts.pubInferred'))}</span>`}
          </div>
        </div>
        <div class="io-box">
          <h5>${esc(t('contracts.subscribers', { n: (e.subscribers || []).length }))}</h5>
          <div class="chip-list">
            ${(e.subscribers || []).map((sub) => `<button type="button" class="badge badge-cyan link-chip" data-jump-domain="${esc(sub)}">${esc(sub)} →</button>`).join('') || `<span class="muted-note">${esc(t('contracts.subNone'))}</span>`}
          </div>
        </div>
      </div>
    `;
  }

  $$('[data-jump-domain]', pane).forEach((btn) => {
    btn.addEventListener('click', () => jumpToDomain(btn.dataset.jumpDomain, false));
  });

  if (sel.kind === 'contract') {
    const c = (s.contracts || []).find((x) => x.package === sel.id);
    if (c) wireContractCompatCheck(c);
  }
}

async function wireContractCompatCheck(contract) {
  const refSel = $('#compatBaseRefSel');
  const btn = $('#btnRunCompatCheck');
  const area = $('#compatResultArea');
  const repoHint = $('#compatRepoHint');
  if (!refSel || !btn) return;

  try {
    const res = await fetch(`/api/contract/refs?relPath=${encodeURIComponent(contract.relPath)}`);
    if (res.ok) {
      const data = await res.json();
      if ((data.refs || []).length) {
        refSel.innerHTML = data.refs.map((ref) => `<option value="${esc(ref)}">${esc(ref)}</option>`).join('');
        // Pre-select the previous tag/commit if available so one click immediately compares against last release
        if (data.refs.length > 2) refSel.value = data.refs[2];
        else if (data.refs.length > 1) refSel.value = data.refs[1];
      }
      if (data.repoDir) repoHint.textContent = `git: ${data.repoDir}`;
    }
  } catch (_) {}

  btn.addEventListener('click', async () => {
    btn.disabled = true;
    btn.textContent = t('compat.running');
    area.hidden = false;
    area.innerHTML = `<span class="muted-note">${esc(t('compat.running'))}</span>`;
    try {
      const res = await fetch('/api/contract/check', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-AppKit-Studio': '1' },
        body: JSON.stringify({ relPath: contract.relPath, baseRef: refSel.value }),
      });
      const data = await res.json();
      if (data.error) {
        area.innerHTML = `<div class="audit-banner"><span class="badge badge-warn">Notice</span><span>${esc(data.error)}</span></div>`;
        return;
      }

      const statusBanner = data.ok
        ? `<div class="audit-banner audit-ok"><div class="audit-banner-items"><span class="badge badge-ok">${esc(t('compat.ok'))}</span><span>${esc(data.summary)}</span></div></div>`
        : `<div class="audit-banner"><div class="audit-banner-items"><span class="badge badge-err">${esc(t('compat.breaking'))}</span><span>${esc(data.summary)}</span></div></div>`;

      const issuesHtml = (data.issues || []).length
        ? data.issues.map((is) => `
            <div class="finding-item">
              <span class="badge badge-err">${esc(is.code || 'breaking')}</span>
              ${is.path ? `<span class="finding-loc">${esc(is.path)}</span>` : ''}
              <span>${esc(is.message)}</span>
            </div>
          `).join('')
        : '';

      const diffHtml = (data.diffLines || []).length
        ? `<div class="diff-file-card">
            <div class="diff-file-head">
              <span>${esc(data.baseRef)} → working tree (${esc(contract.package)}/contract.yaml)</span>
              <span class="badge badge-accent">+${data.addedLines} / -${data.removedLines}</span>
            </div>
            <div class="diff-lines">${renderDiffRows(data.diffLines)}</div>
          </div>`
        : `<div class="muted-note">${esc(t('compat.noDiff'))}</div>`;

      area.innerHTML = `${statusBanner}${issuesHtml}${diffHtml}`;
    } catch (err) {
      area.innerHTML = `<span class="muted-note">${esc(err.message)}</span>`;
    } finally {
      btn.disabled = false;
      btn.textContent = t('compat.runBtn');
    }
  });
}

function renderDiffRows(diffLines) {
  return (diffLines || []).map((dl) => {
    const sign = dl.kind === 'add' ? '+' : (dl.kind === 'del' ? '-' : (dl.kind === 'hunk' ? '·' : ' '));
    return `<div class="diff-row diff-${dl.kind}"><span class="diff-num">${dl.oldNum || ''}</span><span class="diff-num">${dl.newNum || ''}</span><span class="diff-sign">${sign}</span><span>${esc(dl.text)}</span></div>`;
  }).join('');
}

/* ============================================================
   12. Schema & RLS Panel
   ============================================================ */
function buildSchemaEntities(s) {
  const entities = [];
  for (const r of s.repos || []) {
    if ((r.tables || []).length > 0 || (r.migrations || []).length > 0) {
      entities.push({
        id: r.name,
        scope: 'local',
        domain: r.domain || r.name,
        displayName: r.name,
        category: r.category || 'infra',
        tables: r.tables || [],
        migrations: r.migrations || [],
        queryFiles: r.queryFiles || [],
        sourceLabel: t('schema.fromMigrations'),
      });
    }
  }
  for (const ext of s.externalDomains || []) {
    if ((ext.tables || []).length > 0 || (ext.migrations || []).length > 0) {
      entities.push({
        id: 'ext:' + ext.name,
        scope: 'shared',
        domain: ext.name,
        displayName: `domain-${ext.name}`,
        category: ext.category || 'infra',
        tables: ext.tables || [],
        migrations: ext.migrations || [],
        queryFiles: ext.queryFiles || [],
        sourceLabel: `${ext.schemaSource || ext.version} · ${t('schema.fromMigrations')}`,
      });
    }
  }
  return entities;
}

function renderSchemaPanel(s) {
  const banner = $('#rlsAuditBanner');
  const gaps = s.rlsAudit || [];
  banner.hidden = false;
  if (gaps.length === 0) {
    banner.className = 'audit-banner audit-ok';
    banner.innerHTML = `<span>${t('schema.rlsPassed', { n: s.summary.tenantTableCount })}</span>`;
  } else {
    banner.className = 'audit-banner';
    banner.innerHTML = `
      <div class="audit-banner-items">
        <strong>${esc(t('schema.rlsGap', { n: gaps.length }))}</strong>
        ${gaps.slice(0, 8).map((g) => `
          <button type="button" class="badge ${g.severity === 'error' ? 'badge-err' : 'badge-warn'} link-chip" data-rls-repo="${esc(g.repo)}" data-rls-table="${esc(tableKey(g.schema, g.table))}">
            ${esc(tableKey(g.schema, g.table))}
          </button>
        `).join('')}
        ${gaps.length > 8 ? `<span class="muted-note">+${gaps.length - 8}</span>` : ''}
      </div>
    `;
    $$('[data-rls-repo]', banner).forEach((btn) => {
      btn.addEventListener('click', () => jumpToSchema(btn.dataset.rlsRepo, btn.dataset.rlsTable));
    });
  }

  const allEntities = buildSchemaEntities(s);
  const q = ($('#schemaSearch')?.value || '').trim().toLowerCase();
  const filtered = allEntities.filter((e) => {
    if (state.schemaScope !== 'all' && e.scope !== state.schemaScope) return false;
    if (!q) return true;
    const tMatch = e.tables.some((tbl) => tbl.name.toLowerCase().includes(q));
    return e.domain.toLowerCase().includes(q) || e.displayName.toLowerCase().includes(q) || tMatch;
  });

  if (!state.selectedSchemaRepo || !allEntities.some((e) => e.id === state.selectedSchemaRepo)) {
    state.selectedSchemaRepo = filtered[0]?.id || allEntities[0]?.id || null;
  }

  const byCat = groupBy(filtered, (e) => e.category || 'infra');
  const tree = $('#schemaSidebarTree');
  let html = '';
  for (const [cat, list] of byCat.entries()) {
    html += `
      <div class="sidebar-group-block">
        <div class="sidebar-group-head"><span>${esc(groupLabel(cat))}</span><span>${list.length}</span></div>
        <ul class="nav-list">
          ${list.map((e) => {
            const active = e.id === state.selectedSchemaRepo;
            const tCount = e.tables.length;
            const tenantCount = e.tables.filter((tbl) => tbl.hasTenantId).length;
            const forceCount = e.tables.filter((tbl) => tbl.hasTenantId && tbl.enableRls && tbl.forceRls).length;
            const gap = tenantCount > forceCount;
            return `
              <li>
                <button type="button" class="nav-item-btn ${active ? 'active' : ''}" data-repo="${esc(e.id)}">
                  <span class="nav-item-title">${esc(e.domain)}${e.scope === 'shared' ? ' · ⬡' : ''}</span>
                  <span class="badge ${gap ? 'badge-warn' : (tenantCount > 0 ? 'badge-ok' : '')}">${tCount}t</span>
                </button>
              </li>
            `;
          }).join('')}
        </ul>
      </div>
    `;
  }
  tree.innerHTML = html || `<div class="muted-note" style="padding:8px">${esc(t('routes.empty'))}</div>`;
  $$('.nav-item-btn', tree).forEach((btn) => {
    btn.addEventListener('click', () => {
      state.selectedSchemaRepo = btn.dataset.repo;
      renderSchemaPanel(state.snap);
    });
  });

  const ent = allEntities.find((e) => e.id === state.selectedSchemaRepo);
  const pane = $('#schemaDetailPane');
  if (!ent) return;

  const tables = ent.tables;
  const tenantTables = tables.filter((tbl) => tbl.hasTenantId);
  const forceRlsTables = tenantTables.filter((tbl) => tbl.enableRls && tbl.forceRls);
  const erSvg = buildMiniERSvg(tables);

  pane.innerHTML = `
    <div class="detail-header">
      <div>
        <h2>schema "${esc(ent.domain)}"</h2>
        <div class="muted-note mono">${esc(ent.displayName)} · ${esc(ent.sourceLabel)}</div>
      </div>
      <div class="chip-list">
        <span class="badge ${ent.scope === 'shared' ? 'badge-cyan' : 'badge-accent'}">${esc(ent.scope === 'shared' ? t('schema.sharedTag') : t('schema.localTag'))}</span>
        <span class="badge">${esc(t('schema.tablesCount', { n: tables.length }))}</span>
        ${tenantTables.length ? `<span class="badge ${tenantTables.length === forceRlsTables.length ? 'badge-ok' : 'badge-warn'}">Tenant RLS: ${forceRlsTables.length}/${tenantTables.length} FORCE</span>` : ''}
        <span class="badge">${esc(t('schema.migrationsCount', { n: ent.migrations.length }))}</span>
        ${ent.queryFiles.length ? `<span class="badge">${esc(t('schema.queriesCount', { n: ent.queryFiles.length }))}</span>` : ''}
        ${ent.scope === 'local' ? `<button type="button" class="btn btn-sm btn-ghost" id="btnSchemaToDrill">${esc(t('schema.archBtn'))}</button>` : ''}
      </div>
    </div>

    ${erSvg ? `<div class="insp-section"><h4>${esc(t('schema.fkTitle'))}</h4><div class="er-box">${erSvg}</div></div>` : ''}

    <div class="insp-section">
      <h4>${esc(t('schema.tablesTitle'))}</h4>
      <div class="schema-tables-grid">
        ${tables.map((tbl) => {
          const rlsBadge = tbl.hasTenantId
            ? (tbl.enableRls && tbl.forceRls
                ? '<span class="badge badge-ok">FORCE RLS</span>'
                : (tbl.enableRls ? '<span class="badge badge-warn">RLS (no FORCE)</span>' : '<span class="badge badge-err">NO RLS</span>'))
            : `<span class="badge">${esc(t('schema.systemShared'))}</span>`;
          const metaBadges = [
            tbl.partitionBy ? `<span class="badge badge-violet">${esc(tbl.partitionBy)}</span>` : '',
            tbl.partitionCount ? `<span class="badge">${tbl.partitionCount}p</span>` : '',
            tbl.indexCount ? `<span class="badge">${tbl.indexCount} idx</span>` : '',
          ].filter(Boolean).join('');
          return `
            <div class="table-card" data-table="${esc(tableKey(tbl.schema, tbl.name))}">
              <div class="table-card-head">
                <div class="table-card-head-row">
                  <span class="table-card-title" title="${esc(tableKey(tbl.schema, tbl.name))}">${esc(tableKey(tbl.schema, tbl.name))}</span>
                  ${rlsBadge}
                </div>
                ${metaBadges ? `<div class="table-card-meta">${metaBadges}</div>` : ''}
              </div>
              <div class="table-card-cols">
                ${(tbl.columns || []).map((col) => `
                  <div class="col-row">
                    <span class="${col.name === 'tenant_id' ? 'col-tenant' : ''}">
                      ${col.isPk ? '🔑 ' : ''}${esc(col.name)}${col.notNull ? '*' : ''}
                    </span>
                    <span class="col-type">${esc(col.type)}</span>
                  </div>
                `).join('')}
              </div>
            </div>
          `;
        }).join('')}
      </div>
    </div>

    <div class="insp-section">
      <h4>${esc(t('schema.migrationsTitle', { n: ent.migrations.length }))}</h4>
      <div class="chip-list">
        ${ent.migrations.map((m) => `<span class="badge">${esc(m.name)}</span>`).join('')}
      </div>
    </div>
  `;

  $('#btnSchemaToDrill')?.addEventListener('click', () => jumpToDomain(ent.id, true));
}

function buildMiniERSvg(tables) {
  const edges = [];
  const tableSet = new Set(tables.map((tbl) => tbl.name));
  // ForeignKey stores only the referenced name. An ambiguous diagram
  // could link a table to the wrong schema.
  if (tableSet.size !== tables.length) return '';
  tables.forEach((tbl) => {
    (tbl.foreignKeys || []).forEach((fk) => {
      if (tableSet.has(fk.refTable) && fk.refTable !== tbl.name) {
        edges.push({ from: tbl.name, to: fk.refTable, col: fk.column });
      }
    });
  });
  if (!edges.length) return '';

  const involved = [...new Set(edges.flatMap((e) => [e.from, e.to]))];
  const boxW = 190, boxH = 38, gapX = 48, gapY = 46;
  const cols = Math.min(4, involved.length);
  const pos = new Map();
  involved.forEach((name, i) => {
    pos.set(name, { x: 16 + (i % cols) * (boxW + gapX), y: 16 + Math.floor(i / cols) * (boxH + gapY) });
  });
  const w = 32 + cols * boxW + Math.max(0, cols - 1) * gapX;
  const rows = Math.ceil(involved.length / cols);
  const h = 32 + rows * boxH + Math.max(0, rows - 1) * gapY;

  const lines = edges.map((e) => {
    const a = pos.get(e.from), b = pos.get(e.to);
    return `<line x1="${a.x + boxW / 2}" y1="${a.y + boxH / 2}" x2="${b.x + boxW / 2}" y2="${b.y + boxH / 2}" stroke="var(--accent)" stroke-width="1.5" stroke-dasharray="4 2" opacity="0.8"/>`;
  }).join('');

  const boxes = involved.map((name) => {
    const p = pos.get(name);
    return `
      <g transform="translate(${p.x},${p.y})">
        <rect width="${boxW}" height="${boxH}" rx="6" fill="var(--surface)" stroke="var(--border-strong)" stroke-width="1.2"/>
        <text x="${boxW / 2}" y="23" text-anchor="middle" font-family="var(--font-mono)" font-size="11.5" fill="var(--text)">${esc(truncate(name, 24))}</text>
      </g>
    `;
  }).join('');

  return `<svg style="max-width:100%;height:auto;display:block" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}" role="img" aria-label="Table foreign key diagram">${lines}${boxes}</svg>`;
}

/* ============================================================
   13. Checks & Plan Sync Diff Panel
   ============================================================ */
async function runChecks(singleRepo = '') {
  const btn = $('#btnRunAllChecks');
  btn.disabled = true;
  btn.textContent = singleRepo ? t('checks.runningOne', { repo: singleRepo }) : t('checks.runningAll');
  $('#checksMetaText').textContent = t('checks.runningAll');

  try {
    const url = singleRepo ? `/api/checks?repo=${encodeURIComponent(singleRepo)}` : '/api/checks';
    const res = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-AppKit-Studio': '1' },
      body: '{}',
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();

    if (singleRepo && state.checkReport) {
      const updated = data.results[0];
      const idx = state.checkReport.results.findIndex((r) => r.repo === singleRepo);
      if (idx >= 0) state.checkReport.results[idx] = updated;
      else state.checkReport.results.push(updated);
      state.selectedCheckRepo = singleRepo;
    } else {
      state.checkReport = data;
      if (data.results.length && !state.selectedCheckRepo) {
        const firstIssue = data.results.find((r) => r.status !== 'healthy') || data.results[0];
        state.selectedCheckRepo = firstIssue.repo;
      }
    }

    state.checkReport.results.forEach((r) => state.checkStatusByRepo.set(r.repo, r.status));
    renderChecksReport();
    renderTopology();
  } catch (err) {
    $('#checksMetaText').textContent = `Check failed: ${err.message}`;
  } finally {
    btn.disabled = false;
    btn.textContent = t('checks.runAll');
  }
}

function renderChecksReport() {
  const rep = state.checkReport;
  if (!rep) return;

  const counts = { healthy: 0, advisory: 0, drift: 0, error: 0 };
  rep.results.forEach((r) => { counts[r.status] = (counts[r.status] || 0) + 1; });

  $('#count-doctor').textContent = counts.error + counts.drift > 0 ? `${counts.error + counts.drift}!` : 'OK';
  $('#checksMetaText').textContent = t('checks.metaDone', { ms: rep.durationMs, n: rep.results.length });
  $('#checksSummaryPills').innerHTML = `
    <span class="badge badge-ok">${esc(t('checks.status.healthy'))}: ${counts.healthy}</span>
    <span class="badge badge-accent">${esc(t('checks.status.advisory'))}: ${counts.advisory}</span>
    <span class="badge badge-warn">${esc(t('checks.status.drift'))}: ${counts.drift}</span>
    <span class="badge badge-err">${esc(t('checks.status.error'))}: ${counts.error}</span>
  `;

  $('#checksTableBody').innerHTML = rep.results.map((r) => {
    const statusBadge = {
      healthy: `<span class="badge badge-ok">${esc(t('checks.status.healthy'))}</span>`,
      advisory: `<span class="badge badge-accent">${esc(t('checks.status.advisory'))}</span>`,
      drift: `<span class="badge badge-warn">${esc(t('checks.status.drift'))}</span>`,
      error: `<span class="badge badge-err">${esc(t('checks.status.error'))}</span>`,
    }[r.status] || `<span class="badge">${esc(r.status)}</span>`;

    const advCount = (r.findings || []).filter((f) => f.severity === 'advisory').length;
    const errCount = (r.findings || []).filter((f) => f.severity === 'error').length;

    return `
      <tr>
        <th scope="row" class="mono">${esc(r.repo)}</th>
        <td>${statusBadge}</td>
        <td class="mono">${(r.driftFiles || []).length ? `<span class="badge badge-warn">${esc(t('checks.files', { n: r.driftFiles.length }))}</span>` : `<span class="muted-note">${esc(t('checks.clean'))}</span>`}</td>
        <td class="mono">
          ${errCount ? `<span class="badge badge-err">${esc(t('checks.err', { n: errCount }))}</span> ` : ''}
          ${advCount ? `<span class="badge">${esc(t('checks.advisory', { n: advCount }))}</span>` : (!errCount ? '<span class="muted-note">0</span>' : '')}
        </td>
        <td class="mono muted-note">${r.durationMs}ms</td>
        <td>
          <div class="chip-list">
            <button type="button" class="btn btn-sm btn-ghost btn-view-findings" data-repo="${esc(r.repo)}">${esc(t('checks.details'))}</button>
            ${r.kind === 'domain' ? `<button type="button" class="btn btn-sm btn-preview-plan" data-repo="${esc(r.repo)}">${esc(t('checks.previewPlan'))}</button>` : `<span class="muted-note">${esc(t('checks.systemRoot'))}</span>`}
          </div>
        </td>
      </tr>
    `;
  }).join('');

  $$('.btn-view-findings').forEach((btn) => {
    btn.addEventListener('click', () => {
      state.selectedCheckRepo = btn.dataset.repo;
      renderSelectedCheckFindings();
    });
  });
  $$('.btn-preview-plan').forEach((btn) => {
    btn.addEventListener('click', () => openPlanPreview(btn.dataset.repo));
  });

  renderSelectedCheckFindings();
}

function renderRouteDocLintCard(s) {
  const card = $('#routeDocLintCard');
  const rep = s?.routeDocLint;
  const ul = s?.unifiedLint;
  if (!card || !rep) return;
  const checked = rep.totalRoutes - rep.exemptRoutes;
  const sum = ul?.summary || { errors: 0, warnings: 0, advisories: 0, infos: 0, byCategory: {} };
  const byCat = sum.byCategory || {};
  const activeCat = state.unifiedLintCat || 'all';
  const allIssues = ul?.issues || [];
  const filteredIssues = activeCat === 'all' ? allIssues : allIssues.filter((i) => i.category === activeCat);
  const shown = filteredIssues.slice(0, 40);
  const agentCmd = 'appkit viz -root . -lint -changed -fail-on warning';

  const sevBadge = (sev) => {
    if (sev === 'error') return 'badge-err';
    if (sev === 'warning') return 'badge-warn';
    if (sev === 'advisory') return 'badge-accent';
    return '';
  };

  card.innerHTML = `
    <div class="insp-title-row">
      <div>
        <h3 class="insp-title">${esc(t('rdoc.cardTitle'))}</h3>
        <div class="muted-note" style="margin-top:2px">${esc(t('rdoc.cardSub'))}</div>
      </div>
      <div class="chip-list">
        <span class="badge ${sum.errors > 0 ? 'badge-err' : 'badge-ok'}">${esc(t('ulint.errors', { n: sum.errors }))}</span>
        <span class="badge ${sum.warnings > 0 ? 'badge-warn' : 'badge-ok'}">${esc(t('ulint.warnings', { n: sum.warnings }))}</span>
        <span class="badge badge-accent">${esc(t('ulint.advisory', { n: sum.advisories }))}</span>
        <span class="badge">${esc(t('ulint.info', { n: sum.infos }))}</span>
        <button type="button" class="btn btn-sm btn-ghost" id="btnCopyAgentLintCmd">${esc(t('ulint.copyCmd'))}</button>
      </div>
    </div>

    <div class="chip-list" style="margin: 10px 0 12px">
      <button type="button" class="badge link-chip ${activeCat === 'all' ? 'badge-accent' : ''}" data-ulint-cat="all">${esc(t('ulint.catAll'))} (${allIssues.length})</button>
      <button type="button" class="badge link-chip ${activeCat === 'permission' ? 'badge-accent' : ''}" data-ulint-cat="permission">${esc(t('ulint.catPerm', { n: byCat.permission || 0 }))}</button>
      <button type="button" class="badge link-chip ${activeCat === 'rls' ? 'badge-accent' : ''}" data-ulint-cat="rls">${esc(t('ulint.catRls', { n: byCat.rls || 0 }))}</button>
      <button type="button" class="badge link-chip ${activeCat === 'route-doc' ? 'badge-accent' : ''}" data-ulint-cat="route-doc">${esc(t('ulint.catDoc', { n: byCat['route-doc'] || 0 }))}</button>
      <span class="badge ${rep.missingRoutes === 0 ? 'badge-ok' : 'badge-warn'}" style="margin-left:auto">${esc(t('rdoc.coverage', { pct: rep.coveragePct, doc: rep.documentedRoutes, checked }))}</span>
    </div>

    <details class="lint-spec-details" style="margin-bottom: 12px" ${activeCat !== 'all' ? 'open' : ''}>
      <summary>${esc(t('ulint.previewToggle', { n: shown.length }))}</summary>
      <div style="margin-top: 8px; display: flex; flex-direction: column; gap: 6px; max-height: 360px; overflow: auto">
        ${shown.length ? shown.map((iss) => `
          <div class="finding-row">
            <div class="chip-list">
              <span class="badge ${sevBadge(iss.severity)}">${esc(iss.severity.toUpperCase())}</span>
              <span class="badge">${esc(iss.rule)}</span>
              <span class="mono" style="font-size:12px">${esc(iss.repo)}${iss.file ? `/${esc(iss.file)}${iss.line ? `:${iss.line}` : ''}` : ''}</span>
            </div>
            <div style="font-size:12.5px; margin-top:4px">${esc(iss.message)}</div>
            ${iss.fix ? `<pre class="route-stub-pre" style="margin-top:4px">${esc(iss.fix)}</pre>` : ''}
          </div>
        `).join('') : `<div class="muted-note">${esc(t('ulint.noIssues'))}</div>`}
      </div>
    </details>

    <div class="perm-grid">
      ${(rep.byRepo || []).map((rs) => `
        <div class="perm-card">
          <div class="perm-card-head">
            <span class="perm-code">${esc(rs.repo)}</span>
            <span class="badge ${rs.missing === 0 ? 'badge-ok' : 'badge-warn'}">${rs.documented}/${rs.total - rs.exempt}</span>
          </div>
          <div class="chip-list" style="margin-top:4px">
            ${rs.missing ? `<span class="badge badge-warn">${esc(t('rdoc.missingCount', { n: rs.missing }))}</span>` : `<span class="badge badge-ok">100%</span>`}
            ${rs.advisories ? `<span class="badge">${rs.advisories} untyped res</span>` : ''}
            ${rs.missing ? `<button type="button" class="badge link-chip" data-lint-jump="${esc(rs.domain || rs.repo)}">${esc(t('rdoc.viewMissing'))}</button>` : ''}
          </div>
        </div>
      `).join('')}
    </div>
  `;

  $('#btnCopyAgentLintCmd', card)?.addEventListener('click', (e) => {
    navigator.clipboard?.writeText(agentCmd);
    const b = e.currentTarget;
    b.textContent = t('ulint.copiedCmd');
    setTimeout(() => { b.textContent = t('ulint.copyCmd'); }, 1500);
  });
  $$('[data-ulint-cat]', card).forEach((btn) => {
    btn.addEventListener('click', () => {
      state.unifiedLintCat = btn.dataset.ulintCat;
      renderRouteDocLintCard(state.snap);
    });
  });
  $$('[data-lint-jump]', card).forEach((btn) => {
    btn.addEventListener('click', () => {
      tabApi.selectTabById('tab-routes');
      $('#routeDomainFilter').value = btn.dataset.lintJump;
      $('#routeDocFilter').value = 'missing';
      updateRoutesView();
    });
  });
}

function renderSelectedCheckFindings() {
  const box = $('#checkFindingsContainer');
  if (!state.checkReport || !state.selectedCheckRepo) { box.hidden = true; return; }
  const r = state.checkReport.results.find((x) => x.repo === state.selectedCheckRepo);
  if (!r) { box.hidden = true; return; }
  box.hidden = false;
  box.innerHTML = `
    <div class="insp-title-row">
      <h3 class="insp-title">${esc(t('checks.findingsTitle'))}<span class="mono">${esc(r.repo)}</span></h3>
      <button type="button" class="btn btn-sm" id="btnRecheckSingle">${esc(t('checks.recheck', { repo: r.repo }))}</button>
    </div>
    ${(r.findings || []).length ? r.findings.map((f) => `
      <div class="finding-item">
        <span class="badge ${f.severity === 'error' ? 'badge-err' : (f.severity === 'drift' ? 'badge-warn' : 'badge-accent')}">${esc(f.rule || f.severity)}</span>
        ${f.file ? `<span class="finding-loc">${esc(f.file)}${f.line ? ':' + f.line : ''}</span>` : ''}
        <span>${esc(f.message)}</span>
      </div>
    `).join('') : `<div class="muted-note">${esc(t('checks.noFindings'))}</div>`}
  `;
  $('#btnRecheckSingle').addEventListener('click', () => runChecks(r.repo));
}

async function runDoctor() {
  const btn = $('#btnRunDoctor');
  btn.disabled = true;
  btn.textContent = t('checks.runningDoctor');
  try {
    const res = await fetch('/api/doctor');
    const data = await res.json();
    $('#doctorOutputBox').hidden = false;
    $('#doctorOutputPre').textContent = data.output || '(no output)';
  } catch (err) {
    $('#doctorOutputBox').hidden = false;
    $('#doctorOutputPre').textContent = `Failed to run appkit doctor: ${err.message}`;
  } finally {
    btn.disabled = false;
    btn.textContent = t('checks.runDoctor');
  }
}

async function openPlanPreview(repoName) {
  const dialog = $('#planDialog');
  const body = $('#planDialogBody');
  state.activePlan = null;
  $('#planConfirmWrap').hidden = true;
  $('#btnApplyPlan').hidden = true;
  $('#btnApplyPlan').disabled = true;
  $('#chkConfirmApply').checked = false;

  $('#planDialogTitle').textContent = t('plan.title', { repo: repoName });
  $('#planDialogSubtitle').textContent = t('plan.loadingSub');
  $('#planApplyCmd').textContent = '';
  body.innerHTML = `<p class="muted-note">${esc(t('plan.loadingBody'))}</p>`;
  dialog.showModal();

  try {
    const res = await fetch(`/api/plan/sync?repo=${encodeURIComponent(repoName)}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-AppKit-Studio': '1' },
      body: '{}',
    });
    const plan = await res.json();
    if (plan.error) {
      $('#planDialogSubtitle').textContent = plan.command || '';
      body.innerHTML = `<div class="terminal-card"><pre>${esc(plan.error)}</pre></div>`;
      return;
    }

    state.activePlan = plan;
    const hasMutations = (plan.changes || []).some((ch) => ch.operation !== 'assert');
    if (hasMutations && plan.rawPlan && plan.planDigest) {
      $('#planConfirmWrap').hidden = false;
      $('#btnApplyPlan').hidden = false;
      $('#btnApplyPlan').disabled = true;
    }

    $('#planDialogSubtitle').textContent = `${plan.apiVersion || 'WorkspacePlan'} · ${plan.relPath}`;
    $('#planApplyCmd').textContent = plan.applyHint || '';

    const changes = plan.changes || [];
    body.innerHTML = `
      <div id="planApplyResultBox" hidden></div>
      <div class="digest-grid">
        <div class="digest-card"><div class="digest-label">${esc(t('plan.digestPlan'))}</div><div class="digest-val">${esc(plan.planDigest)}</div></div>
        <div class="digest-card"><div class="digest-label">${esc(t('plan.digestSnap'))}</div><div class="digest-val">${esc(plan.snapshotDigest)}</div></div>
        <div class="digest-card"><div class="digest-label">${esc(t('plan.digestFinal'))}</div><div class="digest-val">${esc(plan.finalDigest)}</div></div>
      </div>

      ${changes.map((ch) => {
        const opBadge = {
          assert: `<span class="badge">${esc(t('plan.opAssert'))}</span>`,
          update: `<span class="badge badge-warn">${esc(t('plan.opUpdate', { add: ch.addedLines, del: ch.removedLines }))}</span>`,
          create: `<span class="badge badge-ok">${esc(t('plan.opCreate', { add: ch.addedLines }))}</span>`,
          delete: `<span class="badge badge-err">${esc(t('plan.opDelete'))}</span>`,
        }[ch.operation] || `<span class="badge">${esc(ch.operation)}</span>`;

        const diffHtml = (ch.diffLines || []).length
          ? `<div class="diff-lines">${renderDiffRows(ch.diffLines)}</div>`
          : '';

        return `
          <div class="diff-file-card">
            <div class="diff-file-head">
              <span>${esc(ch.path)}</span>
              ${opBadge}
            </div>
            ${diffHtml}
          </div>
        `;
      }).join('')}
    `;
  } catch (err) {
    body.innerHTML = `<p class="muted-note">Failed to fetch plan preview: ${esc(err.message)}</p>`;
  }
}

async function executePlanApply() {
  const plan = state.activePlan;
  if (!plan || !plan.planDigest || !plan.rawPlan) return;
  const btn = $('#btnApplyPlan');
  const box = $('#planApplyResultBox');
  btn.disabled = true;
  btn.textContent = t('plan.applying');

  try {
    const res = await fetch('/api/plan/apply', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-AppKit-Studio': '1' },
      body: JSON.stringify({ repo: plan.repo, planDigest: plan.planDigest, rawPlan: plan.rawPlan }),
    });
    const data = await res.json();
    box.hidden = false;
    if (data.ok) {
      box.innerHTML = `<div class="audit-banner audit-ok"><span>${esc(t('plan.appliedOk', { status: data.status }))}</span></div>`;
      $('#planConfirmWrap').hidden = true;
      btn.hidden = true;
      await runChecks(plan.repo);
    } else {
      box.innerHTML = `<div class="audit-banner"><span class="badge badge-err">Apply Rejected</span><span>${esc(data.error || data.output)}</span></div>`;
      btn.disabled = false;
      btn.textContent = t('plan.applyBtn');
    }
  } catch (err) {
    box.hidden = false;
    box.innerHTML = `<div class="audit-banner"><span class="badge badge-err">Error</span><span>${esc(err.message)}</span></div>`;
    btn.disabled = false;
    btn.textContent = t('plan.applyBtn');
  }
}

/* ============================================================
   14. New Module Scaffold Preview (appkit plan new)
   ============================================================ */
function initScaffoldWizard() {
  const dialog = $('#scaffoldDialog');
  const kindSel = $('#scaffoldKind');
  const tenantWrap = $('#scaffoldTenantWrap');

  kindSel.addEventListener('change', () => {
    tenantWrap.hidden = kindSel.value !== 'domain';
  });

  $('#btnOpenScaffold').addEventListener('click', () => {
    dialog.showModal();
    if (!state.scaffoldData) runScaffoldPreview();
  });

  $('#btnRunScaffoldPreview').addEventListener('click', runScaffoldPreview);
}

async function runScaffoldPreview() {
  const btn = $('#btnRunScaffoldPreview');
  const body = $('#scaffoldPreviewBody');
  const kind = $('#scaffoldKind').value;
  const name = $('#scaffoldName').value.trim();
  const tenant = $('#scaffoldTenant').checked;

  btn.disabled = true;
  btn.textContent = t('scaffold.generating');
  body.innerHTML = `<p class="muted-note">${esc(t('scaffold.generating'))}</p>`;

  try {
    const res = await fetch('/api/plan/new', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-AppKit-Studio': '1' },
      body: JSON.stringify({ kind, name, tenant }),
    });
    const data = await res.json();
    if (data.error) {
      body.innerHTML = `<div class="terminal-card"><pre>${esc(data.error)}</pre></div>`;
      return;
    }
    state.scaffoldData = data;
    state.selectedScaffoldFile = data.files?.[0]?.path || null;
    renderScaffoldPreview();
  } catch (err) {
    body.innerHTML = `<p class="muted-note">${esc(err.message)}</p>`;
  } finally {
    btn.disabled = false;
    btn.textContent = t('scaffold.generateBtn');
  }
}

function renderScaffoldPreview() {
  const data = state.scaffoldData;
  const body = $('#scaffoldPreviewBody');
  if (!data) return;
  const files = data.files || [];
  const active = files.find((f) => f.path === state.selectedScaffoldFile) || files[0];

  body.innerHTML = `
    <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:8px;flex-wrap:wrap">
      <span class="badge badge-ok">${esc(t('scaffold.filesCount', { n: files.length }))}</span>
      <span class="mono muted-note" style="font-size:11px">planDigest: ${esc(truncate(data.planDigest, 32))}</span>
    </div>
    <div class="scaffold-layout">
      <div class="scaffold-files">
        <ul class="nav-list">
          ${files.map((f) => `
            <li>
              <button type="button" class="nav-item-btn ${active && f.path === active.path ? 'active' : ''}" data-sfile="${esc(f.path)}">
                <span class="nav-item-title" title="${esc(f.path)}">${esc(f.path)}</span>
                <span class="muted-note mono" style="font-size:10px">${f.size}B</span>
              </button>
            </li>
          `).join('')}
        </ul>
      </div>
      <div class="scaffold-code">
        <div class="terminal-head">
          <span>${esc(active ? active.path : '')}</span>
          <span class="badge">${esc(active ? active.mode : '')}</span>
        </div>
        <pre>${esc(active ? active.content : '')}</pre>
      </div>
    </div>
  `;

  $$('[data-sfile]', body).forEach((btn) => {
    btn.addEventListener('click', () => {
      state.selectedScaffoldFile = btn.dataset.sfile;
      renderScaffoldPreview();
    });
  });
}

/* ============================================================
   15. Runtime Probe & Outbox Dead-Letter Ops (Phase 3)
   ============================================================ */
function populateOutboxSchemaSelect(s) {
  const sel = $('#outboxSchemaSelect');
  if (!sel) return;
  const prev = sel.value;
  const schemas = new Set();
  (s.repos || []).forEach((r) => { if (r.domain) schemas.add(r.domain); });
  (s.externalDomains || []).forEach((e) => { if ((e.tables || []).length) schemas.add(e.name); });
  const list = [...schemas].sort();
  sel.innerHTML = list.map((sc) => `<option value="${esc(sc)}">${esc(sc)}</option>`).join('');
  if (prev && list.includes(prev)) sel.value = prev;
}

async function runRuntimeProbe() {
  const btn = $('#btnProbeRuntime');
  const baseUrl = $('#runtimeBaseUrl').value.trim();
  btn.disabled = true;
  btn.textContent = t('runtime.probing');
  try {
    const res = await fetch('/api/runtime/probe', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-AppKit-Studio': '1' },
      body: JSON.stringify({ baseUrl }),
    });
    const data = await res.json();
    state.runtimeData = data;
    state.runtimeIsDemo = false;
    renderRuntimeProbeResult(data, false);
  } catch (err) {
    $('#runtimeProbeResult').innerHTML = `<div class="audit-banner"><span>${esc(err.message)}</span></div>`;
  } finally {
    btn.disabled = false;
    btn.textContent = t('runtime.probeBtn');
  }
}

function loadMockRuntimeSnapshot() {
  const s = state.snap;
  if (!s) return;
  const target = (s.targets || [])[0];
  const inTarget = new Set(target ? target.modules : (s.repos || []).map((r) => r.domain).filter(Boolean));

  const modules = (s.repos || [])
    .filter((r) => r.kind === 'domain')
    .map((r) => ({
      name: r.domain || r.name,
      mode: inTarget.has(r.domain) ? 'local' : 'remote',
      schema: r.domain,
      routes: (r.routes || []).length,
    }));

  const bindings = (s.contracts || []).slice(0, 10).map((c) => {
    const mod = c.system || c.package.replace(/v\d+$/, '');
    return {
      type: `${c.package}.Service`,
      module: mod,
      mode: inTarget.has(mod) ? 'local' : 'remote',
    };
  });

  const demo = {
    baseUrl: 'http://127.0.0.1:8080 (demo)',
    probedAt: new Date().toISOString(),
    liveness: { url: '/healthz', ok: true, statusCode: 200, latencyMs: 2, body: '{"status":"ok"}' },
    readiness: { url: '/readyz', ok: true, statusCode: 200, latencyMs: 6, body: '{"postgres":"ok","nats":"ok","redis":"ok"}' },
    topologyFound: true,
    topology: {
      service: (s.repos || []).find((r) => r.kind === 'system')?.name || 'demo',
      target: target ? target.name : 'all',
      securityMode: 'mixed',
      frozen: true,
      modules,
      bindings,
      startStages: [
        { stage: 0, modules: modules.filter((m) => m.mode === 'local').map((m) => m.name) },
      ],
    },
  };
  state.runtimeData = demo;
  state.runtimeIsDemo = true;
  renderRuntimeProbeResult(demo, true);
}

function renderRuntimeProbeResult(data, isDemo) {
  const box = $('#runtimeProbeResult');
  if (data.error) {
    box.innerHTML = `<div class="audit-banner"><span class="badge badge-err">Refused</span><span>${esc(data.error)}</span></div>`;
    return;
  }

  const snippet = `// Optional read-only handler mounted ONLY on internal probe listener:\nmux.HandleFunc("GET /_appkit/topology.json", func(w http.ResponseWriter, r *http.Request) {\n    _ = json.NewEncoder(w).Encode(reg.Snapshot()) // structural metadata only; zero secrets\n})`;

  const topo = data.topology;
  box.innerHTML = `
    ${isDemo ? `<div class="audit-banner audit-ok"><span>${esc(t('runtime.demoBanner'))}</span></div>` : ''}
    <div class="probe-status-row">
      <div class="probe-box">
        <div class="probe-box-head">
          <span>${esc(t('runtime.liveness'))}</span>
          <span class="badge ${data.liveness.ok ? 'badge-ok' : 'badge-err'}">${esc(data.liveness.ok ? `${t('runtime.up')} ${data.liveness.statusCode}` : t('runtime.down'))}</span>
        </div>
        <span class="mono muted-note" style="font-size:11px">${data.liveness.latencyMs}ms · ${esc(truncate(data.liveness.error || data.liveness.body || '—', 60))}</span>
      </div>
      <div class="probe-box">
        <div class="probe-box-head">
          <span>${esc(t('runtime.readiness'))}</span>
          <span class="badge ${data.readiness.ok ? 'badge-ok' : 'badge-err'}">${esc(data.readiness.ok ? `${t('runtime.up')} ${data.readiness.statusCode}` : t('runtime.down'))}</span>
        </div>
        <span class="mono muted-note" style="font-size:11px">${data.readiness.latencyMs}ms · ${esc(truncate(data.readiness.error || data.readiness.body || '—', 60))}</span>
      </div>
      <div class="probe-box">
        <div class="probe-box-head">
          <span>${esc(t('runtime.topology'))}</span>
          <span class="badge ${data.topologyFound ? 'badge-ok' : 'badge-warn'}">${esc(data.topologyFound ? `target=${topo.target}` : t('runtime.notExposed'))}</span>
        </div>
        <span class="mono muted-note" style="font-size:11px">${data.topologyFound ? `security=${topo.securityMode} · frozen=${topo.frozen}` : '/_appkit/topology.json'}</span>
      </div>
    </div>

    ${topo ? `
      <div class="insp-section">
        <h4>${esc(t('runtime.bindingsTitle'))} (${(topo.bindings || []).length})</h4>
        <ul class="mini-list">
          ${(topo.bindings || []).map((b) => `
            <li>
              <span>${esc(b.type)} <span class="muted-note">(${esc(b.module)})</span></span>
              <span class="badge ${b.mode === 'local' ? 'badge-ok' : 'badge-violet'}">${esc(b.mode.toUpperCase())}</span>
            </li>
          `).join('')}
        </ul>
      </div>

      <div class="insp-section">
        <h4>${esc(t('runtime.stagesTitle'))}</h4>
        <div class="stage-timeline">
          ${(topo.startStages || []).map((st) => `
            <div class="stage-row">
              <span class="stage-num">Stage ${st.stage}</span>
              <div class="chip-list">${(st.modules || []).map((m) => `<span class="badge">${esc(m)}</span>`).join('')}</div>
            </div>
          `).join('')}
        </div>
      </div>
    ` : ''}

    <details class="route-domain-group">
      <summary class="route-domain-summary">
        <span class="route-domain-title">▸ ${esc(t('runtime.snippetTitle'))}</span>
      </summary>
      <div class="terminal-card" style="border:0;border-radius:0"><pre>${esc(snippet)}</pre></div>
    </details>
  `;
}

async function runOutboxQuery() {
  const btn = $('#btnOutboxList');
  const schema = $('#outboxSchemaSelect').value;
  const dsn = $('#outboxDsnInput').value;
  btn.disabled = true;
  btn.textContent = t('outbox.querying');

  try {
    const res = await fetch('/api/outbox/list', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-AppKit-Studio': '1' },
      body: JSON.stringify({ schema, dsn, limit: 50 }),
    });
    const data = await res.json();
    state.outboxData = data;
    renderOutboxResult(data);
  } catch (err) {
    $('#outboxResultBox').innerHTML = `<div class="audit-banner"><span>${esc(err.message)}</span></div>`;
  } finally {
    btn.disabled = false;
    btn.textContent = t('outbox.listBtn');
  }
}

function renderOutboxResult(data) {
  const box = $('#outboxResultBox');
  if (!data.ok) {
    box.innerHTML = `<div class="terminal-card"><div class="terminal-head"><span>appkit outbox -schema ${esc(data.schema)} (exit ${data.exitCode})</span></div><pre>${esc(data.error || data.raw)}</pre></div>`;
    return;
  }
  const items = data.items || [];
  if (!items.length) {
    box.innerHTML = `<div class="audit-banner audit-ok"><span>${esc(t('outbox.noneFound', { schema: data.schema }))}</span></div>`;
    return;
  }

  box.innerHTML = `
    <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap">
      <span class="badge badge-warn">${items.length} dead letters</span>
      <div class="chip-list">
        <button type="button" class="btn btn-sm" id="btnReplaySelected" disabled>${esc(t('outbox.replaySelected', { n: 0 }))}</button>
        <button type="button" class="btn btn-sm btn-ghost" id="btnReplayAll">${esc(t('outbox.replayAll'))}</button>
      </div>
    </div>
    ${items.map((it) => `
      <label class="outbox-item">
        <input type="checkbox" class="outbox-chk" value="${esc(it.id)}">
        <div class="outbox-item-main">
          <div><strong>${esc(it.id)}</strong> · <span class="badge badge-cyan">${esc(it.topic || 'event')}</span> ${it.attempts ? `<span class="badge">${esc(it.attempts)}</span>` : ''}</div>
          <div class="muted-note">${esc(it.lastError || it.rawLine)}</div>
        </div>
      </label>
    `).join('')}
  `;

  const updateBtn = () => {
    const selected = $$('.outbox-chk:checked', box).map((c) => c.value);
    const rbtn = $('#btnReplaySelected', box);
    rbtn.disabled = selected.length === 0;
    rbtn.textContent = t('outbox.replaySelected', { n: selected.length });
  };
  $$('.outbox-chk', box).forEach((c) => c.addEventListener('change', updateBtn));

  $('#btnReplaySelected', box)?.addEventListener('click', () => {
    const ids = $$('.outbox-chk:checked', box).map((c) => c.value);
    if (ids.length && window.confirm(t('outbox.confirmReplay', { schema: data.schema }))) {
      executeOutboxReplay(data.schema, ids, false);
    }
  });
  $('#btnReplayAll', box)?.addEventListener('click', () => {
    if (window.confirm(t('outbox.confirmReplay', { schema: data.schema }))) {
      executeOutboxReplay(data.schema, [], true);
    }
  });
}

async function executeOutboxReplay(schema, ids, all) {
  const dsn = $('#outboxDsnInput').value;
  try {
    const res = await fetch('/api/outbox/replay', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-AppKit-Studio': '1' },
      body: JSON.stringify({ schema, dsn, ids, all }),
    });
    const data = await res.json();
    if (data.ok) {
      await runOutboxQuery();
    } else {
      $('#outboxResultBox').insertAdjacentHTML('afterbegin', `<div class="audit-banner"><span class="badge badge-err">Replay Failed</span><span>${esc(data.error || data.output)}</span></div>`);
    }
  } catch (err) {
    $('#outboxResultBox').insertAdjacentHTML('afterbegin', `<div class="audit-banner"><span>${esc(err.message)}</span></div>`);
  }
}

function groupBy(list, fn) {
  const map = new Map();
  for (const item of list) {
    const k = fn(item);
    if (!map.has(k)) map.set(k, []);
    map.get(k).push(item);
  }
  return map;
}

/* ============================================================
   Boot
   ============================================================ */
initI18n(() => {
  if (state.snap) renderAll(false);
});
initThemeToggle();
const tabApi = initTabs();
initDialogs();
initQuickSearch();
initTopologyInteractions();
initScaffoldWizard();

$('#btnProbeRuntime').addEventListener('click', runRuntimeProbe);
$('#btnLoadMockRuntime').addEventListener('click', loadMockRuntimeSnapshot);
$('#btnOutboxList').addEventListener('click', runOutboxQuery);

$('#btnRescan').addEventListener('click', () => loadWorkspace(true));
$('#routeSearch').addEventListener('input', updateRoutesView);
$('#routeDomainFilter').addEventListener('change', updateRoutesView);
$('#routeSurfaceFilter')?.addEventListener('change', updateRoutesView);
$('#routeSecurityFilter').addEventListener('change', updateRoutesView);
$('#routeDocFilter').addEventListener('change', updateRoutesView);
$$('#routeViewSwitch .seg-btn').forEach((btn) => {
  btn.addEventListener('click', () => {
    state.routeViewMode = btn.dataset.view;
    $$('#routeViewSwitch .seg-btn').forEach((b) => b.setAttribute('aria-pressed', String(b === btn)));
    updateRoutesView();
  });
});

$('#contractSearch').addEventListener('input', () => state.snap && renderContractsPanel(state.snap));
$$('#contractKindFilter .seg-btn').forEach((btn) => {
  btn.addEventListener('click', () => {
    state.contractKindFilter = btn.dataset.kind;
    $$('#contractKindFilter .seg-btn').forEach((b) => b.setAttribute('aria-pressed', String(b === btn)));
    renderContractsPanel(state.snap);
  });
});

$('#schemaSearch').addEventListener('input', () => state.snap && renderSchemaPanel(state.snap));
$$('#schemaScopeFilter .seg-btn').forEach((btn) => {
  btn.addEventListener('click', () => {
    state.schemaScope = btn.dataset.scope;
    $$('#schemaScopeFilter .seg-btn').forEach((b) => b.setAttribute('aria-pressed', String(b === btn)));
    renderSchemaPanel(state.snap);
  });
});

$('#btnRunAllChecks').addEventListener('click', () => runChecks(''));
$('#btnRunDoctor').addEventListener('click', runDoctor);
$('#btnCloseDoctor').addEventListener('click', () => { $('#doctorOutputBox').hidden = true; });

window.addEventListener('resize', () => {
  if (!$('#panel-topology').hidden) fitTopology();
});

loadWorkspace(false);
