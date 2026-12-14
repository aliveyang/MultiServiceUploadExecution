import { OpsAPI } from '../../core/api.js';

let pulseList = [];
let pulseEnvId = '';
let loading = false;
let portFilter = '';

function escHTML(s) {
  return typeof window.esc === 'function' ? window.esc(s) : String(s == null ? '' : s);
}

function barColor(pct) {
  if (pct >= 95) return '#ef4444';
  if (pct >= 85) return '#f59e0b';
  return '#10b981';
}

function buildPulseCardsHTML() {
  const kw = portFilter.trim().toLowerCase();
  const cards = pulseList.map(p => {
    if (!p.ok) {
      return `<div class="card" style="padding:14px">
        <div style="display:flex;justify-content:space-between;align-items:center">
          <strong>${escHTML(p.serverName)} (${escHTML(p.serverHost)})</strong>
          <span class="badge badge-err">连接失败</span>
        </div>
        <div class="field-hint" style="margin-top:6px;color:var(--danger,#ef4444)">${escHTML(p.error || '未知错误')}</div>
      </div>`;
    }
    const disksHTML = (p.disks || []).map(d => `
      <div style="display:flex;align-items:center;gap:8px;font-size:12px">
        <span style="min-width:90px;font-family:var(--mono,monospace)">${escHTML(d.mount)}</span>
        <div style="flex:1;height:6px;background:var(--surface-2);border-radius:999px;overflow:hidden">
          <div style="width:${Math.min(100, d.usePercent || 0)}%;height:100%;background:${barColor(d.usePercent || 0)}"></div>
        </div>
        <span style="min-width:110px;text-align:right">${escHTML(d.used)} / ${escHTML(d.total)} (${d.usePercent}%)</span>
      </div>`).join('');

    const ports = (p.listeningPorts || []).filter(pt =>
      !kw || (pt.port || '').includes(kw) || (pt.address || '').toLowerCase().includes(kw) || (pt.process || '').toLowerCase().includes(kw)
    );
    const portsHTML = ports.length
      ? `<div style="display:flex;flex-wrap:wrap;gap:6px;margin-top:6px">${ports.map(pt =>
          `<span class="badge" title="${escHTML(pt.process || '')}" style="font-family:var(--mono,monospace)">:${escHTML(pt.port || pt.address)} ${pt.process ? escHTML(pt.process.slice(0, 28)) : ''}</span>`
        ).join('')}</div>`
      : '<div class="field-hint" style="font-size:12px">无匹配监听端口</div>';

    return `
      <div class="card" style="padding:16px;display:flex;flex-direction:column;gap:10px">
        <div style="display:flex;justify-content:space-between;align-items:center;flex-wrap:wrap;gap:8px">
          <div>
            <strong>${escHTML(p.serverName)}</strong>
            <span class="field-hint" style="margin-left:6px">${escHTML(p.serverHost)} · ${escHTML(p.os || 'Linux')}</span>
          </div>
          <div style="display:flex;gap:8px;align-items:center;font-size:12px">
            <span class="badge badge-ok">${p.latencyMs}ms</span>
            <span class="field-hint">Load: ${escHTML(p.loadAvg || '-')} · ${p.cpuCores || '?'}C · ${escHTML(p.uptime || '')}</span>
          </div>
        </div>
        <div style="display:flex;align-items:center;gap:8px;font-size:12px">
          <span style="min-width:90px">内存使用</span>
          <div style="flex:1;height:6px;background:var(--surface-2);border-radius:999px;overflow:hidden">
            <div style="width:${Math.min(100, p.memPercent || 0)}%;height:100%;background:${barColor(p.memPercent || 0)}"></div>
          </div>
          <span style="min-width:110px;text-align:right">${p.memUsedMB || 0} / ${p.memTotalMB || 0} MB (${p.memPercent || 0}%)</span>
        </div>
        ${disksHTML}
        <div style="border-top:1px solid var(--border);padding-top:8px">
          <div class="field-hint" style="font-size:12px">监听端口 (${ports.length})</div>
          ${portsHTML}
        </div>
      </div>`;
  }).join('');

  return cards || '<div class="card" style="padding:28px;text-align:center"><span class="field-hint">点击右上角按钮，通过复用 SSH 连接单次采集全部主机的 CPU、内存、磁盘与监听端口</span></div>';
}

export function renderHostPulse(container) {
  const state = window.state;
  if (state && state.activeEnv !== pulseEnvId) {
    pulseEnvId = state.activeEnv || '';
    pulseList = [];
  }
  const servers = (state && state.config && state.config.servers) || [];

  container.innerHTML = `
    <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;margin-bottom:14px;flex-wrap:wrap">
      <input class="input" id="opsPortFilter" value="${escHTML(portFilter)}" placeholder="按端口号或进程名过滤监听端口…" style="max-width:280px">
      <button class="btn btn-primary btn-sm" id="opsPulseRunBtn" ${loading || !servers.length ? 'disabled' : ''}>${loading ? '正在并发巡检…' : `一键巡检全部主机 (${servers.length} 台)`}</button>
    </div>
    <div id="opsPulseList" style="display:flex;flex-direction:column;gap:12px">
      ${buildPulseCardsHTML()}
    </div>`;

  const listEl = container.querySelector('#opsPulseList');
  const filterEl = container.querySelector('#opsPortFilter');
  if (filterEl && listEl) {
    filterEl.oninput = () => {
      portFilter = filterEl.value;
      listEl.innerHTML = buildPulseCardsHTML();
    };
  }
  const runBtn = container.querySelector('#opsPulseRunBtn');
  if (runBtn) {
    runBtn.onclick = async () => {
      loading = true;
      renderHostPulse(container);
      try {
        const res = await OpsAPI.hostPulse({}, state.activeEnv);
        pulseList = res.results || [];
      } catch (e) {
        window.toast('主机巡检失败：' + e.message, 'err');
      } finally {
        loading = false;
        renderHostPulse(container);
      }
    };
  }
}
