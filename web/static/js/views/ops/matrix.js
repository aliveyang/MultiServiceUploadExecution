import { OpsAPI } from '../../core/api.js';
import { openOpsLogViewer } from './log-viewer.js';

const STATE_BADGE = {
  running:   { cls: 'badge-ok', text: '运行中' },
  unhealthy: { cls: 'badge-err', text: '异常' },
  stopped:   { cls: 'badge-warn', text: '已停止' },
  unknown:   { cls: '', text: '未探测' },
};

let statusMap = new Map();
let statusEnvId = '';
let probing = false;

function escHTML(s) {
  return typeof window.esc === 'function' ? window.esc(s) : String(s == null ? '' : s);
}

export function renderOpsMatrix(container) {
  const state = window.state;
  if (state && state.activeEnv !== statusEnvId) {
    statusEnvId = state.activeEnv || '';
    statusMap = new Map();
  }
  const cfg = state && state.config;
  const tasks = (cfg && cfg.tasks) || [];
  const servers = (cfg && cfg.servers) || [];
  const envObj = (state.envs || []).find(e => e.id === state.activeEnv) || { id: state.activeEnv, name: state.activeEnv, level: 'test' };
  const isProd = envObj.level === 'prod';

  const cardsHTML = tasks.map(t => {
    const bound = (t.serverIds || []).map(id => servers.find(s => s.id === id)).filter(Boolean);
    const hasLogs = t.ops && Array.isArray(t.ops.logSources) && t.ops.logSources.length > 0;
    const hasStart = t.ops && t.ops.startCommand;
    const hasStop = t.ops && t.ops.stopCommand;
    const hasRestart = t.ops && t.ops.restartCommand;

    const rows = bound.map(sv => {
      const key = `${t.id}:${sv.id}`;
      const st = statusMap.get(key);
      const badge = STATE_BADGE[(st && st.state) || 'unknown'] || STATE_BADGE.unknown;
      const detail = st ? `${st.detail || ''} (${st.latencyMs || 0}ms)` : '点击上方「刷新状态矩阵」探活';
      return `
        <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;padding:10px 12px;border-radius:8px;background:var(--surface-2);flex-wrap:wrap">
          <div style="min-width:180px">
            <div style="display:flex;align-items:center;gap:8px">
              <strong>${escHTML(sv.name)}</strong>
              <span class="field-hint">${escHTML(sv.host)}</span>
              <span class="badge ${badge.cls}">${badge.text}</span>
            </div>
            <div class="field-hint" style="margin-top:3px;font-size:12px">${escHTML(detail)}</div>
          </div>
          <div style="display:flex;gap:6px;flex-wrap:wrap">
            ${hasLogs ? `<button class="btn btn-sm" data-ops-log="${escHTML(t.id)}" data-srv="${escHTML(sv.id)}">实时日志</button>` : ''}
            ${hasStart ? `<button class="btn btn-sm" data-ops-act="start" data-tid="${escHTML(t.id)}" data-srv="${escHTML(sv.id)}">启动</button>` : ''}
            ${hasRestart ? `<button class="btn btn-sm" data-ops-act="restart" data-tid="${escHTML(t.id)}" data-srv="${escHTML(sv.id)}">重启</button>` : ''}
            ${hasStop ? `<button class="btn btn-sm btn-danger" data-ops-act="stop" data-tid="${escHTML(t.id)}" data-srv="${escHTML(sv.id)}">停止</button>` : ''}
          </div>
        </div>`;
    }).join('');

    return `
      <div class="card" style="padding:16px;display:flex;flex-direction:column;gap:10px">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap">
          <div style="display:flex;align-items:center;gap:8px">
            <strong style="font-size:15px">${escHTML(t.name)}</strong>
            <span class="badge">${bound.length} 台节点</span>
          </div>
          <div style="display:flex;gap:6px">
            ${hasLogs && bound.length > 1 ? `<button class="btn btn-sm" data-ops-log-all="${escHTML(t.id)}">多机聚合日志</button>` : ''}
            <button class="btn btn-ghost btn-sm" data-ops-probe-task="${escHTML(t.id)}">探测此服务</button>
          </div>
        </div>
        ${rows || '<div class="field-hint">该任务未绑定服务器</div>'}
      </div>`;
  }).join('');

  container.innerHTML = `
    <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:14px;flex-wrap:wrap">
      <div class="field-hint">复用任务已配置的健康探活或「运维画像」命令；生产环境停止/重启自动启用口令二次确认</div>
      <button class="btn btn-primary btn-sm" id="opsProbeAllBtn" ${probing ? 'disabled' : ''}>${probing ? '正在并发探活…' : '刷新全部服务状态'}</button>
    </div>
    <div style="display:flex;flex-direction:column;gap:12px">
      ${cardsHTML || '<div class="card" style="padding:28px;text-align:center" class="field-hint">当前环境暂无发布任务，请先在「发布台」添加任务</div>'}
    </div>`;

  const runProbe = async taskIds => {
    probing = true;
    renderOpsMatrix(container);
    try {
      const res = await OpsAPI.status(taskIds ? { taskIds } : {}, state.activeEnv);
      (res.results || []).forEach(r => statusMap.set(`${r.taskId}:${r.serverId}`, r));
    } catch (e) {
      window.toast('探活失败：' + e.message, 'err');
    } finally {
      probing = false;
      renderOpsMatrix(container);
    }
  };

  const probeBtn = container.querySelector('#opsProbeAllBtn');
  if (probeBtn) probeBtn.onclick = () => runProbe(null);

  container.querySelectorAll('[data-ops-probe-task]').forEach(btn => {
    btn.onclick = () => runProbe([btn.dataset.opsProbeTask]);
  });

  container.querySelectorAll('[data-ops-log]').forEach(btn => {
    btn.onclick = () => {
      const task = tasks.find(x => x.id === btn.dataset.opsLog);
      openOpsLogViewer({ task, serverIds: [btn.dataset.srv] });
    };
  });

  container.querySelectorAll('[data-ops-log-all]').forEach(btn => {
    btn.onclick = () => {
      const task = tasks.find(x => x.id === btn.dataset.opsLogAll);
      openOpsLogViewer({ task, serverIds: (task && task.serverIds) || [] });
    };
  });

  container.querySelectorAll('[data-ops-act]').forEach(btn => {
    btn.onclick = async () => {
      const action = btn.dataset.opsAct;
      const taskId = btn.dataset.tid;
      const serverId = btn.dataset.srv;
      let prodConfirm = '';
      if (isProd && (action === 'stop' || action === 'restart')) {
        const input = window.prompt(`生产环境高危操作（${action}）！请输入环境标识 "${envObj.id}" 或 "${envObj.name}" 确认：`);
        if (!input) return;
        prodConfirm = input.trim();
      }
      btn.disabled = true;
      try {
        const res = await OpsAPI.action({ taskId, serverId, action, prodConfirm }, state.activeEnv);
        if (res.ok) {
          window.toast(`执行 ${action} 成功 (${res.durationMs}ms)`, 'ok');
          runProbe([taskId]);
        } else {
          window.toast(`执行 ${action} 失败：${res.error || res.output || '未知错误'}`, 'err');
        }
      } catch (e) {
        window.toast(`操作被拒绝或失败：${e.message}`, 'err');
      } finally {
        btn.disabled = false;
      }
    };
  });
}
