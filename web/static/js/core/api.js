// 原生 ES Module：统一后端 API 客户端（自动携带启动级随机 X-EasyDeploy-Token）

export function getSessionToken() {
  const meta = document.querySelector('meta[name="ed-token"]');
  return meta ? (meta.getAttribute('content') || '') : '';
}

export async function apiRequest(method, url, body) {
  const opt = { method, headers: {} };
  const token = getSessionToken();
  if (token) opt.headers['X-EasyDeploy-Token'] = token;
  if (body !== undefined) {
    opt.headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(url, opt);
  } catch (_) {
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
}

export const OpsAPI = {
  snapshots: env => apiRequest('GET', '/api/env/snapshots' + (env ? '?env=' + encodeURIComponent(env) : '')),
  restoreSnapshot: (id, env) => apiRequest('POST', '/api/env/snapshots/' + encodeURIComponent(id) + '/restore' + (env ? '?env=' + encodeURIComponent(env) : ''), {}),

  status: (payload, env) => apiRequest('POST', '/api/ops/status' + (env ? '?env=' + encodeURIComponent(env) : ''), payload || {}),
  action: (payload, env) => apiRequest('POST', '/api/ops/action' + (env ? '?env=' + encodeURIComponent(env) : ''), payload || {}),
  hostPulse: (payload, env) => apiRequest('POST', '/api/ops/host-pulse' + (env ? '?env=' + encodeURIComponent(env) : ''), payload || {}),

  logStreamURL({ env, taskId, serverIds, sourceId }) {
    const qs = new URLSearchParams();
    if (env) qs.set('env', env);
    if (taskId) qs.set('taskId', taskId);
    if (Array.isArray(serverIds) && serverIds.length) qs.set('serverIds', serverIds.join(','));
    else if (typeof serverIds === 'string' && serverIds) qs.set('serverIds', serverIds);
    if (sourceId) qs.set('sourceId', sourceId);
    const token = getSessionToken();
    if (token) qs.set('token', token);
    return '/api/ops/logs/stream?' + qs.toString();
  },
};
