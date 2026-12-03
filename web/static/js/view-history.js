'use strict';

function renderHistoryView(root) {
  const list = state.history || [];

  const rows = list.map(h => {
    const badge = h.status === 'success'
      ? `<span class="badge badge-ok">成功</span>`
      : h.status === 'canceled'
        ? `<span class="badge badge-warn">已中止</span>`
        : `<span class="badge badge-danger">失败</span>`;

    return `
      <div class="task-row hist-row" data-status="${esc(h.status)}" style="cursor:pointer" data-open-run="${esc(h.id)}">
        <div class="task-main">
          <div class="task-title-line">
            <strong class="mono num">#${esc(h.id)}</strong>
            ${badge}
            <span class="field-hint">${esc((h.taskNames || []).join('、') || '发布批次')}</span>
          </div>
          <div class="task-meta num">
            <span>${fmtTime(h.start)}</span>
            <span>节点：成功 ${h.successNodes}/${h.totalNodes}${h.failedNodes ? ' · 失败 ' + h.failedNodes : ''}</span>
            <span>耗时 ${fmtMs(h.durationMs)}</span>
          </div>
        </div>
        <button class="btn btn-sm">查看日志</button>
      </div>`;
  }).join('');

  root.innerHTML = `
    <div class="page">
      <div class="page-head">
        <div>
          <h1 class="page-title">发布历史</h1>
          <div class="page-sub">查看历次发布的节点耗时、隔离日志，支持一键只重试失败节点</div>
        </div>
        <div class="page-actions">
          <button class="btn" id="refreshHistBtn">刷新</button>
        </div>
      </div>
      <div class="card task-list">
        ${rows || '<div style="padding:28px;text-align:center" class="field-hint">当前环境暂无发布记录。</div>'}
      </div>
    </div>`;

  document.getElementById('refreshHistBtn').onclick = async () => {
    await loadHistoryList();
    renderCurrentView();
  };
  root.querySelectorAll('[data-open-run]').forEach(el => {
    el.onclick = () => openHistoryDetailModal(el.dataset.openRun);
  });
}

async function loadHistoryList() {
  try {
    const res = await API.history(state.activeEnv);
    state.history = res.history || [];
  } catch (e) {
    toast('加载历史失败：' + e.message, 'err');
  }
}

async function openHistoryDetailModal(runId) {
  try {
    const res = await API.historyDetail(runId, state.activeEnv);
    state.run = res.run;
    state.runLogs = res.logs || {};
    if (typeof assignInitialLogSeqs === 'function') assignInitialLogSeqs(state.runLogs);
    state.runProgress = {};
    state.viewingHistory = true;
    state.selectedNodeKey = '__all__';
    state.selectedStepId = '';
    if (typeof resetExecRenderState === 'function') resetExecRenderState();
    navigate('execution');
  } catch (e) {
    toast('加载批次详情失败：' + e.message, 'err');
  }
}
