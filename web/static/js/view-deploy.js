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
  const taskWave = {};
  const canCustomWave = !(opts && opts.preset) && targetTasks.length > 1;
  targetTasks.forEach(t => {
    overrides[t.id] = {
      serverIds: (t.serverIds || []).slice(),
      skipStepIds: []
    };
    taskWave[t.id] = 1;
  });

  const isProd = envObj.level === 'prod';
  const prodWarn = isProd
    ? `<div class="prod-alert">
         <div>注意：你正在向【生产环境】发布，请核对目标服务器与命令。</div>
         <div style="margin-top:8px;display:flex;align-items:center;gap:8px;flex-wrap:wrap">
           <span style="font-size:12px">确认口令：请输入 <code class="mono">${esc(envObj.name)}</code> 或 <code class="mono">${esc(envObj.id)}</code></span>
           <input class="input mono" id="cfProdConfirmInput" style="height:28px;width:190px;background:var(--surface)" placeholder="输入环境名确认">
         </div>
       </div>`
    : '';

  const buildStagesPayload = () => {
    if (!canCustomWave) return stages;
    const buckets = new Map();
    targetTasks.forEach(t => {
      const w = taskWave[t.id] || 1;
      if (!buckets.has(w)) buckets.set(w, []);
      buckets.get(w).push(t.id);
    });
    return [...buckets.keys()].sort((a, b) => a - b).map(k => buckets.get(k));
  };

  const metaBox = `
    <div class="card" style="padding:12px 14px;display:flex;flex-direction:column;gap:10px">
      <div class="grid-2">
        <div class="field">
          <label>发布备注 / 版本说明（可选，归档至历史记录）</label>
          <input class="input" id="cfNote" placeholder="例如 v2.4.0 订单导出性能优化">
        </div>
        <div class="field">
          <label>本次多机策略</label>
          <select class="select" id="cfStrategy">
            <option value="">按各任务自身配置</option>
            <option value="parallel">全部并行发布</option>
            <option value="rolling">逐台滚动（前一台失败即熔断）</option>
            <option value="canary">金丝雀（先发第 1 台，人工确认后继续）</option>
          </select>
        </div>
      </div>
      <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap">
        <span class="field-hint">发布前建议先运行预检，验证 SSH 连通、磁盘余量与变量渲染结果</span>
        <button type="button" class="btn btn-sm" id="cfPreflightBtn">运行发布前预检</button>
      </div>
      <div id="cfPreflightArea" hidden></div>
    </div>`;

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

    const maxWave = Math.max(3, Math.min(targetTasks.length, 10));
    const waveOptions = Array.from({ length: maxWave }, (_, idx) => `<option value="${idx + 1}"${idx === 0 ? ' selected' : ''}>第 ${idx + 1} 批</option>`).join('');
    const waveSelect = canCustomWave
      ? `<select class="select cf-wave-sel" data-tid="${esc(t.id)}" style="height:26px;width:96px;font-size:12px">${waveOptions}</select>`
      : '';

    return `
      <div class="card" style="padding:14px;display:flex;flex-direction:column;gap:10px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:8px">
          <strong>${esc(t.name)}</strong>
          <div style="display:flex;align-items:center;gap:8px">
            ${waveSelect}
            <span class="field-hint">${esc(CATEGORY_LABEL[t.category] || '任务')}</span>
          </div>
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
    `共 ${targetTasks.length} 个任务 · 支持本次临时调整波次、跳过步骤与发布前预检`,
    `${prodWarn}${metaBox}${taskBlocks}`,
    `<button class="btn" id="cfCancelBtn">取消</button>
     <button class="btn ${isProd ? 'btn-danger' : 'btn-primary'}" id="cfStartBtn" ${isProd ? 'disabled' : ''}>${IC.play} 开始发布</button>`
  );

  const body = document.getElementById('drawerBody');
  const startBtn = document.getElementById('cfStartBtn');
  if (isProd) {
    const confirmInp = document.getElementById('cfProdConfirmInput');
    if (confirmInp) {
      confirmInp.oninput = () => {
        const val = confirmInp.value.trim();
        startBtn.disabled = !(val === envObj.id || val === envObj.name);
      };
    }
  }
  body.querySelectorAll('.cf-wave-sel').forEach(sel => {
    sel.onchange = () => { taskWave[sel.dataset.tid] = parseInt(sel.value, 10) || 1; };
  });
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

  const pfBtn = document.getElementById('cfPreflightBtn');
  if (pfBtn) {
    pfBtn.onclick = async () => {
      await flushAutoSave();
      const area = document.getElementById('cfPreflightArea');
      pfBtn.disabled = true;
      pfBtn.textContent = '正在预检…';
      area.hidden = false;
      area.innerHTML = `<div class="field-hint">正在检测本地产物、服务器 SSH 连通性与目标目录权限…</div>`;
      try {
        const res = await API.preflightDeploy({
          env: state.activeEnv,
          stages: buildStagesPayload(),
          overrides,
          strategy: document.getElementById('cfStrategy').value
        });
        const rpt = res && res.report;
        if (!rpt) return;
        const statusCls = st => st === 'error' ? 'badge-danger' : st === 'warn' ? 'badge-warn' : 'badge-ok';
        const statusTxt = st => st === 'error' ? '阻断' : st === 'warn' ? '提示' : '通过';
        const itemsHTML = (rpt.items || []).map(it => `
          <div class="preflight-item">
            <span class="badge ${statusCls(it.status)}">${statusTxt(it.status)}</span>
            <div>
              <strong>${esc(it.target)}</strong>：${esc(it.message)}
              ${it.detail ? `<div class="field-hint mono">${esc(it.detail)}</div>` : ''}
            </div>
          </div>`).join('');
        const previewsHTML = (rpt.previews || []).length
          ? `<details class="step-adv">
               <summary>查看变量展开后的真实指令预览（${rpt.previews.length} 步）</summary>
               <div style="margin-top:6px;display:flex;flex-direction:column;gap:4px">
                 ${rpt.previews.map(pv => `<div class="field-hint mono" style="font-size:11.5px">[${esc(pv.taskName)}@${esc(pv.serverName)}] ${esc(pv.stepName)}: ${esc(pv.summary)}</div>`).join('')}
               </div>
             </details>`
          : '';
        area.innerHTML = `<div class="preflight-box">${itemsHTML}${previewsHTML}</div>`;
      } catch (e) {
        area.innerHTML = `<div class="prod-alert">预检失败：${esc(e.message)}</div>`;
      } finally {
        pfBtn.disabled = false;
        pfBtn.textContent = '重新预检';
      }
    };
  }

  document.getElementById('cfCancelBtn').onclick = closeDrawer;
  startBtn.onclick = async () => {
    await flushAutoSave();
    if ('Notification' in window && Notification.permission === 'default' && (!state.settings || state.settings.desktopNotify !== false)) {
      try { Notification.requestPermission(); } catch (_) {}
    }
    startBtn.disabled = true;
    try {
      ensureSSE();
      state.viewingHistory = false;
      state.run = null;
      state.runLogs = {};
      state.runProgress = {};
      state.runTruncated = {};
      state.selectedNodeKey = '__all__';
      state.selectedStepId = '';
      resetExecRenderState();
      const confirmEl = document.getElementById('cfProdConfirmInput');
      await API.deploy({
        env: state.activeEnv,
        stages: buildStagesPayload(),
        overrides,
        note: (document.getElementById('cfNote').value || '').trim(),
        strategy: document.getElementById('cfStrategy').value,
        prodConfirm: confirmEl ? confirmEl.value.trim() : ''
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
   专注执行监控页（增量 DOM 修补 + 过滤检索 + 跟随滚动）
   ------------------------------------------------------------ */
let execViewKey = '';
let renderedLogSeq = 0;
let execAutoScroll = true;
let lastExecBtnSig = '';

function resetExecRenderState() {
  execViewKey = '';
  renderedLogSeq = 0;
  execAutoScroll = true;
  lastExecBtnSig = '';
}

function logMatchesFilter(line) {
  if (!line) return false;
  if (state.logFilter === 'error' && line.level !== 'error') {
    return false;
  }
  const q = (state.logQuery || '').trim().toLowerCase();
  if (q) {
    const txt = (line.text || '').toLowerCase();
    const nk = (line.nodeKey || '').toLowerCase();
    if (!txt.includes(q) && !nk.includes(q)) return false;
  }
  return true;
}

function formatLogLineDOM(l) {
  const row = document.createElement('div');
  row.className = 'log-line';
  const ts = document.createElement('span');
  ts.className = 'log-ts num';
  ts.textContent = l.time || '';
  const msg = document.createElement('span');
  msg.className = 'log-lv-' + (l.level || 'info');
  msg.textContent = l.text || '';
  row.appendChild(ts);
  row.appendChild(msg);
  return row;
}

function hasRunBackups(run) {
  if (!run || !Array.isArray(run.nodes)) return false;
  return run.nodes.some(n => (n.steps || []).some(st => Array.isArray(st.backups) && st.backups.length > 0));
}

function isViewingTruncatedLogs() {
  const tr = state.runTruncated || {};
  if (state.selectedNodeKey === '__all__') {
    return Object.keys(tr).some(k => tr[k]);
  }
  return Boolean(tr[state.selectedNodeKey]);
}

async function promptProdConfirmIfNeeded(envId, actionLabel) {
  const envObj = (state.envs || []).find(e => e.id === envId);
  if (!envObj || envObj.level !== 'prod') return '';
  return new Promise(resolve => {
    let settled = false;
    const done = val => {
      if (settled) return;
      settled = true;
      closeModal();
      resolve(val);
    };
    openModal(
      `生产环境安全确认：${actionLabel}`,
      `<div class="prod-alert">当前环境为【生产环境 (${esc(envObj.name)})】，请输入环境名称或标识 <code class="mono">${esc(envObj.id)}</code> 后继续。</div>
       <div class="field"><label>确认口令</label><input class="input mono" id="pmConfirmInp" placeholder="${esc(envObj.name)} 或 ${esc(envObj.id)}"></div>`,
      `<button class="btn" id="pmCancel">取消</button>
       <button class="btn btn-danger" id="pmOk" disabled>确认${esc(actionLabel)}</button>`
    );
    const inp = document.getElementById('pmConfirmInp');
    const okBtn = document.getElementById('pmOk');
    inp.oninput = () => {
      const v = inp.value.trim();
      okBtn.disabled = !(v === envObj.id || v === envObj.name);
    };
    document.getElementById('modalBackdrop').onclick = () => done(null);
    document.getElementById('modalCloseBtn').onclick = () => done(null);
    document.getElementById('pmCancel').onclick = () => done(null);
    okBtn.onclick = () => done(inp.value.trim());
  });
}

function computeExecMetrics(run) {
  const nodes = run.nodes || [];
  const running = run.status === 'running';
  const retryableCount = nodes.filter(n => n.status === 'failed' || n.status === 'canceled').length;
  const skippedCount = nodes.filter(n => n.status === 'skipped').length;
  const doneCount = nodes.filter(n => ['ok', 'failed', 'canceled', 'skipped'].includes(n.status)).length;
  const pct = run.totalNodes > 0 ? Math.min(100, Math.round((doneCount / run.totalNodes) * 100)) : 0;
  return { nodes, running, retryableCount, skippedCount, doneCount, pct };
}

function renderStatusBadgeHTML(status) {
  if (status === 'running') return `<span class="badge badge-primary"><span class="dot dot-run"></span>发布进行中</span>`;
  if (status === 'success') return `<span class="badge badge-ok"><span class="dot dot-ok"></span>全部成功</span>`;
  if (status === 'canceled') return `<span class="badge badge-warn"><span class="dot dot-warn"></span>已中止</span>`;
  return `<span class="badge badge-danger"><span class="dot dot-danger"></span>存在失败节点</span>`;
}

function renderExecSummarySub(run, doneCount) {
  const parts = [`环境：${run.envName || run.envId}`];
  if (run.note) parts.push(`备注：${run.note}`);
  if (run.rollbackOf) parts.push(`回滚自 #${run.rollbackOf}`);
  parts.push(`已完成 ${doneCount}/${run.totalNodes} 个节点（成功 ${run.successNodes} / 失败 ${run.failedNodes}）`);
  if (run.durationMs) parts.push(`总耗时 ${fmtMs(run.durationMs)}`);
  return parts.join(' · ');
}

function renderExecActionsHTML(run, running, retryableCount, skippedCount) {
  const resumeTotal = retryableCount + skippedCount;
  const retryResumeBtn = (!running && retryableCount > 0)
    ? `<button class="btn btn-danger" id="execRetryFailedBtn">${skippedCount > 0 ? `断点续跑（${resumeTotal}）` : `仅重试失败/中止节点（${retryableCount}）`}</button>`
    : '';
  const retryOnlyBtn = (!running && retryableCount > 0 && skippedCount > 0)
    ? `<button class="btn" id="execRetryOnlyBtn">仅重跑失败（${retryableCount}）</button>`
    : '';
  const rollbackBtn = (!running && hasRunBackups(run))
    ? `<button class="btn btn-warn" id="execRollbackBtn">回滚此批次</button>`
    : '';
  const cancelBtn = running
    ? `<button class="btn btn-danger" id="execCancelBtn">中止发布</button>`
    : `<button class="btn" id="execBackBtn">返回发布台</button>`;
  return rollbackBtn + retryResumeBtn + retryOnlyBtn + cancelBtn;
}

function bindExecActionButtons(run) {
  const backBtn = document.getElementById('execBackBtn');
  if (backBtn) backBtn.onclick = () => navigate('tasks');
  const canBtn = document.getElementById('execCancelBtn');
  if (canBtn) canBtn.onclick = async () => {
    try { await API.cancelDeploy(); toast('已发送中止指令'); } catch (e) { toast(e.message, 'err'); }
  };

  const triggerRetry = async includeSkipped => {
    const envId = run.envId || state.activeEnv;
    const prodConfirm = await promptProdConfirmIfNeeded(envId, '重试发布');
    if (prodConfirm === null) return;
    try {
      ensureSSE();
      state.viewingHistory = false;
      state.run = null; state.runLogs = {}; state.runProgress = {}; state.runTruncated = {};
      state.selectedNodeKey = '__all__'; state.selectedStepId = '';
      resetExecRenderState();
      await API.retryDeploy({ env: envId, runId: run.id, includeSkipped, prodConfirm });
      renderCurrentView();
    } catch (e) { toast('重试失败：' + e.message, 'err'); }
  };

  const retryEl = document.getElementById('execRetryFailedBtn');
  if (retryEl) retryEl.onclick = () => triggerRetry(true);
  const retryOnlyEl = document.getElementById('execRetryOnlyBtn');
  if (retryOnlyEl) retryOnlyEl.onclick = () => triggerRetry(false);

  const rbBtn = document.getElementById('execRollbackBtn');
  if (rbBtn) rbBtn.onclick = async () => {
    const envId = run.envId || state.activeEnv;
    let prodConfirm = await promptProdConfirmIfNeeded(envId, '回滚版本');
    if (prodConfirm === null) return;
    if (!prodConfirm) {
      const ok = await confirmDialog('回滚确认', `确定将批次 #${run.id} 的远端备份恢复回原位并重新执行重启/探活步骤吗？`, '确认回滚', true);
      if (!ok) return;
    }
    try {
      ensureSSE();
      state.viewingHistory = false;
      state.run = null; state.runLogs = {}; state.runProgress = {}; state.runTruncated = {};
      state.selectedNodeKey = '__all__'; state.selectedStepId = '';
      resetExecRenderState();
      await API.rollbackDeploy({ env: envId, runId: run.id, prodConfirm });
      renderCurrentView();
    } catch (e) { toast('回滚失败：' + e.message, 'err'); }
  };

  const canaryBtn = document.getElementById('execCanaryContinueBtn');
  if (canaryBtn) canaryBtn.onclick = async () => {
    canaryBtn.disabled = true;
    try {
      await API.canaryContinue();
      toast('已放行金丝雀，继续发布其余服务器', 'ok');
    } catch (e) {
      canaryBtn.disabled = false;
      toast(e.message, 'err');
    }
  };
}

function renderExecutionView(root) {
  const run = state.run;
  if (!run) {
    resetExecRenderState();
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

  const nextKey = `${run.id}|${state.selectedNodeKey}|${state.selectedStepId}`;
  const treeMounted = Boolean(document.getElementById('execTree') && document.getElementById('execTermBody'));
  if (treeMounted && execViewKey === nextKey) {
    patchExecutionLive(run);
    return;
  }

  execViewKey = nextKey;
  renderedLogSeq = 0;
  execAutoScroll = true;

  const { nodes, running, retryableCount, skippedCount, doneCount, pct } = computeExecMetrics(run);
  const fillCls = run.status === 'success' ? ' is-ok' : (run.status === 'failed' || run.status === 'canceled') ? ' is-fail' : '';
  lastExecBtnSig = `${running}:${retryableCount}:${skippedCount}:${hasRunBackups(run)}`;

  const treeHTML = `
    <div class="tree-node${state.selectedNodeKey === '__all__' ? ' is-selected' : ''}" data-pick-node="__all__" style="cursor:pointer">
      <div class="tree-node-hd">
        <span>全部节点汇总流</span>
        <span class="badge num" id="execAllBadge" style="margin-left:auto">${run.successNodes}/${run.totalNodes}</span>
      </div>
    </div>
    ${nodes.map(n => renderTreeNode(n)).join('')}`;

  const termTitle = describeLogScope(run);
  const canaryDisplay = run.canaryPaused ? '' : 'hidden';

  root.innerHTML = `
    <div class="page page-wide">
      <div class="page-head">
        <div style="flex:1;min-width:260px">
          <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap">
            <h1 class="page-title num">发布批次 #${esc(run.id)}</h1>
            <span id="execStatusBadge">${renderStatusBadgeHTML(run.status)}</span>
          </div>
          <div class="page-sub num" id="execSummarySub">${esc(renderExecSummarySub(run, doneCount))}</div>
          <div class="exec-summary-bar"><div class="exec-summary-fill${fillCls}" id="execSummaryFill" style="width:${pct}%"></div></div>
        </div>
        <div class="page-actions" id="execActionBar">${renderExecActionsHTML(run, running, retryableCount, skippedCount)}</div>
      </div>

      <div class="canary-banner" id="execCanaryBanner" ${canaryDisplay}>
        <div>
          <strong style="font-size:13.5px">金丝雀发布已暂停，等待人工验证放行</strong>
          <div class="field-hint" id="execCanaryMsg">${esc(run.canaryMessage || '')}</div>
        </div>
        <button class="btn btn-primary btn-sm" id="execCanaryContinueBtn">验证通过，继续发布其余节点</button>
      </div>

      <div class="exec-layout">
        <div class="exec-tree" id="execTree">${treeHTML}</div>
        <div class="term-panel">
          <div class="term-hd">
            <span id="execTermTitle">${esc(termTitle)}</span>
            <div class="term-tools">
              <button type="button" class="term-filter-btn${state.logFilter === 'all' ? ' is-active' : ''}" data-log-filter="all">全部</button>
              <button type="button" class="term-filter-btn${state.logFilter === 'error' ? ' is-active' : ''}" data-log-filter="error">仅错误</button>
              <input class="term-search" id="execLogSearch" placeholder="过滤日志关键词…" value="${esc(state.logQuery || '')}">
              <span class="mono" id="execConnStatus" style="color:${state.esConnected ? '#4ade80' : '#94a3b8'}">${state.esConnected ? '实时连接中' : '已断开'}</span>
              <a class="btn btn-sm" id="execExportLogBtn" href="${esc(API.historyExportUrl(run.id, run.envId || state.activeEnv))}" ${running ? 'hidden' : ''} style="height:26px;background:rgba(255,255,255,0.08);border-color:var(--term-border);color:#fff;text-decoration:none">下载 .log</a>
              <button class="btn btn-sm" id="copyLogBtn" style="height:26px;background:rgba(255,255,255,0.08);border-color:var(--term-border);color:#fff">复制</button>
            </div>
          </div>
          <div class="term-trunc-bar" id="execTruncBar" ${isViewingTruncatedLogs() ? '' : 'hidden'}>提示：部分节点日志超过 2000 行内存/归档上限，已保留最新尾部日志。</div>
          <div class="term-bd" id="execTermBody"></div>
          <button type="button" class="term-scroll-btn" id="execScrollBottomBtn" hidden>↓ 回到底部</button>
        </div>
      </div>
    </div>`;

  renderTermLogsFull();
  bindExecActionButtons(run);

  const termEl = document.getElementById('execTermBody');
  const scrollBtn = document.getElementById('execScrollBottomBtn');
  if (termEl && scrollBtn) {
    termEl.onscroll = () => {
      const atBottom = termEl.scrollHeight - termEl.scrollTop - termEl.clientHeight < 36;
      execAutoScroll = atBottom;
      scrollBtn.hidden = atBottom;
    };
    scrollBtn.onclick = () => {
      execAutoScroll = true;
      scrollBtn.hidden = true;
      termEl.scrollTop = termEl.scrollHeight;
    };
  }

  root.querySelectorAll('[data-log-filter]').forEach(btn => {
    btn.onclick = () => {
      state.logFilter = btn.dataset.logFilter;
      root.querySelectorAll('[data-log-filter]').forEach(b => b.classList.toggle('is-active', b === btn));
      renderTermLogsFull();
    };
  });

  const searchInp = document.getElementById('execLogSearch');
  if (searchInp) {
    searchInp.oninput = () => {
      state.logQuery = searchInp.value;
      renderTermLogsFull();
    };
  }

  document.getElementById('copyLogBtn').onclick = () => {
    const visible = collectVisibleLogs().filter(logMatchesFilter);
    const txt = visible.map(l => `[${l.time || ''}] ${l.text}`).join('\n');
    const fallbackCopy = () => {
      const ta = document.createElement('textarea');
      ta.value = txt;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      try {
        document.execCommand('copy');
        toast('已复制当前视图日志', 'ok');
      } catch (_) {
        toast('复制失败', 'err');
      }
      document.body.removeChild(ta);
    };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(txt).then(() => toast('已复制当前视图日志', 'ok')).catch(fallbackCopy);
    } else {
      fallbackCopy();
    }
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

function renderTermLogsFull() {
  const termEl = document.getElementById('execTermBody');
  if (!termEl) return;
  const all = collectVisibleLogs();
  let maxSeq = 0;
  for (const l of all) {
    if (l._seq && l._seq > maxSeq) maxSeq = l._seq;
  }
  renderedLogSeq = maxSeq;

  const matched = all.filter(logMatchesFilter);
  const scrollBtn = document.getElementById('execScrollBottomBtn');
  if (matched.length === 0) {
    termEl.innerHTML = `<div class="muted">${all.length ? '没有匹配当前筛选条件的日志。' : '等待输出日志…'}</div>`;
    execAutoScroll = true;
    if (scrollBtn) scrollBtn.hidden = true;
    return;
  }
  const frag = document.createDocumentFragment();
  for (const l of matched) {
    frag.appendChild(formatLogLineDOM(l));
  }
  termEl.innerHTML = '';
  termEl.appendChild(frag);
  if (execAutoScroll) {
    termEl.scrollTop = termEl.scrollHeight;
  }
  const atBottom = termEl.scrollHeight - termEl.scrollTop - termEl.clientHeight < 36;
  if (atBottom) execAutoScroll = true;
  if (scrollBtn) scrollBtn.hidden = execAutoScroll;
}

function patchExecutionLive(run) {
  const { nodes, running, retryableCount, skippedCount, doneCount, pct } = computeExecMetrics(run);

  const badgeEl = document.getElementById('execStatusBadge');
  if (badgeEl) badgeEl.innerHTML = renderStatusBadgeHTML(run.status);

  const subEl = document.getElementById('execSummarySub');
  if (subEl) subEl.textContent = renderExecSummarySub(run, doneCount);

  const fillEl = document.getElementById('execSummaryFill');
  if (fillEl) {
    fillEl.style.width = pct + '%';
    fillEl.className = 'exec-summary-fill' + (run.status === 'success' ? ' is-ok' : (run.status === 'failed' || run.status === 'canceled') ? ' is-fail' : '');
  }

  const canaryBanner = document.getElementById('execCanaryBanner');
  if (canaryBanner) {
    canaryBanner.hidden = !run.canaryPaused;
    const msgEl = document.getElementById('execCanaryMsg');
    if (msgEl) msgEl.textContent = run.canaryMessage || '';
    const cBtn = document.getElementById('execCanaryContinueBtn');
    if (cBtn && run.canaryPaused) cBtn.disabled = false;
  }

  const truncBar = document.getElementById('execTruncBar');
  if (truncBar) truncBar.hidden = !isViewingTruncatedLogs();

  const expBtn = document.getElementById('execExportLogBtn');
  if (expBtn) {
    expBtn.hidden = running;
    expBtn.href = API.historyExportUrl(run.id, run.envId || state.activeEnv);
  }

  const sig = `${running}:${retryableCount}:${skippedCount}:${hasRunBackups(run)}`;
  if (sig !== lastExecBtnSig) {
    lastExecBtnSig = sig;
    const bar = document.getElementById('execActionBar');
    if (bar) {
      bar.innerHTML = renderExecActionsHTML(run, running, retryableCount, skippedCount);
      bindExecActionButtons(run);
    }
  }

  const allBadge = document.getElementById('execAllBadge');
  if (allBadge) allBadge.textContent = `${run.successNodes}/${run.totalNodes}`;

  const connEl = document.getElementById('execConnStatus');
  if (connEl) {
    connEl.style.color = state.esConnected ? '#4ade80' : '#94a3b8';
    connEl.textContent = state.esConnected ? '实时连接中' : '已断开';
  }

  for (const n of nodes) {
    const nodeEl = document.querySelector(`[data-node-el="${CSS.escape(n.nodeKey)}"]`);
    if (nodeEl) {
      const dot = nodeEl.querySelector('[data-node-dot]');
      if (dot) dot.className = 'dot ' + nodeDotClass(n.status);
      const dur = nodeEl.querySelector('[data-node-dur]');
      if (dur) dur.textContent = n.durationMs ? fmtMs(n.durationMs) : '';
    }
    for (const st of (n.steps || [])) {
      const stepEl = document.querySelector(`[data-step-el="${CSS.escape(n.nodeKey + ':' + st.stepId)}"]`);
      if (!stepEl) continue;
      const sDot = stepEl.querySelector('[data-step-dot]');
      if (sDot) sDot.className = 'dot ' + nodeDotClass(st.status);
      const sDur = stepEl.querySelector('[data-step-dur]');
      if (sDur) sDur.textContent = st.durationMs ? fmtMs(st.durationMs) : '';
      const progBox = stepEl.querySelector('[data-step-prog]');
      if (progBox && st.type === 'upload') {
        const prog = state.runProgress[n.nodeKey + ':' + st.stepId];
        if (prog && (st.status === 'running' || prog.percent > 0)) {
          const spct = Math.round(prog.percent || 0);
          let fill = progBox.querySelector('.prog-fill');
          let meta = progBox.querySelector('.prog-meta');
          if (!fill || !meta) {
            progBox.innerHTML = `<div class="prog-track"><div class="prog-fill"></div></div><div class="prog-meta num"></div>`;
            fill = progBox.querySelector('.prog-fill');
            meta = progBox.querySelector('.prog-meta');
          }
          fill.style.width = spct + '%';
          meta.textContent = `${spct}% · ${fmtBytes(prog.transferred)} / ${fmtBytes(prog.total)} · ${fmtBytes(prog.speedBps)}/s`;
        }
      }
    }
  }

  // 增量追加最新日志
  const termEl = document.getElementById('execTermBody');
  if (termEl) {
    const newLines = collectIncrementalLogs(renderedLogSeq);
    if (newLines.length > 0) {
      let maxSeq = renderedLogSeq;
      const frag = document.createDocumentFragment();
      let appended = 0;
      for (const l of newLines) {
        if (l._seq > maxSeq) maxSeq = l._seq;
        if (logMatchesFilter(l)) {
          frag.appendChild(formatLogLineDOM(l));
          appended++;
        }
      }
      renderedLogSeq = maxSeq;
      if (appended > 0) {
        const placeholder = termEl.firstElementChild;
        if (placeholder && placeholder.classList.contains('muted')) {
          termEl.innerHTML = '';
        }
        termEl.appendChild(frag);
        while (termEl.childElementCount > 2000) {
          termEl.removeChild(termEl.firstElementChild);
        }
        if (execAutoScroll) {
          termEl.scrollTop = termEl.scrollHeight;
        }
      }
    }
  }
}

function nodeDotClass(status) {
  if (status === 'ok') return 'dot-ok';
  if (status === 'running') return 'dot-run';
  if (status === 'failed') return 'dot-danger';
  if (status === 'canceled') return 'dot-warn';
  return '';
}

function renderTreeNode(n) {
  const dotCls = nodeDotClass(n.status);
  const selectedNode = state.selectedNodeKey === n.nodeKey && !state.selectedStepId;
  const targetName = n.isLocalOnce ? '本机控制端' : (n.serverName || n.serverHost);

  const stepsHTML = (n.steps || []).map(st => {
    const sDot = nodeDotClass(st.status);
    const sel = state.selectedNodeKey === n.nodeKey && state.selectedStepId === st.stepId;
    const prog = state.runProgress[n.nodeKey + ':' + st.stepId];
    let progHTML = '';
    if (st.type === 'upload' && prog && (st.status === 'running' || prog.percent > 0)) {
      const pct = Math.round(prog.percent || 0);
      progHTML = `
        <div class="prog-track"><div class="prog-fill" style="width:${pct}%"></div></div>
        <div class="prog-meta num">${pct}% · ${fmtBytes(prog.transferred)} / ${fmtBytes(prog.total)} · ${fmtBytes(prog.speedBps)}/s</div>`;
    }
    return `
      <div class="tree-step${sel ? ' is-selected' : ''}" data-step-node="${esc(n.nodeKey)}" data-step-id="${esc(st.stepId)}" data-step-el="${esc(n.nodeKey + ':' + st.stepId)}">
        <div class="tree-step-row">
          <span class="dot ${sDot}" data-step-dot></span>
          <span style="flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(st.name)}</span>
          <span class="muted mono num" data-step-dur style="font-size:11px">${st.durationMs ? fmtMs(st.durationMs) : ''}</span>
        </div>
        <div data-step-prog>${progHTML}</div>
      </div>`;
  }).join('');

  return `
    <div class="tree-node${selectedNode ? ' is-selected' : ''}" data-node-el="${esc(n.nodeKey)}">
      <div class="tree-node-hd" data-pick-node="${esc(n.nodeKey)}">
        <span class="dot ${dotCls}" data-node-dot></span>
        <span style="flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(n.taskName)} · ${esc(targetName)}</span>
        <span class="muted mono num" data-node-dur style="font-size:11px;font-weight:400">${n.durationMs ? fmtMs(n.durationMs) : ''}</span>
      </div>
      <div class="tree-steps">${stepsHTML}</div>
    </div>`;
}

function collectIncrementalLogs(afterSeq) {
  if (state.selectedNodeKey === '__all__') {
    const out = [];
    for (const k of Object.keys(state.runLogs)) {
      const list = state.runLogs[k];
      for (let i = list.length - 1; i >= 0; i--) {
        const line = list[i];
        if (!line._seq || line._seq <= afterSeq) break;
        out.push({ time: line.time, level: line.level, nodeKey: k, text: `[${k}] ${line.text}`, _seq: line._seq });
      }
    }
    out.sort((a, b) => a._seq - b._seq);
    return out;
  }
  const list = state.runLogs[state.selectedNodeKey] || [];
  const out = [];
  for (let i = list.length - 1; i >= 0; i--) {
    const l = list[i];
    if (!l._seq || l._seq <= afterSeq) break;
    if (!state.selectedStepId || l.stepId === state.selectedStepId) {
      out.push(l);
    }
  }
  out.reverse();
  return out;
}

function collectVisibleLogs() {
  if (state.selectedNodeKey === '__all__') {
    const all = [];
    for (const k of Object.keys(state.runLogs)) {
      for (const line of state.runLogs[k]) {
        all.push({ time: line.time, level: line.level, nodeKey: k, text: `[${k}] ${line.text}`, _seq: line._seq });
      }
    }
    all.sort((a, b) => {
      if (a._seq != null && b._seq != null) return a._seq - b._seq;
      return String(a.time || '').localeCompare(String(b.time || ''));
    });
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

let nextLogSeq = 0;

function assignInitialLogSeqs(logsMap) {
  if (!logsMap || typeof logsMap !== 'object') return;
  for (const k of Object.keys(logsMap)) {
    const arr = logsMap[k];
    if (!Array.isArray(arr)) continue;
    for (const l of arr) {
      if (l && !l._seq) l._seq = ++nextLogSeq;
    }
  }
}

let sseHasOpenedOnce = false;
let sseLastAppliedSeq = 0;

function isStaleSSEEvent(ev) {
  const idNum = Number(ev && ev.lastEventId);
  if (!Number.isFinite(idNum) || idNum <= 0) return false;
  if (idNum <= sseLastAppliedSeq) return true;
  sseLastAppliedSeq = idNum;
  return false;
}

function ensureSSE() {
  if (state.es) return;
  const es = new EventSource('/api/deploy/events');
  state.es = es;
  es.onopen = async () => {
    const isReconnect = sseHasOpenedOnce;
    sseHasOpenedOnce = true;
    state.esConnected = true;
    if (isReconnect && !state.viewingHistory) {
      try {
        const cur = await API.currentDeploy();
        if (cur && cur.seq) sseLastAppliedSeq = Math.max(sseLastAppliedSeq, Number(cur.seq) || 0);
        if (cur && cur.run && !state.viewingHistory) {
          state.run = cur.run;
          state.runLogs = cur.logs || {};
          state.runTruncated = cur.truncatedNodes || {};
          assignInitialLogSeqs(state.runLogs);
          resetExecRenderState();
        }
      } catch (_) {}
    }
    if (currentPage === 'execution') queueExecRender();
  };
  es.onerror = () => { state.esConnected = false; if (currentPage === 'execution') queueExecRender(); };

  es.addEventListener('run_started', ev => {
    if (isStaleSSEEvent(ev)) return;
    const rec = safeJSON(ev.data);
    if (!rec) return;
    if (state.viewingHistory) return;
    state.run = rec;
    state.runLogs = {};
    state.runProgress = {};
    state.runTruncated = {};
    resetExecRenderState();
    if (typeof renderShell === 'function') renderShell();
    queueExecRender();
  });

  es.addEventListener('node_started', ev => {
    if (isStaleSSEEvent(ev)) return;
    const p = safeJSON(ev.data);
    if (!p || !state.run || state.viewingHistory) return;
    const n = (state.run.nodes || []).find(x => x.nodeKey === p.nodeKey);
    if (n) n.status = 'running';
    queueExecRender();
  });

  es.addEventListener('step_started', ev => {
    if (isStaleSSEEvent(ev)) return;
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
    if (isStaleSSEEvent(ev)) return;
    const p = safeJSON(ev.data);
    if (!p || state.viewingHistory) return;
    state.runProgress[p.nodeKey + ':' + p.stepId] = p;
    queueExecRender();
  });

  es.addEventListener('step_log', ev => {
    if (isStaleSSEEvent(ev)) return;
    const p = safeJSON(ev.data);
    if (!p || state.viewingHistory) return;
    p._seq = ++nextLogSeq;
    const list = state.runLogs[p.nodeKey] || (state.runLogs[p.nodeKey] = []);
    if (list.length >= 2000) {
      state.runTruncated[p.nodeKey] = true;
      list.shift();
    }
    list.push(p);
    queueExecRender();
  });

  es.addEventListener('step_finished', ev => {
    if (isStaleSSEEvent(ev)) return;
    const p = safeJSON(ev.data);
    if (!p || !state.run || state.viewingHistory) return;
    const n = (state.run.nodes || []).find(x => x.nodeKey === p.nodeKey);
    if (n) {
      const steps = n.steps || [];
      const idx = steps.findIndex(s => s.stepId === p.stepId);
      if (idx >= 0) {
        steps[idx].status = p.status;
        steps[idx].durationMs = p.durationMs;
        steps[idx].error = p.error;
        if (Array.isArray(p.backups) && p.backups.length) {
          steps[idx].backups = p.backups;
        }
        if (p.status === 'failed' || p.status === 'canceled') {
          for (let k = idx + 1; k < steps.length; k++) {
            if (steps[k].status === 'pending') steps[k].status = 'skipped';
          }
        }
      }
    }
    queueExecRender();
  });

  es.addEventListener('canary_waiting', ev => {
    const p = safeJSON(ev.data);
    if (!p || !state.run || state.viewingHistory) return;
    state.run.canaryPaused = true;
    state.run.canaryMessage = p.message || '等待人工确认后继续发布其余节点';
    queueExecRender();
  });

  es.addEventListener('canary_resumed', () => {
    if (!state.run || state.viewingHistory) return;
    state.run.canaryPaused = false;
    state.run.canaryMessage = '';
    queueExecRender();
  });

  es.addEventListener('node_finished', ev => {
    if (isStaleSSEEvent(ev)) return;
    const p = safeJSON(ev.data);
    if (!p || !state.run || state.viewingHistory) return;
    const n = (state.run.nodes || []).find(x => x.nodeKey === p.nodeKey);
    if (n) {
      n.status = p.status; n.durationMs = p.durationMs; n.failedStepId = p.failedStepId; n.error = p.error;
      if (p.status === 'skipped' || p.status === 'canceled' || p.status === 'failed') {
        (n.steps || []).forEach(st => { if (st.status === 'pending') st.status = 'skipped'; });
      }
    }
    state.run.successNodes = (state.run.nodes || []).filter(x => x.status === 'ok').length;
    state.run.failedNodes = (state.run.nodes || []).filter(x => x.status === 'failed').length;
    queueExecRender();
  });

  es.addEventListener('run_finished', ev => {
    if (isStaleSSEEvent(ev)) return;
    const rec = safeJSON(ev.data);
    if (!rec || state.viewingHistory) return;
    state.run = rec;
    if (typeof renderShell === 'function') renderShell();
    const msg = rec.status === 'success' ? '发布全部成功完成' : rec.status === 'canceled' ? '发布已中止' : '发布结束，存在失败节点';
    toast(msg, rec.status === 'success' ? 'ok' : 'err');
    if (document.hidden && 'Notification' in window && Notification.permission === 'granted' && (!state.settings || state.settings.desktopNotify !== false)) {
      try {
        new Notification(`EasyDeploy · ${rec.envName || rec.envId}`, {
          body: `${msg}（成功 ${rec.successNodes}/${rec.totalNodes}）`
        });
      } catch (_) {}
    }
    queueExecRender();
  });
}
