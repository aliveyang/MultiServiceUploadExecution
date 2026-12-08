'use strict';

function renderServersView(root) {
  const cfg = state.config || { servers: [], tasks: [] };
  const servers = cfg.servers || [];
  const tasks = cfg.tasks || [];

  const cards = servers.map(s => {
    const refs = tasks.filter(t => (t.serverIds || []).includes(s.id)).map(t => t.name);
    const noAuth = !s.password && !s.privateKeyPath;
    const authBadge = noAuth
      ? `<span class="badge badge-danger">待补填密码/私钥</span>`
      : `<span class="badge badge-ok">${s.authType === 'key' || s.privateKeyPath ? '私钥认证' : '密码认证'}${s.hostKeyFingerprint ? ' · 已锁指纹' : ''}</span>`;

    const latBadge = s._lastLatencyMs != null ? `<span class="badge badge-ok num">${s._lastLatencyMs}ms</span>` : '';
    const diskBadge = s._diskUsage ? `<span class="badge num">磁盘 ${esc(s._diskUsage)}</span>` : '';
    const errBadge = s._lastProbeError ? `<span class="badge badge-danger" title="${esc(s._lastProbeError)}">巡检异常</span>` : '';
    const jumpSrv = s.jumpServerId ? servers.find(x => x.id === s.jumpServerId) : null;
    const jumpBadge = jumpSrv ? `<span class="badge badge-primary">经跳板: ${esc(jumpSrv.name)}</span>` : '';

    return `
      <div class="card srv-card">
        <div class="srv-card-hd">
          <div>
            <div style="font-size:15px;font-weight:600">${esc(s.name)}</div>
            <div class="mono field-hint num" style="margin-top:2px">${esc(s.username)}@${esc(s.host)}:${s.port || 22}</div>
          </div>
          <div style="display:flex;gap:6px;align-items:center;flex-wrap:wrap;justify-content:flex-end">
            ${latBadge}
            ${diskBadge}
            ${errBadge}
            ${jumpBadge}
            ${authBadge}
          </div>
        </div>
        <div class="field-hint">${refs.length ? '关联任务：' + esc(refs.join('、')) : '尚未绑定到任何发布任务'}</div>
        ${s._osInfo ? `<div class="field-hint mono">${esc(s._osInfo)}${s._diskAvail ? ` · 根分区可用 ${esc(s._diskAvail)}` : ''}</div>` : ''}
        ${s.note ? `<div class="field-hint">${esc(s.note)}</div>` : ''}
        <div class="srv-card-ft">
          <button class="btn btn-sm" data-srv-test="${esc(s.id)}">测试连通</button>
          <div style="display:flex;gap:6px">
            <button class="btn btn-sm" data-srv-edit="${esc(s.id)}">编辑</button>
            <button class="btn btn-ghost btn-sm" data-srv-del="${esc(s.id)}" title="删除">${IC.trash}</button>
          </div>
        </div>
      </div>`;
  }).join('');

  root.innerHTML = `
    <div class="page">
      <div class="page-head">
        <div>
          <h1 class="page-title">服务器池</h1>
          <div class="page-sub">内网服务器统一录入，发布任务按需勾选复用，告别重复填写 IP 和密码</div>
        </div>
        <div class="page-actions">
          ${servers.length ? `<button class="btn" id="testAllServersBtn">${IC.refresh} 一键全部测通</button>` : ''}
          <button class="btn btn-primary" id="newServerBtn">${IC.plus} 添加服务器</button>
        </div>
      </div>
      ${servers.length
        ? `<div class="srv-grid">${cards}</div>`
        : `<div class="card" style="padding:32px;text-align:center">
             <div style="font-weight:600;margin-bottom:6px">当前环境还没有服务器</div>
             <div class="field-hint" style="margin-bottom:14px">点击右上角「添加服务器」，录入你的测试机或生产机连接信息。</div>
             <button class="btn btn-primary" id="emptyNewSrvBtn">${IC.plus} 添加第一台服务器</button>
           </div>`}
    </div>`;

  const bindAdd = () => openServerDrawer(null);
  document.getElementById('newServerBtn').onclick = bindAdd;
  const emptyBtn = document.getElementById('emptyNewSrvBtn');
  if (emptyBtn) emptyBtn.onclick = bindAdd;

  const testAllBtn = document.getElementById('testAllServersBtn');
  if (testAllBtn) {
    testAllBtn.onclick = async () => {
      testAllBtn.disabled = true;
      testAllBtn.textContent = '巡检中…';
      try {
        const res = await API.testAllServers(state.activeEnv);
        const list = (res && res.results) || [];
        let okCnt = 0, fpAdded = false;
        list.forEach(item => {
          const srv = servers.find(x => x.id === item.serverId);
          if (!srv) return;
          if (item.ok) {
            okCnt++;
            srv._lastLatencyMs = item.latencyMs;
            srv._osInfo = item.osInfo || '';
            srv._diskUsage = item.diskUsage || '';
            srv._diskAvail = item.diskAvail || '';
            srv._lastProbeError = '';
            if (item.fingerprint && !srv.hostKeyFingerprint) {
              srv.hostKeyFingerprint = item.fingerprint;
              fpAdded = true;
            }
          } else {
            srv._lastProbeError = item.error || '连接失败';
          }
        });
        if (fpAdded) scheduleAutoSave();
        toast(`巡检完成：${okCnt}/${list.length} 台服务器连通正常`, okCnt === list.length ? 'ok' : 'err');
        renderCurrentView();
      } catch (e) {
        toast('批量测通失败：' + e.message, 'err');
      } finally {
        testAllBtn.disabled = false;
        testAllBtn.innerHTML = `${IC.refresh} 一键全部测通`;
      }
    };
  }

  root.querySelectorAll('[data-srv-edit]').forEach(el => {
    el.onclick = () => {
      const srv = servers.find(x => x.id === el.dataset.srvEdit);
      if (srv) openServerDrawer(srv);
    };
  });

  root.querySelectorAll('[data-srv-test]').forEach(el => {
    el.onclick = async () => {
      const srv = servers.find(x => x.id === el.dataset.srvTest);
      if (!srv) return;
      el.disabled = true;
      el.textContent = '探测中…';
      try {
        const res = await API.testServer(srv, state.activeEnv);
        if (res.ok) {
          srv._lastLatencyMs = res.latencyMs;
          srv._osInfo = res.osInfo || '';
          srv._diskUsage = res.diskUsage || '';
          srv._diskAvail = res.diskAvail || '';
          srv._lastProbeError = '';
          toast(`连通成功（延迟 ${res.latencyMs}ms）`, 'ok');
          if (res.fingerprint && !srv.hostKeyFingerprint) {
            srv.hostKeyFingerprint = res.fingerprint;
            scheduleAutoSave();
          }
          renderCurrentView();
        } else {
          toast('连接失败：' + res.error, 'err');
        }
      } catch (e) {
        toast('测通异常：' + e.message, 'err');
      } finally {
        el.disabled = false;
        el.textContent = '测试连通';
      }
    };
  });

  root.querySelectorAll('[data-srv-del]').forEach(el => {
    el.onclick = async () => {
      const srv = servers.find(x => x.id === el.dataset.srvDel);
      if (!srv) return;
      const ok = await confirmDialog('移除服务器', `确定移除服务器「${srv.name} (${srv.host})」吗？`, '确认移除', true);
      if (!ok) return;
      state.config.servers = servers.filter(x => x.id !== srv.id);
      state.config.servers.forEach(x => {
        if (x.jumpServerId === srv.id) x.jumpServerId = '';
      });
      (state.config.tasks || []).forEach(t => {
        t.serverIds = (t.serverIds || []).filter(id => id !== srv.id);
      });
      scheduleAutoSave(true);
      renderCurrentView();
    };
  });
}

const ENV_KEY_RE = /^[A-Za-z_][A-Za-z0-9_]*$/;
const ENV_RESERVED_KEYS = new Set(['__EASYDEPLOY_SKIP_MANAGED_ENV', '__f']);
const ENV_SENSITIVE_MARKERS = ['PASS', 'SECRET', 'TOKEN', 'AUTH', 'CREDENTIAL', 'PRIVATE', 'CERT', 'SIGNING', 'APIKEY', '_KEY', 'KEY_'];

function isSensitiveEnvName(key) {
  const upper = String(key || '').trim().toUpperCase();
  if (!upper || upper === 'PWD' || upper === 'OLDPWD') return false;
  if (upper === 'KEY' || upper.endsWith('KEY')) return true;
  return ENV_SENSITIVE_MARKERS.some(m => upper.includes(m));
}

function validateClientEnvKey(key) {
  if (!ENV_KEY_RE.test(key)) return '仅支持字母、数字与下划线，且不能以数字开头';
  if (ENV_RESERVED_KEYS.has(key)) return '内部保留变量名，禁止使用';
  return '';
}

function openServerDrawer(existing) {
  const isNew = !existing;
  const srv = existing ? JSON.parse(JSON.stringify(existing)) : {
    id: uid('srv'),
    name: '',
    host: '',
    port: 22,
    username: 'root',
    authType: 'password',
    password: '',
    privateKeyPath: '',
    passphrase: '',
    connectTimeout: 15,
    hostKeyFingerprint: '',
    note: ''
  };

  openDrawer(
    isNew ? '添加服务器' : `编辑服务器：${srv.name}`,
    '密码与私钥仅存于本机配置文件中，支持 ${ENV_VAR} 环境变量引用；环境变量Tab直连远端实时读写',
    `<div class="drawer-tabs" role="tablist">
       <button type="button" class="drawer-tab is-active" id="sdTabBasic">基本信息</button>
       <button type="button" class="drawer-tab" id="sdTabEnv">
         <span>环境变量</span>
         <span class="badge badge-warn num" id="sdTabEnvBadge" hidden>0</span>
       </button>
     </div>
     <div id="sdBasicPanel" style="display:flex;flex-direction:column;gap:16px">
       <div class="grid-2">
         <div class="field"><label>显示名称</label><input class="input" id="sdName" value="${esc(srv.name)}" placeholder="例如 内网测试机-01"></div>
         <div class="field"><label>备注（可选）</label><input class="input" id="sdNote" value="${esc(srv.note || '')}" placeholder="例如 跑 Java 后端与网关"></div>
       </div>
       <div style="display:grid;grid-template-columns:1fr 110px 1fr;gap:12px">
         <div class="field"><label>IP 或主机名</label><input class="input mono" id="sdHost" value="${esc(srv.host)}" placeholder="192.168.1.100"></div>
         <div class="field"><label>SSH 端口</label><input class="input mono" id="sdPort" type="number" value="${srv.port || 22}"></div>
         <div class="field"><label>登录用户名</label><input class="input mono" id="sdUser" value="${esc(srv.username || 'root')}"></div>
       </div>
       <div class="field">
         <label>认证方式</label>
         <div style="display:flex;gap:8px">
           <button type="button" class="preset-chip${srv.authType !== 'key' ? ' is-active' : ''}" id="sdAuthPwd">密码登录</button>
           <button type="button" class="preset-chip${srv.authType === 'key' ? ' is-active' : ''}" id="sdAuthKey">SSH 私钥登录</button>
         </div>
       </div>
       <div id="sdPwdBox" class="field" ${srv.authType === 'key' ? 'hidden' : ''}>
         <label>登录密码${srv.password === '******' ? '（已配置，留空或保持 ****** 不变）' : ''}</label>
         <input class="input mono" id="sdPass" type="password" value="${esc(srv.password || '')}" placeholder="输入服务器密码或 ${'${ENV_PASS}'}">
       </div>
       <div id="sdKeyBox" style="display:flex;flex-direction:column;gap:10px" ${srv.authType !== 'key' ? 'hidden' : ''}>
         <div class="field">
           <label>私钥路径</label>
           <input class="input mono" id="sdKeyPath" value="${esc(srv.privateKeyPath || '')}" placeholder="例如 ~/.ssh/id_ed25519 或本地私钥绝对路径">
         </div>
         <div class="field">
           <label>私钥口令${srv.passphrase === '******' ? '（已配置，留空或保持 ****** 不变）' : '（无口令可留空）'}</label>
           <input class="input mono" id="sdPassphrase" type="password" value="${esc(srv.passphrase || '')}">
         </div>
       </div>
       <details class="step-adv">
         <summary>高级安全选项（SSH 跳板机、主机指纹校验、连接超时）</summary>
         <div style="display:flex;flex-direction:column;gap:10px;margin-top:10px">
           <div class="field">
             <label>SSH 跳板机（可选，先连接跳板机再转发到目标机）</label>
             <select class="select" id="sdJump">
               <option value="">直连目标服务器（不使用跳板机）</option>
               ${((state.config && state.config.servers) || [])
                 .filter(x => x.id !== srv.id)
                 .map(x => `<option value="${esc(x.id)}"${srv.jumpServerId === x.id ? ' selected' : ''}>${esc(x.name)} (${esc(x.host)})</option>`)
                 .join('')}
             </select>
           </div>
           <div class="grid-2">
             <div class="field">
               <label>SHA256 主机指纹（可选，测通可自动获取）</label>
               <input class="input mono" id="sdFp" value="${esc(srv.hostKeyFingerprint || '')}" placeholder="SHA256:...">
             </div>
             <div class="field">
               <label>连接超时（秒）</label>
               <input class="input" id="sdTimeout" type="number" value="${srv.connectTimeout || 15}">
             </div>
           </div>
         </div>
       </details>
       <div id="sdProbeResult" class="field-hint"></div>
     </div>
     <div id="sdEnvPanel" class="env-panel" hidden></div>`,
    `<button class="btn" id="sdTestBtn" style="margin-right:auto">测试连通性</button>
     <button class="btn" id="sdCancelBtn">取消</button>
     <button class="btn btn-primary" id="sdSaveBtn">保存服务器</button>`
  );

  let authType = srv.authType === 'key' ? 'key' : 'password';
  const pwdBtn = document.getElementById('sdAuthPwd');
  const keyBtn = document.getElementById('sdAuthKey');
  const pwdBox = document.getElementById('sdPwdBox');
  const keyBox = document.getElementById('sdKeyBox');

  const switchAuth = type => {
    authType = type;
    pwdBtn.classList.toggle('is-active', type === 'password');
    keyBtn.classList.toggle('is-active', type === 'key');
    pwdBox.hidden = type !== 'password';
    keyBox.hidden = type !== 'key';
  };
  pwdBtn.onclick = () => switchAuth('password');
  keyBtn.onclick = () => switchAuth('key');

  const collect = () => {
    const isKey = authType === 'key';
    let pwdVal = isKey ? '' : document.getElementById('sdPass').value;
    if (!isKey && existing && existing.password === '******' && pwdVal === '') {
      pwdVal = '******';
    }
    let ppVal = isKey ? document.getElementById('sdPassphrase').value : '';
    if (isKey && existing && existing.passphrase === '******' && ppVal === '') {
      ppVal = '******';
    }
    return {
      id: srv.id,
      name: document.getElementById('sdName').value.trim() || document.getElementById('sdHost').value.trim(),
      note: document.getElementById('sdNote').value.trim(),
      host: document.getElementById('sdHost').value.trim(),
      port: parseInt(document.getElementById('sdPort').value, 10) || 22,
      username: document.getElementById('sdUser').value.trim() || 'root',
      authType,
      password: pwdVal,
      privateKeyPath: isKey ? document.getElementById('sdKeyPath').value.trim() : '',
      passphrase: ppVal,
      jumpServerId: (document.getElementById('sdJump') && document.getElementById('sdJump').value) || '',
      hostKeyFingerprint: document.getElementById('sdFp').value.trim(),
      connectTimeout: parseInt(document.getElementById('sdTimeout').value, 10) || 15
    };
  };

  // --- 环境变量 Tab 状态管理（仅保存在抽屉内存，提交直接作用于远端） ---
  const drawerEl = document.getElementById('drawer');
  const basicPanel = document.getElementById('sdBasicPanel');
  const envPanel = document.getElementById('sdEnvPanel');
  const tabBasic = document.getElementById('sdTabBasic');
  const tabEnv = document.getElementById('sdTabEnv');
  const tabEnvBadge = document.getElementById('sdTabEnvBadge');

  const envState = {
    activeTab: 'basic',
    loadSeq: 0,
    applySeq: 0,
    loading: false,
    applying: false,
    deploying: false,
    error: '',
    loadedSig: '',
    snapshot: null,
    filter: 'all', // all | managed | dirty
    query: '',
    adding: false,
    newKey: '',
    newVal: '',
    newErr: '',
    draftSet: Object.create(null),
    draftUnset: new Set(),
    draftRemove: new Set(),
    revealed: new Set()
  };

  const isDrawerAlive = () => !drawerEl.hidden && document.body.contains(envPanel);

  const buildConnSignature = s => [
    s.host, s.port, s.username, s.authType, s.privateKeyPath, s.password, s.passphrase, s.hostKeyFingerprint, s.jumpServerId || ''
  ].join('\0');

  const hasValidConnFields = s => Boolean(s.host && s.username && (s.password || s.privateKeyPath));

  const getBaseItemMap = () => {
    const map = new Map();
    if (envState.snapshot && Array.isArray(envState.snapshot.items)) {
      envState.snapshot.items.forEach(it => map.set(it.key, it));
    }
    return map;
  };

  const computePendingDiff = () => {
    const baseMap = getBaseItemMap();
    const setMap = Object.create(null);
    const unsetList = [];
    const removeList = [];
    const summaryLines = [];

    Object.keys(envState.draftSet).forEach(k => {
      const val = envState.draftSet[k];
      const base = baseMap.get(k);
      if (base && base.source !== 'managed_unset' && val === base.value) {
        return;
      }
      setMap[k] = val;
      if (!base) {
        summaryLines.push(`+ 新增 ${k}`);
      } else if (base.source === 'managed_unset') {
        summaryLines.push(`~ 启用并设置 ${k}`);
      } else {
        summaryLines.push(`~ 修改 ${k}`);
      }
    });

    envState.draftUnset.forEach(k => {
      const base = baseMap.get(k);
      if (base && base.source !== 'managed_unset' && !base.protected) {
        unsetList.push(k);
        summaryLines.push(`- 屏蔽 ${k}`);
      }
    });

    envState.draftRemove.forEach(k => {
      const base = baseMap.get(k);
      if (base && (base.source === 'managed_add' || base.source === 'managed_override' || base.source === 'managed_unset')) {
        removeList.push(k);
        if (base.source === 'managed_override') {
          summaryLines.push(`↺ 恢复继承 ${k}`);
        } else if (base.source === 'managed_unset') {
          summaryLines.push(`↺ 取消屏蔽 ${k}`);
        } else {
          summaryLines.push(`× 删除托管 ${k}`);
        }
      }
    });

    const total = Object.keys(setMap).length + unsetList.length + removeList.length;
    return { setMap, unsetList, removeList, total, summaryLines };
  };

  const resetDrafts = () => {
    envState.draftSet = Object.create(null);
    envState.draftUnset.clear();
    envState.draftRemove.clear();
  };

  const updateTabBadge = () => {
    const diff = computePendingDiff();
    if (diff.total > 0) {
      tabEnvBadge.textContent = String(diff.total);
      tabEnvBadge.hidden = false;
    } else {
      tabEnvBadge.hidden = true;
    }
    return diff;
  };

  const updateApplyBarOnly = () => {
    const diff = updateTabBadge();
    const countEl = document.getElementById('envPendingSummary');
    const discardBtn = document.getElementById('envDiscardBtn');
    const applyBtn = document.getElementById('envApplyBtn');
    if (countEl) {
      countEl.textContent = diff.total > 0
        ? `待提交 ${diff.total} 项变更（新增/修改 ${Object.keys(diff.setMap).length} · 屏蔽 ${diff.unsetList.length} · 移除/恢复 ${diff.removeList.length}）`
        : '当前无未提交修改';
    }
    if (discardBtn) discardBtn.disabled = diff.total === 0 || envState.applying;
    if (applyBtn) {
      applyBtn.disabled = diff.total === 0 || envState.applying || envState.deploying;
      applyBtn.textContent = envState.applying ? '正在写入远端…' : (diff.total > 0 ? `应用到远端 (${diff.total})` : '应用到远端');
    }
  };

  const buildRenderRows = () => {
    const baseMap = getBaseItemMap();
    const rows = [];
    const seen = new Set();

    baseMap.forEach((base, k) => {
      seen.add(k);
      const isSet = Object.prototype.hasOwnProperty.call(envState.draftSet, k);
      const isUnset = envState.draftUnset.has(k);
      const isRemove = envState.draftRemove.has(k);

      let effSource = base.source;
      let effValue = base.value;
      let dirty = false;
      let dirtyLabel = '';

      if (isSet) {
        effValue = envState.draftSet[k];
        if (base.source === 'managed_unset' || effValue !== base.value) {
          dirty = true;
          dirtyLabel = base.source === 'managed_unset' ? '待启用' : '待修改';
          effSource = base.hasInherited ? 'managed_override' : 'managed_add';
        }
      } else if (isUnset && base.source !== 'managed_unset') {
        effSource = 'managed_unset';
        effValue = '';
        dirty = true;
        dirtyLabel = '待屏蔽';
      } else if (isRemove) {
        dirty = true;
        if (base.source === 'managed_override') {
          effSource = 'inherited';
          effValue = base.inheritedValue || '';
          dirtyLabel = '待恢复继承';
        } else if (base.source === 'managed_unset') {
          effSource = 'inherited';
          effValue = base.inheritedValue || '';
          dirtyLabel = '待取消屏蔽';
        } else {
          effSource = 'removed';
          effValue = '';
          dirtyLabel = '待删除';
        }
      }

      rows.push({
        key: k,
        base,
        effSource,
        effValue,
        dirty,
        dirtyLabel,
        isNewDraft: false,
        protected: Boolean(base.protected),
        sensitive: Boolean(base.sensitive)
      });
    });

    Object.keys(envState.draftSet).sort().forEach(k => {
      if (seen.has(k)) return;
      rows.push({
        key: k,
        base: null,
        effSource: 'managed_add',
        effValue: envState.draftSet[k],
        dirty: true,
        dirtyLabel: '待新增',
        isNewDraft: true,
        protected: false,
        sensitive: isSensitiveEnvName(k)
      });
    });

    rows.sort((a, b) => a.key.localeCompare(b.key));
    return rows;
  };

  const sourceBadgeHTML = effSource => {
    switch (effSource) {
      case 'managed_add':
        return `<span class="badge badge-primary">已托管</span>`;
      case 'managed_override':
        return `<span class="badge badge-warn">托管覆盖</span>`;
      case 'managed_unset':
        return `<span class="badge badge-danger">已屏蔽 (unset)</span>`;
      case 'removed':
        return `<span class="badge">将移除</span>`;
      default:
        return `<span class="badge">外部继承</span>`;
    }
  };

  const renderRowActionHTML = (key, effSource, dirty, isNewDraft, isProtected) => {
    if (isNewDraft) {
      return `<button type="button" class="btn btn-sm btn-ghost" data-env-act="cancel-new" data-env-key="${esc(key)}">取消新增</button>`;
    }
    if (dirty) {
      return `<button type="button" class="btn btn-sm" data-env-act="revert" data-env-key="${esc(key)}">撤销修改</button>`;
    }
    if (effSource === 'managed_add') {
      return `<button type="button" class="btn btn-sm btn-ghost" data-env-act="remove" data-env-key="${esc(key)}">删除</button>`;
    }
    if (effSource === 'managed_override') {
      return `<button type="button" class="btn btn-sm" data-env-act="remove" data-env-key="${esc(key)}">恢复继承</button>`;
    }
    if (effSource === 'managed_unset') {
      return `<button type="button" class="btn btn-sm" data-env-act="remove" data-env-key="${esc(key)}">取消屏蔽</button>`;
    }
    if (isProtected) {
      return `<button type="button" class="btn btn-sm btn-ghost" disabled title="系统核心变量受保护，禁止屏蔽；可直接修改其值进行覆盖">受保护</button>`;
    }
    return `<button type="button" class="btn btn-sm btn-ghost" data-env-act="unset" data-env-key="${esc(key)}">屏蔽</button>`;
  };

  const renderEnvPanel = () => {
    if (!isDrawerAlive()) return;
    updateTabBadge();
    const curSrv = collect();

    if (!hasValidConnFields(curSrv)) {
      envPanel.innerHTML = `
        <div class="card" style="padding:24px;text-align:center">
          <div style="font-weight:600;margin-bottom:6px">请先补全服务器连接信息</div>
          <div class="field-hint" style="margin-bottom:14px">需要先填写 IP/主机名、登录用户名以及密码或私钥路径，才能通过 SSH 读取远端用户环境变量。</div>
          <button type="button" class="btn btn-primary btn-sm" id="envBackBasicBtn">前往填写基本信息</button>
        </div>`;
      const backBtn = document.getElementById('envBackBasicBtn');
      if (backBtn) backBtn.onclick = () => switchTab('basic');
      return;
    }

    if (envState.loading) {
      envPanel.innerHTML = `
        <div class="card" style="padding:28px;text-align:center">
          <div style="font-weight:600;margin-bottom:6px">正在通过 SSH 读取远端用户环境变量…</div>
          <div class="field-hint mono">${esc(curSrv.username)}@${esc(curSrv.host)}:${curSrv.port || 22}</div>
        </div>`;
      return;
    }

    if (envState.error) {
      envPanel.innerHTML = `
        <div class="card" style="padding:20px;display:flex;flex-direction:column;gap:10px">
          <div style="font-weight:600;color:var(--danger)">无法读取远端环境变量</div>
          <div class="field-hint">${esc(envState.error)}</div>
          <div>
            <button type="button" class="btn btn-sm" id="envRetryLoadBtn">${IC.refresh} 重试读取</button>
          </div>
        </div>`;
      const retryBtn = document.getElementById('envRetryLoadBtn');
      if (retryBtn) retryBtn.onclick = () => loadRemoteEnv(true);
      return;
    }

    const snap = envState.snapshot;
    if (!snap) return;

    const allRows = buildRenderRows();
    const q = envState.query.trim().toLowerCase();
    const filtered = allRows.filter(r => {
      if (envState.filter === 'managed') {
        const isManaged = r.effSource === 'managed_add' || r.effSource === 'managed_override' || r.effSource === 'managed_unset' || r.dirty;
        if (!isManaged) return false;
      } else if (envState.filter === 'dirty') {
        if (!r.dirty) return false;
      }
      if (q) {
        const hitKey = r.key.toLowerCase().includes(q);
        const hitVal = !r.sensitive && String(r.effValue || '').toLowerCase().includes(q);
        if (!hitKey && !hitVal) return false;
      }
      return true;
    });

    const managedCount = allRows.filter(r => r.effSource === 'managed_add' || r.effSource === 'managed_override' || r.effSource === 'managed_unset').length;
    const diff = computePendingDiff();
    const mountedList = Array.isArray(snap.mountedFiles) ? snap.mountedFiles : [];

    envPanel.innerHTML = `
      ${envState.deploying ? `<div class="prod-alert">当前有发布任务正在执行：远端环境变量仅支持只读查看，暂禁止应用修改。</div>` : ''}
      <div class="env-meta-bar">
        <div class="env-meta-items">
          <span>用户：<strong class="mono">${esc(snap.user || curSrv.username)}</strong></span>
          <span>家目录：<code class="mono">${esc(snap.home || '~')}</code></span>
          <span>托管文件：<code class="mono">${esc(snap.managedFile || '~/.easydeploy_env')}</code></span>
          <span title="${esc(mountedList.join('、') || '首次写入时自动挂载到 ~/.profile 及已存在的 rc 文件')}">已挂载入口：<strong>${mountedList.length}</strong> 个</span>
        </div>
        <button type="button" class="btn btn-sm" id="envRefreshBtn" ${envState.applying ? 'disabled' : ''}>${IC.refresh} 刷新</button>
      </div>

      <div class="env-toolbar">
        <div class="env-filter-group">
          <button type="button" class="preset-chip${envState.filter === 'all' ? ' is-active' : ''}" data-env-filter="all">全部 (${allRows.length})</button>
          <button type="button" class="preset-chip${envState.filter === 'managed' ? ' is-active' : ''}" data-env-filter="managed">仅已托管 (${managedCount})</button>
          <button type="button" class="preset-chip${envState.filter === 'dirty' ? ' is-active' : ''}" data-env-filter="dirty">待提交 (${diff.total})</button>
        </div>
        <div class="env-search-wrap">
          <div class="task-search" style="flex:1;max-width:240px">
            <span class="task-search-ic">${IC.search}</span>
            <input class="input" id="envSearchInput" value="${esc(envState.query)}" placeholder="搜索变量名或值…">
          </div>
          <button type="button" class="btn btn-sm btn-primary" id="envToggleAddBtn">${IC.plus} 新增变量</button>
        </div>
      </div>

      ${envState.adding ? `
        <div class="env-add-card">
          <div style="font-size:12.5px;font-weight:600">新增或覆盖用户级环境变量</div>
          <div class="env-add-grid">
            <input class="input mono" id="envNewKey" value="${esc(envState.newKey)}" placeholder="变量名，如 JAVA_HOME">
            <input class="input mono" id="envNewVal" value="${esc(envState.newVal)}" placeholder="变量值（按字面量保存，不支持换行）">
            <div style="display:flex;gap:6px">
              <button type="button" class="btn btn-sm btn-primary" id="envAddConfirmBtn">加入列表</button>
              <button type="button" class="btn btn-sm" id="envAddCancelBtn">取消</button>
            </div>
          </div>
          ${envState.newErr ? `<div class="field-hint" style="color:var(--danger)">${esc(envState.newErr)}</div>` : ''}
        </div>` : ''}

      <div class="env-list">
        ${filtered.length ? filtered.map(r => {
          const isMasked = r.sensitive && !envState.revealed.has(r.key);
          const inputDisabled = r.effSource === 'managed_unset' || r.effSource === 'removed';
          const actionHTML = renderRowActionHTML(r.key, r.effSource, r.dirty, r.isNewDraft, r.protected);

          return `
            <div class="env-row${r.dirty ? ' is-dirty' : ''}${inputDisabled ? ' is-unset' : ''}" data-env-row="${esc(r.key)}">
              <div class="env-row-head">
                <div class="env-row-key">
                  <span class="mono">${esc(r.key)}</span>
                  ${sourceBadgeHTML(r.effSource)}
                  ${r.sensitive ? `<span class="badge">敏感</span>` : ''}
                  ${r.protected ? `<span class="badge">核心变量</span>` : ''}
                  ${r.dirtyLabel ? `<span class="badge badge-warn" data-env-dirty-tag="${esc(r.key)}">${esc(r.dirtyLabel)}</span>` : `<span class="badge badge-warn" data-env-dirty-tag="${esc(r.key)}" hidden></span>`}
                </div>
                <div style="display:flex;gap:6px;align-items:center" data-env-act-box="${esc(r.key)}">
                  ${actionHTML}
                </div>
              </div>
              <div class="env-row-ctrl">
                <div class="env-val-wrap">
                  <input class="input mono${r.sensitive ? ' has-eye' : ''}"
                         type="${isMasked ? 'password' : 'text'}"
                         data-env-input="${esc(r.key)}"
                         value="${esc(r.effValue)}"
                         ${inputDisabled ? 'disabled' : ''}
                         placeholder="${inputDisabled ? '已标记屏蔽 / 移除，应用后生效' : '空字符串'}">
                  ${r.sensitive ? `<button type="button" class="env-eye-btn" data-env-eye="${esc(r.key)}" title="${isMasked ? '显示明文' : '隐藏掩码'}">${isMasked ? IC.eye : IC.eyeOff}</button>` : ''}
                </div>
              </div>
              ${r.base && r.base.hasInherited && (r.effSource === 'managed_override' || r.effSource === 'managed_unset')
                ? `<div class="field-hint mono">外部继承原值：${r.sensitive ? '******' : esc(r.base.inheritedValue || '(空)')}</div>`
                : ''}
            </div>`;
        }).join('') : `<div style="padding:24px;text-align:center" class="field-hint">没有匹配的环境变量</div>`}
      </div>

      <div class="env-apply-bar">
        <div class="field-hint" id="envPendingSummary"></div>
        <div style="display:flex;gap:8px">
          <button type="button" class="btn btn-sm" id="envDiscardBtn">放弃修改</button>
          <button type="button" class="btn btn-sm btn-primary" id="envApplyBtn">应用到远端</button>
        </div>
      </div>
    `;

    updateApplyBarOnly();

    const refreshBtn = document.getElementById('envRefreshBtn');
    if (refreshBtn) refreshBtn.onclick = () => loadRemoteEnv(true);

    envPanel.querySelectorAll('[data-env-filter]').forEach(btn => {
      btn.onclick = () => {
        envState.filter = btn.dataset.envFilter;
        renderEnvPanel();
      };
    });

    const searchInp = document.getElementById('envSearchInput');
    if (searchInp) {
      searchInp.oninput = () => {
        const pos = searchInp.selectionStart;
        envState.query = searchInp.value;
        renderEnvPanel();
        const nextInp = document.getElementById('envSearchInput');
        if (nextInp) {
          nextInp.focus();
          if (typeof pos === 'number') nextInp.setSelectionRange(pos, pos);
        }
      };
    }

    const addToggleBtn = document.getElementById('envToggleAddBtn');
    if (addToggleBtn) {
      addToggleBtn.onclick = () => {
        envState.adding = !envState.adding;
        envState.newErr = '';
        renderEnvPanel();
        if (envState.adding) {
          const nk = document.getElementById('envNewKey');
          if (nk) nk.focus();
        }
      };
    }

    const addCancelBtn = document.getElementById('envAddCancelBtn');
    if (addCancelBtn) {
      addCancelBtn.onclick = () => {
        envState.adding = false;
        envState.newKey = '';
        envState.newVal = '';
        envState.newErr = '';
        renderEnvPanel();
      };
    }

    const addConfirmBtn = document.getElementById('envAddConfirmBtn');
    if (addConfirmBtn) {
      addConfirmBtn.onclick = () => {
        const kInp = document.getElementById('envNewKey');
        const vInp = document.getElementById('envNewVal');
        const key = (kInp ? kInp.value : envState.newKey).trim();
        const val = vInp ? vInp.value : envState.newVal;
        envState.newKey = key;
        envState.newVal = val;

        const keyErr = validateClientEnvKey(key);
        if (keyErr) {
          envState.newErr = keyErr;
          renderEnvPanel();
          return;
        }
        if (/[\r\n\0]/.test(val)) {
          envState.newErr = '变量值暂不支持包含换行符或空字符';
          renderEnvPanel();
          return;
        }
        envState.draftUnset.delete(key);
        envState.draftRemove.delete(key);
        envState.draftSet[key] = val;
        envState.adding = false;
        envState.newKey = '';
        envState.newVal = '';
        envState.newErr = '';
        renderEnvPanel();
      };
    }

    envPanel.querySelectorAll('[data-env-input]').forEach(inp => {
      inp.oninput = () => {
        const k = inp.dataset.envInput;
        let v = inp.value;
        if (/[\r\n\0]/.test(v)) {
          v = v.replace(/[\r\n\0]/g, '');
          inp.value = v;
          toast('变量值不支持换行符或空字符，已自动过滤', 'err');
        }
        const base = getBaseItemMap().get(k);
        envState.draftUnset.delete(k);
        envState.draftRemove.delete(k);
        if (base && base.source !== 'managed_unset' && v === base.value) {
          delete envState.draftSet[k];
        } else {
          envState.draftSet[k] = v;
        }
        const rowEl = envPanel.querySelector(`[data-env-row="${CSS.escape(k)}"]`);
        const dirtyTag = envPanel.querySelector(`[data-env-dirty-tag="${CSS.escape(k)}"]`);
        const actBox = envPanel.querySelector(`[data-env-act-box="${CSS.escape(k)}"]`);
        const isDirty = Object.prototype.hasOwnProperty.call(envState.draftSet, k);
        if (rowEl) rowEl.classList.toggle('is-dirty', isDirty);
        if (dirtyTag) {
          dirtyTag.hidden = !isDirty;
          if (isDirty) {
            dirtyTag.textContent = !base ? '待新增' : (base.source === 'managed_unset' ? '待启用' : '待修改');
          }
        }
        if (actBox) {
          const effSource = base ? base.source : 'managed_add';
          actBox.innerHTML = renderRowActionHTML(k, effSource, isDirty, !base, Boolean(base && base.protected));
        }
        updateApplyBarOnly();
      };
    });

    envPanel.querySelectorAll('[data-env-eye]').forEach(btn => {
      btn.onclick = () => {
        const k = btn.dataset.envEye;
        const nextShow = !envState.revealed.has(k);
        if (nextShow) envState.revealed.add(k); else envState.revealed.delete(k);
        const inp = envPanel.querySelector(`[data-env-input="${CSS.escape(k)}"]`);
        if (inp) inp.type = nextShow ? 'text' : 'password';
        btn.innerHTML = nextShow ? IC.eyeOff : IC.eye;
        btn.title = nextShow ? '隐藏掩码' : '显示明文';
      };
    });

    envPanel.onclick = e => {
      const btn = e.target.closest('[data-env-act]');
      if (!btn || !envPanel.contains(btn)) return;
      const act = btn.dataset.envAct;
      const k = btn.dataset.envKey;
      if (act === 'cancel-new' || act === 'revert') {
        delete envState.draftSet[k];
        envState.draftUnset.delete(k);
        envState.draftRemove.delete(k);
      } else if (act === 'remove') {
        delete envState.draftSet[k];
        envState.draftUnset.delete(k);
        envState.draftRemove.add(k);
      } else if (act === 'unset') {
        delete envState.draftSet[k];
        envState.draftRemove.delete(k);
        envState.draftUnset.add(k);
      }
      renderEnvPanel();
    };

    const discardBtn = document.getElementById('envDiscardBtn');
    if (discardBtn) {
      discardBtn.onclick = () => {
        resetDrafts();
        renderEnvPanel();
      };
    }

    const applyBtn = document.getElementById('envApplyBtn');
    if (applyBtn) {
      applyBtn.onclick = () => applyRemoteEnvChanges();
    }
  };

  async function loadRemoteEnv(force) {
    const curSrv = collect();
    if (!hasValidConnFields(curSrv)) {
      renderEnvPanel();
      return;
    }
    const sig = buildConnSignature(curSrv);
    if (!force && !envState.error && envState.snapshot && envState.loadedSig === sig) {
      renderEnvPanel();
      return;
    }
    const seq = ++envState.loadSeq;
    envState.applySeq++;
    envState.applying = false;
    envState.loading = true;
    envState.error = '';
    if (envState.loadedSig && envState.loadedSig !== sig) {
      resetDrafts();
    }
    renderEnvPanel();

    try {
      const res = await API.listServerEnv(curSrv, state.activeEnv);
      if (!isDrawerAlive() || seq !== envState.loadSeq) return;
      envState.snapshot = res.snapshot;
      envState.deploying = Boolean(res.deploying);
      envState.loadedSig = sig;
      envState.loading = false;
      renderEnvPanel();
    } catch (e) {
      if (!isDrawerAlive() || seq !== envState.loadSeq) return;
      envState.loading = false;
      envState.error = e.message || '读取远端环境变量失败';
      renderEnvPanel();
    }
  }

  async function applyRemoteEnvChanges() {
    const diff = computePendingDiff();
    if (diff.total === 0 || envState.applying) return;

    const envObj = (state.envs || []).find(e => e.id === state.activeEnv);
    if (envObj && envObj.level === 'prod') {
      const preview = diff.summaryLines.slice(0, 8).join('；') + (diff.summaryLines.length > 8 ? ` 等共 ${diff.summaryLines.length} 项` : '');
      const ok = await confirmDialog(
        '生产环境修改确认',
        `当前处于生产环境「${envObj.name}」，确定要向远端服务器写入以下 ${diff.total} 项环境变量变更吗？\n${preview}`,
        '确认写入远端',
        true
      );
      if (!ok || !isDrawerAlive()) return;
    }

    const curSrv = collect();
    const seq = ++envState.applySeq;
    envState.applying = true;
    updateApplyBarOnly();

    try {
      const res = await API.applyServerEnv({
        server: curSrv,
        set: diff.setMap,
        unset: diff.unsetList,
        remove: diff.removeList
      }, state.activeEnv);
      if (!isDrawerAlive() || seq !== envState.applySeq) return;
      envState.snapshot = res.snapshot;
      envState.loadedSig = buildConnSignature(curSrv);
      envState.applying = false;
      resetDrafts();
      renderEnvPanel();
      toast('远端用户环境变量已更新并生效', 'ok');
    } catch (e) {
      if (!isDrawerAlive() || seq !== envState.applySeq) return;
      envState.applying = false;
      if (e.status === 409) {
        envState.deploying = true;
        renderEnvPanel();
        toast('发布执行中，暂不允许修改远端环境变量', 'err');
      } else {
        updateApplyBarOnly();
        toast('应用失败：' + e.message, 'err');
      }
    }
  }

  function switchTab(tab) {
    envState.activeTab = tab;
    tabBasic.classList.toggle('is-active', tab === 'basic');
    tabEnv.classList.toggle('is-active', tab === 'env');
    basicPanel.hidden = tab !== 'basic';
    envPanel.hidden = tab !== 'env';
    drawerEl.classList.toggle('drawer-wide', tab === 'env');
    if (tab === 'env') {
      loadRemoteEnv(false);
    }
  }

  tabBasic.onclick = () => switchTab('basic');
  tabEnv.onclick = () => switchTab('env');

  document.getElementById('sdTestBtn').onclick = async () => {
    const cur = collect();
    const resEl = document.getElementById('sdProbeResult');
    resEl.innerHTML = `<span class="badge badge-primary">正在握手测试…</span>`;
    try {
      const r = await API.testServer(cur, state.activeEnv);
      const liveResEl = document.getElementById('sdProbeResult');
      if (!liveResEl) return;
      if (r.ok) {
        const fpInp = document.getElementById('sdFp');
        if (r.fingerprint && fpInp && !fpInp.value.trim()) {
          fpInp.value = r.fingerprint;
        }
        const extra = [r.osInfo, r.diskUsage ? `磁盘 ${r.diskUsage} (可用 ${r.diskAvail})` : ''].filter(Boolean).join(' · ');
        liveResEl.innerHTML = `<span class="badge badge-ok">连接成功 · 延迟 ${r.latencyMs}ms · 指纹已获取${extra ? ' · ' + esc(extra) : ''}</span>`;
      } else {
        liveResEl.innerHTML = `<span class="badge badge-danger">失败：${esc(r.error)}</span>`;
      }
    } catch (e) {
      const liveResEl = document.getElementById('sdProbeResult');
      if (liveResEl) liveResEl.innerHTML = `<span class="badge badge-danger">${esc(e.message)}</span>`;
    }
  };

  document.getElementById('sdCancelBtn').onclick = closeDrawer;
  document.getElementById('sdSaveBtn').onclick = async () => {
    const next = collect();
    if (!next.host) { toast('请填写服务器 IP 或主机名', 'err'); return; }
    state.config.servers = state.config.servers || [];
    const idx = state.config.servers.findIndex(x => x.id === next.id);
    if (idx >= 0) state.config.servers[idx] = next; else state.config.servers.push(next);
    closeDrawer();
    await scheduleAutoSave(true);
    toast('服务器已保存', 'ok');
    renderCurrentView();
  };
}
