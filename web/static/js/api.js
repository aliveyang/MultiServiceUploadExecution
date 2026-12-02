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
  keys: env => API.req('GET', '/api/keys' + (env ? '?env=' + encodeURIComponent(env) : '')),
  importKey: (payload, env) => API.req('POST', '/api/keys' + (env ? '?env=' + encodeURIComponent(env) : ''), payload),
  deleteKey: (id, env) => API.req('DELETE', '/api/keys?id=' + encodeURIComponent(id) + (env ? '&env=' + encodeURIComponent(env) : '')),

  detectProject: path => API.req('POST', '/api/project/detect', { path }),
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
  keys: [],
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
  es: null,
  esConnected: false
};

let autoSaveTimer = null;
let pendingSaveTask = null;

function setSaveStatus(status) {
  state.saveStatus = status;
  const el = document.getElementById('saveStatusPill');
  if (!el) return;
  el.className = 'save-pill' + (status === 'saving' ? ' is-saving' : status === 'error' ? ' is-err' : '');
  el.textContent = status === 'saving' ? '正在保存…' : status === 'error' ? '保存失败' : '已自动保存';
}

// 即时防抖自动保存（450ms），锁定目标环境 ID 避免切换环境时跨环境串写
function scheduleAutoSave(immediate) {
  if (!state.config) return;
  const targetEnv = state.activeEnv;
  const snapshot = state.config;
  setSaveStatus('saving');
  clearTimeout(autoSaveTimer);

  const runSave = async () => {
    autoSaveTimer = null;
    try {
      const saved = await API.saveEnv(snapshot, targetEnv);
      if (state.activeEnv === targetEnv) {
        state.config = saved;
        setSaveStatus('saved');
        if (typeof refreshSidebarCounts === 'function') refreshSidebarCounts();
      }
    } catch (e) {
      if (state.activeEnv === targetEnv) {
        setSaveStatus('error');
        toast('自动保存失败：' + e.message, 'err');
      }
    }
  };

  if (immediate) {
    pendingSaveTask = runSave;
    return runSave().finally(() => { pendingSaveTask = null; });
  }
  pendingSaveTask = runSave;
  autoSaveTimer = setTimeout(() => {
    const fn = pendingSaveTask;
    pendingSaveTask = null;
    if (fn) fn();
  }, 450);
}

async function flushAutoSave() {
  if (autoSaveTimer) {
    clearTimeout(autoSaveTimer);
    autoSaveTimer = null;
    const fn = pendingSaveTask;
    pendingSaveTask = null;
    if (fn) await fn();
  }
}
