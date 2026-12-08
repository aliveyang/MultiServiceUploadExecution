'use strict';

const HIST_TRIGGER_LABEL = {
  cli: 'CLI',
  retry: '重试',
  rollback: '回滚'
};

function renderHistoryRowsHTML(list) {
  if (!list || !list.length) {
    return '<div style="padding:28px;text-align:center" class="field-hint">当前条件下暂无发布记录。</div>';
  }
  return list.map(h => {
    const badge = h.status === 'success'
      ? `<span class="badge badge-ok">成功</span>`
      : h.status === 'canceled'
        ? `<span class="badge badge-warn">已中止</span>`
        : `<span class="badge badge-danger">失败</span>`;
    const trig = HIST_TRIGGER_LABEL[h.trigger] ? `<span class="badge">${HIST_TRIGGER_LABEL[h.trigger]}</span>` : '';

    return `
      <div class="task-row hist-row" data-status="${esc(h.status)}" style="cursor:pointer" data-open-run="${esc(h.id)}">
        <div class="task-main">
          <div class="task-title-line">
            <strong class="mono num">#${esc(h.id)}</strong>
            ${badge}
            ${trig}
            ${h.note ? `<span class="badge badge-primary">${esc(h.note)}</span>` : ''}
            <span class="field-hint">${esc((h.taskNames || []).join('、') || '发布批次')}</span>
          </div>
          <div class="task-meta num">
            <span>${fmtTime(h.start)}</span>
            <span>节点：成功 ${h.successNodes}/${h.totalNodes}${h.failedNodes ? ' · 失败 ' + h.failedNodes : ''}</span>
            <span>耗时 ${fmtMs(h.durationMs)}</span>
            ${h.rollbackOf ? `<span>回滚来源 #${esc(h.rollbackOf)}</span>` : ''}
          </div>
        </div>
        <div style="display:flex;align-items:center;gap:6px" data-hist-actions>
          <a class="btn btn-sm" href="${esc(API.historyExportUrl(h.id, h.envId || state.activeEnv))}" onclick="event.stopPropagation()" style="text-decoration:none">下载</a>
          ${h.hasBackups ? `<button class="btn btn-sm" data-hist-rollback="${esc(h.id)}">回滚</button>` : ''}
          <button class="btn btn-sm" data-hist-replay="${esc(h.id)}">再次发布</button>
          <button class="btn btn-sm">查看日志</button>
        </div>
      </div>`;
  }).join('');
}

function bindHistoryRowEvents(container) {
  if (!container) return;
  container.querySelectorAll('[data-hist-rollback]').forEach(btn => {
    btn.onclick = async e => {
      e.stopPropagation();
      const runId = btn.dataset.histRollback;
      let prodConfirm = '';
      if (typeof promptProdConfirmIfNeeded === 'function') {
        prodConfirm = await promptProdConfirmIfNeeded(state.activeEnv, '回滚版本');
        if (prodConfirm === null) return;
      }
      if (!prodConfirm) {
        const ok = await confirmDialog('回滚确认', `确定将批次 #${runId} 的远端备份恢复回原位并重新执行重启/探活步骤吗？`, '确认回滚', true);
        if (!ok) return;
      }
      try {
        ensureSSE();
        state.viewingHistory = false;
        state.run = null; state.runLogs = {}; state.runProgress = {}; state.runTruncated = {};
        state.selectedNodeKey = '__all__'; state.selectedStepId = '';
        if (typeof resetExecRenderState === 'function') resetExecRenderState();
        await API.rollbackDeploy({ env: state.activeEnv, runId, prodConfirm });
        navigate('execution');
      } catch (err) { toast('回滚失败：' + err.message, 'err'); }
    };
  });
  container.querySelectorAll('[data-hist-replay]').forEach(btn => {
    btn.onclick = async e => {
      e.stopPropagation();
      try {
        const res = await API.historyDetail(btn.dataset.histReplay, state.activeEnv);
        const taskIds = [...new Set(((res && res.run && res.run.nodes) || []).map(n => n.taskId).filter(Boolean))];
        if (!taskIds.length) { toast('未找到可重放的任务记录', 'err'); return; }
        openDeployConfirmDrawer({ taskIds });
      } catch (err) { toast('加载批次失败：' + err.message, 'err'); }
    };
  });
  container.querySelectorAll('[data-open-run]').forEach(el => {
    el.onclick = () => openHistoryDetailModal(el.dataset.openRun);
  });
}

function renderHistoryView(root) {
  const list = state.history || [];

  root.innerHTML = `
    <div class="page">
      <div class="page-head">
        <div>
          <h1 class="page-title">发布历史</h1>
          <div class="page-sub">支持按状态与备注检索、导出完整日志、再次发布或一键回滚</div>
        </div>
        <div class="page-actions">
          <button class="btn" id="refreshHistBtn">刷新</button>
        </div>
      </div>
      <div class="card task-list">
        <div class="task-toolbar">
          <div class="filter-strip">
            <button type="button" class="filter-pill${!state.historyStatusFilter ? ' is-active' : ''}" data-hist-status="">全部</button>
            <button type="button" class="filter-pill${state.historyStatusFilter === 'success' ? ' is-active' : ''}" data-hist-status="success">成功</button>
            <button type="button" class="filter-pill${state.historyStatusFilter === 'failed' ? ' is-active' : ''}" data-hist-status="failed">失败</button>
            <button type="button" class="filter-pill${state.historyStatusFilter === 'canceled' ? ' is-active' : ''}" data-hist-status="canceled">已中止</button>
          </div>
          <div class="task-search">
            <span class="task-search-ic">${IC.search}</span>
            <input class="input" id="histSearchInp" placeholder="搜批次号、任务或备注…" value="${esc(state.historyQuery || '')}">
          </div>
        </div>
        <div id="histListBody">${renderHistoryRowsHTML(list)}</div>
      </div>
    </div>`;

  const listBody = document.getElementById('histListBody');
  bindHistoryRowEvents(listBody);

  document.getElementById('refreshHistBtn').onclick = async () => {
    await loadHistoryList();
    renderCurrentView();
  };
  root.querySelectorAll('[data-hist-status]').forEach(btn => {
    btn.onclick = async () => {
      state.historyStatusFilter = btn.dataset.histStatus;
      await loadHistoryList();
      renderCurrentView();
    };
  });
  let histSearchTimer = null;
  const searchInp = document.getElementById('histSearchInp');
  if (searchInp) {
    searchInp.oninput = () => {
      state.historyQuery = searchInp.value;
      clearTimeout(histSearchTimer);
      histSearchTimer = setTimeout(async () => {
        await loadHistoryList();
        const bd = document.getElementById('histListBody');
        if (bd) {
          bd.innerHTML = renderHistoryRowsHTML(state.history || []);
          bindHistoryRowEvents(bd);
        }
      }, 260);
    };
  }
}

async function loadHistoryList() {
  try {
    const res = await API.history(state.activeEnv, {
      status: state.historyStatusFilter,
      q: state.historyQuery
    });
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
    state.runTruncated = res.truncatedNodes || {};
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
