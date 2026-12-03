'use strict';

const API = {
  async req(method, url, body) {
    const opt = { method, headers: {} };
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
  importEnv: (cfg, env) => API.req('POST', '/api/env/import' + (env ? '?env=' + encodeURIComponent(env) : ''), cfg),

  testServer: (server, env) => API.req('POST', '/api/servers/test' + (env ? '?env=' + encodeURIComponent(env) : ''), { server }),

  templates: () => API.req('GET', '/api/templates'),
  saveTemplates: templates => API.req('PUT', '/api/templates', { templates }),
  resetTemplates: () => API.req('POST', '/api/templates/reset', {}),

  pickPath: mode => API.req('POST', '/api/system/pick-path?mode=' + encodeURIComponent(mode || 'folder'), {}),

  deploy: payload => API.req('POST', '/api/deploy', payload),
  retryDeploy: payload => API.req('POST', '/api/deploy/retry', payload),
  cancelDeploy: () => API.req('POST', '/api/deploy/cancel', {}),
  currentDeploy: () => API.req('GET', '/api/deploy/current'),

  history: env => API.req('GET', '/api/history' + (env ? '?env=' + encodeURIComponent(env) : '')),
  historyDetail: (id, env) => API.req('GET', '/api/history/' + encodeURIComponent(id) + (env ? '?env=' + encodeURIComponent(env) : '')),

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
  viewingHistory: false,
  selectedNodeKey: '__all__',
  selectedStepId: '',
  logFilter: 'all', // all | error
  logQuery: '',
  taskQuery: '',
  es: null,
  esConnected: false
};

let autoSaveTimer = null;
let pendingSaveTask = null;
let autoSaveSeq = 0;
let inFlightSavePromise = null;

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

// 即时防抖自动保存（450ms），锁定目标环境 ID 并通过序号防覆盖正在编辑的对象引用
function scheduleAutoSave(immediate) {
  if (!state.config) return Promise.resolve();
  const targetEnv = state.activeEnv;
  const seq = ++autoSaveSeq;
  setSaveStatus('saving');
  clearTimeout(autoSaveTimer);

  const runSave = async () => {
    autoSaveTimer = null;
    const p = API.saveEnv(state.config, targetEnv);
    inFlightSavePromise = p;
    try {
      const saved = await p;
      if (state.activeEnv === targetEnv && seq === autoSaveSeq) {
        mergeSavedConfigInPlace(saved);
        setSaveStatus('saved');
        if (typeof refreshSidebarCounts === 'function') refreshSidebarCounts();
      }
    } catch (e) {
      if (state.activeEnv === targetEnv && seq === autoSaveSeq) {
        setSaveStatus('error');
        toast('自动保存失败：' + e.message, 'err');
      }
    } finally {
      if (inFlightSavePromise === p) inFlightSavePromise = null;
    }
  };

  if (immediate) {
    pendingSaveTask = null;
    return runSave();
  }
  pendingSaveTask = runSave;
  autoSaveTimer = setTimeout(() => {
    const fn = pendingSaveTask;
    pendingSaveTask = null;
    if (fn) fn();
  }, 450);
  return Promise.resolve();
}

async function flushAutoSave() {
  if (inFlightSavePromise) {
    try { await inFlightSavePromise; } catch (_) {}
  }
  if (autoSaveTimer) {
    clearTimeout(autoSaveTimer);
    autoSaveTimer = null;
    const fn = pendingSaveTask;
    pendingSaveTask = null;
    if (fn) await fn();
  }
  if (inFlightSavePromise) {
    try { await inFlightSavePromise; } catch (_) {}
  }
}
