'use strict';

const API = {
  getToken() {
    const meta = document.querySelector('meta[name="ed-token"]');
    return meta ? (meta.getAttribute('content') || '') : '';
  },

  async req(method, url, body) {
    const opt = { method, headers: {} };
    const token = API.getToken();
    if (token) opt.headers['X-EasyDeploy-Token'] = token;
    if (body !== undefined) {
      opt.headers['Content-Type'] = 'application/json';
      opt.body = JSON.stringify(body);
    }
    let res;
    try {
      res = await fetch(url, opt);
    } catch (e) {
      throw new Error('无法连接发布台后端服务');
    }
    const text = await res.text();
    let data = null;
    try { data = text ? JSON.parse(text) : null; } catch (_) { data = null; }
    if (!res.ok) {
      const err = new Error((data && data.error) || text || ('HTTP ' + res.status));
      err.status = res.status;
      err.code = data && data.code;
      err.data = data;
      throw err;
    }
    return data;
  },

  envs: () => API.req('GET', '/api/envs'),
  createEnv: payload => API.req('POST', '/api/envs', payload),
  updateEnvMeta: (id, payload) => API.req('PUT', '/api/envs/' + encodeURIComponent(id), payload),
  deleteEnv: id => API.req('DELETE', '/api/envs/' + encodeURIComponent(id)),
  selectEnv: id => API.req('POST', '/api/envs/' + encodeURIComponent(id) + '/select', {}),

  getEnv: env => API.req('GET', '/api/env' + (env ? '?env=' + encodeURIComponent(env) : '')),
  saveEnv: (cfg, env) => API.req('PUT', '/api/env' + (env ? '?env=' + encodeURIComponent(env) : ''), cfg),
  exportEnv: env => API.req('GET', '/api/env/export' + (env ? '?env=' + encodeURIComponent(env) : '')),
  listSnapshots: env => API.req('GET', '/api/env/snapshots' + (env ? '?env=' + encodeURIComponent(env) : '')),
  restoreSnapshot: (id, env) => API.req('POST', '/api/env/snapshots/' + encodeURIComponent(id) + '/restore' + (env ? '?env=' + encodeURIComponent(env) : ''), {}),
  importEnv: (cfg, env, mode) => {
    const qs = [];
    if (env) qs.push('env=' + encodeURIComponent(env));
    if (mode) qs.push('mode=' + encodeURIComponent(mode));
    return API.req('POST', '/api/env/import' + (qs.length ? '?' + qs.join('&') : ''), cfg);
  },
  syncTasks: (payload, env) => API.req('POST', '/api/env/sync-tasks' + (env ? '?env=' + encodeURIComponent(env) : ''), payload),

  testServer: (server, env) => API.req('POST', '/api/servers/test' + (env ? '?env=' + encodeURIComponent(env) : ''), { server }),
  testAllServers: env => API.req('POST', '/api/servers/test-all' + (env ? '?env=' + encodeURIComponent(env) : ''), {}),
  listServerEnv: (server, env) => API.req('POST', '/api/servers/env/list' + (env ? '?env=' + encodeURIComponent(env) : ''), { server }),
  applyServerEnv: (payload, env) => API.req('POST', '/api/servers/env/apply' + (env ? '?env=' + encodeURIComponent(env) : ''), payload),
  syncServerEnv: (payload, env) => API.req('POST', '/api/servers/env/sync' + (env ? '?env=' + encodeURIComponent(env) : ''), payload),

  templates: () => API.req('GET', '/api/templates'),
  saveTemplates: templates => API.req('PUT', '/api/templates', { templates }),
  resetTemplates: () => API.req('POST', '/api/templates/reset', {}),

  pickPath: mode => API.req('POST', '/api/system/pick-path?mode=' + encodeURIComponent(mode || 'folder'), {}),

  deploy: payload => API.req('POST', '/api/deploy', payload),
  retryDeploy: payload => API.req('POST', '/api/deploy/retry', payload),
  rollbackDeploy: payload => API.req('POST', '/api/deploy/rollback', payload),
  preflightDeploy: payload => API.req('POST', '/api/deploy/preflight', payload),
  canaryContinue: () => API.req('POST', '/api/deploy/canary/continue', {}),
  cancelDeploy: () => API.req('POST', '/api/deploy/cancel', {}),
  currentDeploy: () => API.req('GET', '/api/deploy/current'),

  history: (env, params) => {
    const qs = [];
    if (env) qs.push('env=' + encodeURIComponent(env));
    if (params && params.status) qs.push('status=' + encodeURIComponent(params.status));
    if (params && params.q) qs.push('q=' + encodeURIComponent(params.q));
    return API.req('GET', '/api/history' + (qs.length ? '?' + qs.join('&') : ''));
  },
  historyDetail: (id, env) => API.req('GET', '/api/history/' + encodeURIComponent(id) + (env ? '?env=' + encodeURIComponent(env) : '')),
  historyExportUrl: (id, env) => '/api/history/' + encodeURIComponent(id) + '/export' + (env ? '?env=' + encodeURIComponent(env) : ''),

  settings: () => API.req('GET', '/api/settings'),
  saveSettings: st => API.req('POST', '/api/settings', st)
};

const state = {
  ready: false,
  envs: [],
  activeEnv: 'default',
  config: null,
  templates: [],
  settings: null,
  theme: 'light',
  saveStatus: 'saved', // saved | saving | error
  selectedTaskIds: [],
  activePresetId: '',
  history: [],
  historyDetail: null,
  run: null,
  runLogs: {},        // nodeKey -> StepLogPayload[]
  runProgress: {},    // nodeKey:stepId -> StepProgressPayload
  runTruncated: {},   // nodeKey -> true
  viewingHistory: false,
  selectedNodeKey: '__all__',
  selectedStepId: '',
  logFilter: 'all', // all | error
  logQuery: '',
  taskQuery: '',
  taskCategoryFilter: '',
  taskTagFilter: '',
  historyStatusFilter: '',
  historyQuery: '',
  es: null,
  esConnected: false
};

let autoSaveTimer = null;
let pendingSaveItem = null;
let autoSaveSeq = 0;
let inFlightSavePromise = null;
let queuedSaveAfterFlight = null;

function setSaveStatus(status) {
  state.saveStatus = status;
  const el = document.getElementById('saveStatusPill');
  if (!el) return;
  el.className = 'save-pill' + (status === 'saving' ? ' is-saving' : status === 'error' ? ' is-err' : '');
  el.textContent = status === 'saving' ? '正在保存…' : status === 'error' ? '保存失败' : '已自动保存';
}

function mergeSavedConfigInPlace(saved) {
  if (!state.config || !saved) return;
  state.config.meta = saved.meta;
  if (saved.revision !== undefined) {
    state.config.revision = saved.revision;
  }
  if (saved.variables !== undefined) {
    state.config.variables = saved.variables || {};
  }
  if (saved.secretVarKeys !== undefined) {
    state.config.secretVarKeys = saved.secretVarKeys || [];
  }
  if (Array.isArray(saved.servers) && Array.isArray(state.config.servers)) {
    const savedMap = new Map(saved.servers.map(s => [s.id, s]));
    state.config.servers.forEach(localSrv => {
      const sv = savedMap.get(localSrv.id);
      if (!sv) return;
      if (sv.password === '******' && localSrv.password) localSrv.password = '******';
      if (sv.passphrase === '******' && localSrv.passphrase) localSrv.passphrase = '******';
    });
  }
}

async function executeSerializedSave(targetEnv, seq, snapshot) {
  if (inFlightSavePromise) {
    queuedSaveAfterFlight = { targetEnv, seq, snapshot };
    return inFlightSavePromise;
  }

  const runLoop = async (envId, curSeq, curSnap) => {
    let curEnv = envId;
    let s = curSeq;
    let snap = curSnap;
    while (true) {
      try {
        const saved = await API.saveEnv(snap, curEnv);
        if (saved && saved.revision !== undefined) {
          if (state.activeEnv === curEnv && state.config) {
            state.config.revision = saved.revision;
          }
          if (queuedSaveAfterFlight && queuedSaveAfterFlight.targetEnv === curEnv && queuedSaveAfterFlight.snapshot) {
            queuedSaveAfterFlight.snapshot.revision = saved.revision;
          }
        }
        if (state.activeEnv === curEnv && s === autoSaveSeq && !queuedSaveAfterFlight) {
          mergeSavedConfigInPlace(saved);
          setSaveStatus('saved');
          if (typeof refreshSidebarCounts === 'function') refreshSidebarCounts();
        }
      } catch (e) {
        if (state.activeEnv === curEnv && s === autoSaveSeq && !queuedSaveAfterFlight) {
          setSaveStatus('error');
          if (e.status === 409 && e.code === 'revision_conflict') {
            toast('配置已在其他标签页更新（版本冲突），请刷新页面后再编辑', 'err');
          } else if (e.status === 409) {
            toast('部署执行中，暂不允许保存配置修改', 'err');
          } else {
            toast('自动保存失败：' + e.message, 'err');
          }
        }
      }
      if (!queuedSaveAfterFlight) break;
      const next = queuedSaveAfterFlight;
      queuedSaveAfterFlight = null;
      curEnv = next.targetEnv;
      s = next.seq;
      snap = next.snapshot;
    }
  };

  const p = runLoop(targetEnv, seq, snapshot).finally(() => {
    if (inFlightSavePromise === p) inFlightSavePromise = null;
  });
  inFlightSavePromise = p;
  return p;
}

// 即时防抖自动保存（450ms），锁定入队快照并严格串行排队防止并发/切环境乱序覆盖
function scheduleAutoSave(immediate) {
  if (!state.config) return Promise.resolve();
  const targetEnv = state.activeEnv;
  const seq = ++autoSaveSeq;
  const snapshot = JSON.parse(JSON.stringify(state.config));
  setSaveStatus('saving');
  clearTimeout(autoSaveTimer);

  if (immediate) {
    autoSaveTimer = null;
    pendingSaveItem = null;
    return executeSerializedSave(targetEnv, seq, snapshot);
  }
  pendingSaveItem = { targetEnv, seq, snapshot };
  autoSaveTimer = setTimeout(() => {
    autoSaveTimer = null;
    const item = pendingSaveItem;
    pendingSaveItem = null;
    if (item) executeSerializedSave(item.targetEnv, item.seq, item.snapshot);
  }, 450);
  return Promise.resolve();
}

async function flushAutoSave() {
  while (autoSaveTimer || inFlightSavePromise) {
    if (autoSaveTimer) {
      clearTimeout(autoSaveTimer);
      autoSaveTimer = null;
      const item = pendingSaveItem;
      pendingSaveItem = null;
      if (item) {
        await executeSerializedSave(item.targetEnv, item.seq, item.snapshot);
      }
    }
    if (inFlightSavePromise) {
      try { await inFlightSavePromise; } catch (_) {}
    }
  }
}
