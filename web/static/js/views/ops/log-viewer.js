import { OpsAPI } from '../../core/api.js';
import { createManagedSSE } from '../../core/sse.js';

const HOST_COLORS = ['#3b82f6', '#10b981', '#f59e0b', '#8b5cf6', '#ec4899', '#06b6d4', '#f97316', '#84cc16'];

let activeLogStream = null;

function escHTML(s) {
  return typeof window.esc === 'function'
    ? window.esc(s)
    : String(s == null ? '' : s).replace(/[&<>"']/g, m => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[m]));
}

export function closeOpsLogStream() {
  if (activeLogStream) {
    activeLogStream.close();
    activeLogStream = null;
  }
}

export function openOpsLogViewer({ task, serverIds = [], sourceId = '' }) {
  closeOpsLogStream();
  if (!task) return;
  const sources = (task.ops && Array.isArray(task.ops.logSources)) ? task.ops.logSources : [];
  if (!sources.length) {
    if (typeof window.toast === 'function') window.toast('该任务尚未配置日志源，请先在任务编辑抽屉的「运维画像」中添加', 'err');
    return;
  }

  const state = window.state;
  const allServers = (state && state.config && state.config.servers) || [];
  const boundServers = (task.serverIds || []).map(id => allServers.find(s => s.id === id)).filter(Boolean);
  let selectedServerIds = serverIds.length ? [...serverIds] : boundServers.slice(0, 4).map(s => s.id);
  let currentSourceId = sourceId || sources[0].id;
  let paused = false;
  let filterText = '';
  const buffer = [];
  const colorMap = new Map();
  boundServers.forEach((s, idx) => colorMap.set(s.id, HOST_COLORS[idx % HOST_COLORS.length]));

  const bodyHTML = `
    <div style="display:flex;flex-direction:column;gap:10px;height:calc(100vh - 180px)">
      <div style="display:flex;gap:8px;flex-wrap:wrap;align-items:center">
        <select class="select" id="opsLogSrcSel" style="max-width:220px">
          ${sources.map(ls => `<option value="${escHTML(ls.id)}"${ls.id === currentSourceId ? ' selected' : ''}>[${escHTML(ls.mode || 'file')}] ${escHTML(ls.name || ls.target)}</option>`).join('')}
        </select>
        <input class="input" id="opsLogFilter" placeholder="关键词过滤（支持高亮）..." style="flex:1;min-width:160px">
        <button class="btn btn-sm" id="opsLogPauseBtn">暂停滚动</button>
        <button class="btn btn-sm" id="opsLogClearBtn">清屏</button>
        <button class="btn btn-sm" id="opsLogDownloadBtn">导出 .log</button>
      </div>
      <div style="display:flex;gap:6px;flex-wrap:wrap;align-items:center;font-size:12px">
        <span class="field-hint">聚合节点：</span>
        ${boundServers.map(s => {
          const checked = selectedServerIds.includes(s.id);
          const col = colorMap.get(s.id) || '#3b82f6';
          return `<label style="display:inline-flex;align-items:center;gap:4px;padding:2px 8px;border-radius:999px;border:1px solid var(--border);cursor:pointer;background:var(--surface-2)">
            <input type="checkbox" class="ops-log-srv-chk" value="${escHTML(s.id)}"${checked ? ' checked' : ''}>
            <span style="width:7px;height:7px;border-radius:50%;background:${col}"></span>
            <span>${escHTML(s.name)}</span>
          </label>`;
        }).join('')}
        <span id="opsLogStatus" class="badge" style="margin-left:auto">连接中…</span>
      </div>
      <pre id="opsLogConsole" style="flex:1;margin:0;padding:12px;border-radius:8px;background:#0f172a;color:#e2e8f0;font-family:var(--mono,monospace);font-size:12px;line-height:1.55;overflow:auto;white-space:pre-wrap;word-break:break-all"></pre>
    </div>`;

  window.openDrawer(
    `实时日志：${task.name}`,
    '独立按需 SSE 通道 · 关闭抽屉立即终止远端 tail 进程',
    bodyHTML,
    `<button class="btn" id="opsLogCloseBtn">关闭并断开流</button>`
  );

  const consoleEl = document.getElementById('opsLogConsole');
  const statusEl = document.getElementById('opsLogStatus');
  const pauseBtn = document.getElementById('opsLogPauseBtn');
  const filterInput = document.getElementById('opsLogFilter');

  const renderAllLines = () => {
    const kw = filterText.trim().toLowerCase();
    const frag = document.createDocumentFragment();
    for (const item of buffer) {
      if (kw && !item.line.toLowerCase().includes(kw) && !item.serverName.toLowerCase().includes(kw)) continue;
      frag.appendChild(buildLineNode(item, kw));
    }
    consoleEl.innerHTML = '';
    consoleEl.appendChild(frag);
    if (!paused) consoleEl.scrollTop = consoleEl.scrollHeight;
  };

  const buildLineNode = (item, kw) => {
    const div = document.createElement('div');
    const col = colorMap.get(item.serverId) || '#94a3b8';
    const prefix = `<span style="color:#64748b">[${escHTML(item.time || '')}]</span> <span style="color:${col};font-weight:600">[${escHTML(item.serverName || item.serverId)}]</span> `;
    let textHTML = escHTML(item.line || '');
    if (kw) {
      const re = new RegExp('(' + kw.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + ')', 'gi');
      textHTML = textHTML.replace(re, '<mark style="background:#f59e0b;color:#111;border-radius:2px;padding:0 2px">$1</mark>');
    }
    div.innerHTML = prefix + textHTML;
    return div;
  };

  const connect = () => {
    closeOpsLogStream();
    if (!selectedServerIds.length) {
      statusEl.textContent = '请至少勾选 1 台节点';
      statusEl.className = 'badge badge-warn';
      return;
    }
    statusEl.textContent = '连接中…';
    statusEl.className = 'badge';
    const url = OpsAPI.logStreamURL({
      env: state.activeEnv,
      taskId: task.id,
      serverIds: selectedServerIds,
      sourceId: currentSourceId,
    });
    let consecutiveErrors = 0;
    activeLogStream = createManagedSSE(url, {
      onOpen: () => {
        consecutiveErrors = 0;
        statusEl.textContent = `实时流已连接 (${selectedServerIds.length} 台)`;
        statusEl.className = 'badge badge-ok';
      },
      onError: () => {
        consecutiveErrors++;
        if (consecutiveErrors >= 3) {
          closeOpsLogStream();
          statusEl.textContent = '流连接失败（已停止重试）';
          statusEl.className = 'badge badge-err';
          return;
        }
        statusEl.textContent = `流连接中断 / 重连中 (${consecutiveErrors}/3)…`;
        statusEl.className = 'badge badge-warn';
      },
      events: {
        log_line: payload => {
          buffer.push(payload);
          if (buffer.length > 3000) buffer.shift();
          const kw = filterText.trim().toLowerCase();
          if (!kw || (payload.line || '').toLowerCase().includes(kw) || (payload.serverName || '').toLowerCase().includes(kw)) {
            consoleEl.appendChild(buildLineNode(payload, kw));
            if (consoleEl.childNodes.length > 3000) consoleEl.removeChild(consoleEl.firstChild);
            if (!paused) consoleEl.scrollTop = consoleEl.scrollHeight;
          }
        },
        stream_error: payload => {
          buffer.push({ serverId: payload.serverId, serverName: payload.serverName, time: 'ERR', line: '[流错误] ' + (payload.error || '连接断开') });
          renderAllLines();
        },
      },
    });
  };

  document.getElementById('opsLogSrcSel').onchange = e => {
    currentSourceId = e.target.value;
    buffer.length = 0;
    consoleEl.innerHTML = '';
    connect();
  };
  document.querySelectorAll('.ops-log-srv-chk').forEach(chk => {
    chk.onchange = () => {
      selectedServerIds = Array.from(document.querySelectorAll('.ops-log-srv-chk:checked')).map(c => c.value);
      connect();
    };
  });
  filterInput.oninput = () => {
    filterText = filterInput.value;
    renderAllLines();
  };
  pauseBtn.onclick = () => {
    paused = !paused;
    pauseBtn.textContent = paused ? '恢复滚动' : '暂停滚动';
    if (!paused) consoleEl.scrollTop = consoleEl.scrollHeight;
  };
  document.getElementById('opsLogClearBtn').onclick = () => {
    buffer.length = 0;
    consoleEl.innerHTML = '';
  };
  document.getElementById('opsLogDownloadBtn').onclick = () => {
    const content = buffer.map(it => `[${it.time}][${it.serverName}] ${it.line}`).join('\n');
    const blob = new Blob([content], { type: 'text/plain;charset=utf-8' });
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = `${task.id || 'service'}-live.log`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  };
  document.getElementById('opsLogCloseBtn').onclick = () => window.closeDrawer();

  connect();
}
