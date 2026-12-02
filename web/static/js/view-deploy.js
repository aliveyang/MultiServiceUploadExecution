'use strict';

function openDeployConfirmDrawer(opts) {
  const cfg = state.config;
  if (!cfg) return;
  const envObj = state.envs.find(e => e.id === state.activeEnv) || { name: state.activeEnv, level: 'test' };
  const servers = cfg.servers || [];
  const tasks = cfg.tasks || [];

  let stages = [];
  if (opts && opts.preset) {
    stages = (opts.preset.stages || []).map(st => st.taskIds || []).filter(arr => arr.length > 0);
  } else {
    const ids = (opts && opts.taskIds && opts.taskIds.length) ? opts.taskIds : tasks.map(t => t.id);
    if (ids.length) stages = [ids];
  }

  const targetTaskIds = [...new Set(stages.flat())];
  const targetTasks = targetTaskIds.map(id => tasks.find(t => t.id === id)).filter(Boolean);
  if (!targetTasks.length) {
    toast('未选中任何可发布的任务');
    return;
  }

  // 临时微调状态（不影响原始任务配置）
  const overrides = {};
  targetTasks.forEach(t => {
    overrides[t.id] = {
      serverIds: (t.serverIds || []).slice(),
      skipStepIds: []
    };
  });

  const prodWarn = envObj.level === 'prod'
    ? `<div class="prod-alert">注意：你正在向【生产环境】发布，请再次核对目标服务器与命令后再点击开始发布。</div>`
    : '';

  const taskBlocks = targetTasks.map(t => {
    const srvChips = (t.serverIds || []).map(sid => {
      const s = servers.find(x => x.id === sid);
      if (!s) return '';
      return `<label class="preset-chip is-active" style="height:26px;font-size:12px">
        <input type="checkbox" class="cf-srv-chk" data-tid="${esc(t.id)}" value="${esc(s.id)}" checked hidden>
        ${esc(s.name)} (${esc(s.host)})
      </label>`;
    }).join('');

    const stepRows = (t.steps || []).filter(st => st.enabled !== false).map(st => `
      <label style="display:flex;align-items:center;justify-content:space-between;padding:5px 8px;border-radius:6px;background:var(--surface-2);font-size:12.5px;cursor:pointer">
        <span><span class="badge" style="margin-right:6px">${esc((STEP_META[st.type] || {}).label || st.type)}</span>${esc(st.name)}</span>
        <input type="checkbox" class="cf-step-chk" data-tid="${esc(t.id)}" value="${esc(st.id)}" checked>
      </label>`).join('');

    return `
      <div class="card" style="padding:14px;display:flex;flex-direction:column;gap:10px">
        <div style="display:flex;align-items:center;justify-content:space-between">
          <strong>${esc(t.name)}</strong>
          <span class="field-hint">${esc(CATEGORY_LABEL[t.category] || '任务')}</span>
        </div>
        <div class="field">
          <label>本次发布服务器（点击可临时取消）</label>
          <div style="display:flex;gap:6px;flex-wrap:wrap">
            ${srvChips || '<span class="badge badge-warn">未绑定服务器（仅跑本机命令）</span>'}
          </div>
        </div>
        <div class="field">
          <label>本次执行步骤（取消勾选仅本次跳过，不改动原配置）</label>
          <div style="display:flex;flex-direction:column;gap:4px">${stepRows || '<span class="field-hint">无启用步骤</span>'}</div>
        </div>
      </div>`;
  }).join('');

  openDrawer(
    `确认发布到：${envObj.name}`,
    `共 ${targetTasks.length} 个任务 · 支持本次临时跳过打包或取消单台服务器`,
    `${prodWarn}${taskBlocks}`,
    `<button class="btn" id="cfCancelBtn">取消</button>
     <button class="btn ${envObj.level === 'prod' ? 'btn-danger' : 'btn-primary'}" id="cfStartBtn">${IC.play} 开始发布</button>`
  );

  const body = document.getElementById('drawerBody');
  body.querySelectorAll('.cf-srv-chk').forEach(chk => {
    chk.onchange = () => {
      const tid = chk.dataset.tid;
      overrides[tid].serverIds = [...body.querySelectorAll(`.cf-srv-chk[data-tid="${CSS.escape(tid)}"]:checked`)].map(c => c.value);
      chk.parentElement.classList.toggle('is-active', chk.checked);
    };
  });
  body.querySelectorAll('.cf-step-chk').forEach(chk => {
    chk.onchange = () => {
      const tid = chk.dataset.tid;
      overrides[tid].skipStepIds = [...body.querySelectorAll(`.cf-step-chk[data-tid="${CSS.escape(tid)}"]:not(:checked)`)].map(c => c.value);
    };
  });

  document.getElementById('cfCancelBtn').onclick = closeDrawer;
  document.getElementById('cfStartBtn').onclick = async () => {
    // 若存在未落盘的防抖保存，先立即提交一次，保证后端读到最新配置
    if (state.saveStatus === 'saving') {
      await scheduleAutoSave(true);
    }
    const startBtn = document.getElementById('cfStartBtn');
    startBtn.disabled = true;
    try {
      ensureSSE();
      state.viewingHistory = false;
      state.run = null;
      state.runLogs = {};
      state.runProgress = {};
      state.selectedNodeKey = '__all__';
      state.selectedStepId = '';
      await API.deploy({
        env: state.activeEnv,
        stages,
        overrides
      });
      closeDrawer();
      navigate('execution');
    } catch (e) {
      startBtn.disabled = false;
      if (e.status === 409) {
        closeDrawer();
        toast('已有发布正在进行，已切换到监控页');
        navigate('execution');
      } else {
        toast('无法开始发布：' + e.message, 'err');
      }
    }
  };
}

/* ------------------------------------------------------------
   专注执行监控页（左侧任务→服务器→步骤树 + 右侧隔离深色终端）
   ------------------------------------------------------------ */
function renderExecutionView(root) {
  const run = state.run;
  if (!run) {
    root.innerHTML = `
      <div class="page">
        <div class="card" style="padding:36px;text-align:center;display:flex;flex-direction:column;gap:12px;align-items:center">
          <div style="font-size:16px;font-weight:600">当前暂无执行中的发布任务</div>
          <div class="field-hint">返回发布台勾选任务并发起发布后，可在此实时查看进度树与隔离日志。</div>
          <button class="btn btn-primary" id="execBackEmpty">返回发布台</button>
        </div>
      </div>`;
    document.getElementById('execBackEmpty').onclick = () => navigate('tasks');
    return;
  }

  const running = run.status === 'running';
  const statusBadge = run.status === 'running'
    ? `<span class="badge badge-primary"><span class="dot dot-run"></span>发布进行中</span>`
    : run.status === 'success'
      ? `<span class="badge badge-ok"><span class="dot dot-ok"></span>全部成功</span>`
      : run.status === 'canceled'
        ? `<span class="badge badge-warn"><span class="dot dot-warn"></span>已中止</span>`
        : `<span class="badge badge-danger"><span class="dot dot-danger"></span>存在失败节点</span>`;

  const retryBtn = (!running && run.failedNodes > 0)
    ? `<button class="btn btn-danger" id="execRetryFailedBtn">仅重试失败节点（${run.failedNodes}）</button>`
    : '';
  const cancelBtn = running
    ? `<button class="btn btn-danger" id="execCancelBtn">中止发布</button>`
    : `<button class="btn" id="execBackBtn">返回发布台</button>`;

  const nodes = run.nodes || [];
  const treeHTML = `
    <div class="tree-node${state.selectedNodeKey === '__all__' ? ' is-selected' : ''}" data-pick-node="__all__" style="cursor:pointer">
      <div class="tree-node-hd">
        <span>全部节点汇总流</span>
        <span class="badge" style="margin-left:auto">${run.successNodes}/${run.totalNodes}</span>
      </div>
    </div>
    ${nodes.map(n => renderTreeNode(n)).join('')}`;

  const logs = collectVisibleLogs();
  const termTitle = describeLogScope(run);

  root.innerHTML = `
    <div class="page page-wide">
      <div class="page-head">
        <div>
          <div style="display:flex;align-items:center;gap:10px">
            <h1 class="page-title">发布批次 #${esc(run.id)}</h1>
            ${statusBadge}
          </div>
          <div class="page-sub">环境：${esc(run.envName || run.envId)} · 已完成 ${run.successNodes + run.failedNodes}/${run.totalNodes} 个节点${run.durationMs ? ' · 总耗时 ' + fmtMs(run.durationMs) : ''}</div>
        </div>
        <div class="page-actions">${retryBtn}${cancelBtn}</div>
      </div>

      <div class="exec-layout">
        <div class="exec-tree" id="execTree">${treeHTML}</div>
        <div class="term-panel">
          <div class="term-hd">
            <span>${esc(termTitle)}</span>
            <div style="display:flex;gap:8px;align-items:center">
              <span class="mono" style="color:${state.esConnected ? '#4ade80' : '#94a3b8'}">${state.esConnected ? '实时连接中' : '已断开'}</span>
              <button class="btn btn-sm" id="copyLogBtn" style="background:rgba(255,255,255,0.08);border-color:var(--term-border);color:#fff">复制日志</button>
            </div>
          </div>
          <div class="term-bd" id="execTermBody">
            ${logs.map(l => `<div class="log-line">
              <span class="log-ts">${esc(l.time || '')}</span>
              <span class="log-lv-${esc(l.level || 'info')}">${esc(l.text)}</span>
            </div>`).join('') || '<div class="muted">等待输出日志…</div>'}
          </div>
        </div>
      </div>
    </div>`;

  const termEl = document.getElementById('execTermBody');
  if (termEl) termEl.scrollTop = termEl.scrollHeight;

  const backBtn = document.getElementById('execBackBtn');
  if (backBtn) backBtn.onclick = () => navigate('tasks');
  const canBtn = document.getElementById('execCancelBtn');
  if (canBtn) canBtn.onclick = async () => {
    try { await API.cancelDeploy(); toast('已发送中止指令'); } catch (e) { toast(e.message, 'err'); }
  };
  const retryEl = document.getElementById('execRetryFailedBtn');
  if (retryEl) retryEl.onclick = async () => {
    try {
      ensureSSE();
      state.viewingHistory = false;
      state.run = null; state.runLogs = {}; state.runProgress = {};
      state.selectedNodeKey = '__all__'; state.selectedStepId = '';
      await API.retryDeploy({ env: run.envId || state.activeEnv, runId: run.id });
      renderCurrentView();
    } catch (e) { toast('重试失败：' + e.message, 'err'); }
  };

  document.getElementById('copyLogBtn').onclick = () => {
    const txt = logs.map(l => `[${l.time || ''}] ${l.text}`).join('\n');
    navigator.clipboard.writeText(txt).then(() => toast('已复制当前视图日志', 'ok')).catch(() => toast('复制失败', 'err'));
  };

  root.querySelectorAll('[data-pick-node]').forEach(el => {
    el.onclick = () => {
      state.selectedNodeKey = el.dataset.pickNode;
      state.selectedStepId = '';
      renderCurrentView();
    };
  });
  root.querySelectorAll('[data-step-node]').forEach(el => {
    el.onclick = e => {
      e.stopPropagation();
      state.selectedNodeKey = el.dataset.stepNode;
      state.selectedStepId = el.dataset.stepId;
      renderCurrentView();
    };
  });
}

function renderTreeNode(n) {
  const dotCls = n.status === 'ok' ? 'dot-ok' : n.status === 'running' ? 'dot-run' : n.status === 'failed' ? 'dot-danger' : n.status === 'canceled' ? 'dot-warn' : '';
  const selectedNode = state.selectedNodeKey === n.nodeKey && !state.selectedStepId;
  const targetName = n.isLocalOnce ? '本机控制端' : (n.serverName || n.serverHost);

  const stepsHTML = (n.steps || []).map(st => {
    const sDot = st.status === 'ok' ? 'dot-ok' : st.status === 'running' ? 'dot-run' : st.status === 'failed' ? 'dot-danger' : '';
    const sel = state.selectedNodeKey === n.nodeKey && state.selectedStepId === st.stepId;
    const prog = state.runProgress[n.nodeKey + ':' + st.stepId];
    let progHTML = '';
    if (st.type === 'upload' && prog && (st.status === 'running' || prog.percent > 0)) {
      const pct = Math.round(prog.percent || 0);
      progHTML = `
        <div class="prog-track"><div class="prog-fill" style="width:${pct}%"></div></div>
        <div class="prog-meta">${pct}% · ${fmtBytes(prog.transferred)} / ${fmtBytes(prog.total)} · ${fmtBytes(prog.speedBps)}/s</div>`;
    }
    return `
      <div class="tree-step${sel ? ' is-selected' : ''}" data-step-node="${esc(n.nodeKey)}" data-step-id="${esc(st.stepId)}">
        <div class="tree-step-row">
          <span class="dot ${sDot}"></span>
          <span style="flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(st.name)}</span>
          ${st.durationMs ? `<span class="muted mono" style="font-size:11px">${fmtMs(st.durationMs)}</span>` : ''}
        </div>
        ${progHTML}
      </div>`;
  }).join('');

  return `
    <div class="tree-node${selectedNode ? ' is-selected' : ''}">
      <div class="tree-node-hd" data-pick-node="${esc(n.nodeKey)}">
        <span class="dot ${dotCls}"></span>
        <span style="flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(n.taskName)} · ${esc(targetName)}</span>
        ${n.durationMs ? `<span class="muted mono" style="font-size:11px;font-weight:400">${fmtMs(n.durationMs)}</span>` : ''}
      </div>
      <div class="tree-steps">${stepsHTML}</div>
    </div>`;
}

function collectVisibleLogs() {
  if (state.selectedNodeKey === '__all__') {
    const all = [];
    for (const k of Object.keys(state.runLogs)) {
      for (const line of state.runLogs[k]) {
        all.push({ time: line.time, level: line.level, text: `[${k}] ${line.text}` });
      }
    }
    return all;
  }
  const list = state.runLogs[state.selectedNodeKey] || [];
  if (!state.selectedStepId) return list;
  return list.filter(l => l.stepId === state.selectedStepId);
}

function describeLogScope(run) {
  if (state.selectedNodeKey === '__all__') return '日志输出 · 全部节点汇总流';
  const n = (run.nodes || []).find(x => x.nodeKey === state.selectedNodeKey);
  if (!n) return '日志输出';
  const base = `${n.taskName} @ ${n.isLocalOnce ? '本机控制端' : n.serverName}`;
  if (!state.selectedStepId) return `日志输出 · ${base}`;
  const st = (n.steps || []).find(s => s.stepId === state.selectedStepId);
  return `日志输出 · ${base} › ${st ? st.name : state.selectedStepId}`;
}

/* ------------------------------------------------------------
   SSE 实时通道接入与状态节流刷新
   ------------------------------------------------------------ */
let execRenderQueued = false;
function queueExecRender() {
  if (execRenderQueued) return;
  execRenderQueued = true;
  setTimeout(() => {
    execRenderQueued = false;
    if (currentPage === 'execution') renderCurrentView();
  }, 120);
}

function safeJSON(s) {
  try { return JSON.parse(s); } catch (_) { return null; }
}

function ensureSSE() {
  if (state.es) return;
  const es = new EventSource('/api/deploy/events');
  state.es = es;
  es.onopen = () => { state.esConnected = true; if (currentPage === 'execution') queueExecRender(); };
  es.onerror = () => { state.esConnected = false; if (currentPage === 'execution') queueExecRender(); };

  es.addEventListener('run_started', ev => {
    const rec = safeJSON(ev.data);
    if (!rec) return;
    if (state.viewingHistory) return;
    state.run = rec;
    state.runLogs = {};
    state.runProgress = {};
    queueExecRender();
  });

  es.addEventListener('node_started', ev => {
    const p = safeJSON(ev.data);
    if (!p || !state.run || state.viewingHistory) return;
    const n = (state.run.nodes || []).find(x => x.nodeKey === p.nodeKey);
    if (n) n.status = 'running';
    queueExecRender();
  });

  es.addEventListener('step_started', ev => {
    const p = safeJSON(ev.data);
    if (!p || !state.run || state.viewingHistory) return;
    const n = (state.run.nodes || []).find(x => x.nodeKey === p.nodeKey);
    if (n) {
      const st = (n.steps || []).find(s => s.stepId === p.stepId);
      if (st) st.status = 'running';
    }
    queueExecRender();
  });

  es.addEventListener('step_progress', ev => {
    const p = safeJSON(ev.data);
    if (!p || state.viewingHistory) return;
    state.runProgress[p.nodeKey + ':' + p.stepId] = p;
    queueExecRender();
  });

  es.addEventListener('step_log', ev => {
    const p = safeJSON(ev.data);
    if (!p || state.viewingHistory) return;
    const list = state.runLogs[p.nodeKey] || (state.runLogs[p.nodeKey] = []);
    list.push(p);
    if (list.length > 2000) list.shift();
    queueExecRender();
  });

  es.addEventListener('step_finished', ev => {
    const p = safeJSON(ev.data);
    if (!p || !state.run || state.viewingHistory) return;
    const n = (state.run.nodes || []).find(x => x.nodeKey === p.nodeKey);
    if (n) {
      const st = (n.steps || []).find(s => s.stepId === p.stepId);
      if (st) { st.status = p.status; st.durationMs = p.durationMs; st.error = p.error; }
    }
    queueExecRender();
  });

  es.addEventListener('node_finished', ev => {
    const p = safeJSON(ev.data);
    if (!p || !state.run || state.viewingHistory) return;
    const n = (state.run.nodes || []).find(x => x.nodeKey === p.nodeKey);
    if (n) {
      n.status = p.status; n.durationMs = p.durationMs; n.failedStepId = p.failedStepId; n.error = p.error;
    }
    state.run.successNodes = (state.run.nodes || []).filter(x => x.status === 'ok').length;
    state.run.failedNodes = (state.run.nodes || []).filter(x => x.status === 'failed').length;
    queueExecRender();
  });

  es.addEventListener('run_finished', ev => {
    const rec = safeJSON(ev.data);
    if (!rec || state.viewingHistory) return;
    state.run = rec;
    toast(rec.status === 'success' ? '发布全部成功完成' : rec.status === 'canceled' ? '发布已中止' : '发布结束，存在失败节点', rec.status === 'success' ? 'ok' : 'err');
    queueExecRender();
  });
}
