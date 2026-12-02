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

    return `
      <div class="card srv-card">
        <div class="srv-card-hd">
          <div>
            <div style="font-size:15px;font-weight:600">${esc(s.name)}</div>
            <div class="mono field-hint" style="margin-top:2px">${esc(s.username)}@${esc(s.host)}:${s.port || 22}</div>
          </div>
          ${authBadge}
        </div>
        <div class="field-hint">${refs.length ? '关联任务：' + esc(refs.join('、')) : '尚未绑定到任何发布任务'}</div>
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
          toast(`连通成功（延迟 ${res.latencyMs}ms）`, 'ok');
          if (res.fingerprint && !srv.hostKeyFingerprint) {
            srv.hostKeyFingerprint = res.fingerprint;
            scheduleAutoSave();
            renderCurrentView();
          }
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
      (state.config.tasks || []).forEach(t => {
        t.serverIds = (t.serverIds || []).filter(id => id !== srv.id);
      });
      scheduleAutoSave(true);
      renderCurrentView();
    };
  });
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

  const keysOptions = (state.keys || []).map(k =>
    `<option value="${esc(k.path)}"${srv.privateKeyPath === k.path ? ' selected' : ''}>${esc(k.name)} (${esc(k.algorithm)})</option>`
  ).join('');

  openDrawer(
    isNew ? '添加服务器' : `编辑服务器：${srv.name}`,
    '密码与私钥仅存于本机配置文件中，支持 ${ENV_VAR} 环境变量引用',
    `<div class="grid-2">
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
         <label>选择或上传私钥文件</label>
         <div style="display:flex;gap:8px">
           <select class="select" id="sdKeySelect">
             <option value="">-- 从已有密钥选择 --</option>
             ${keysOptions}
           </select>
           <button type="button" class="btn" id="sdImportKeyBtn">导入本地私钥</button>
         </div>
       </div>
       <div class="field">
         <label>私钥路径</label>
         <input class="input mono" id="sdKeyPath" value="${esc(srv.privateKeyPath || '')}" placeholder="例如 ~/.ssh/id_ed25519 或导入后自动填入">
       </div>
       <div class="field">
         <label>私钥口令（无口令可留空）</label>
         <input class="input mono" id="sdPassphrase" type="password" value="${esc(srv.passphrase || '')}">
       </div>
     </div>
     <details class="step-adv">
       <summary>高级安全选项（主机指纹校验、连接超时）</summary>
       <div class="grid-2" style="margin-top:10px">
         <div class="field">
           <label>SHA256 主机指纹（可选，测通可自动获取）</label>
           <input class="input mono" id="sdFp" value="${esc(srv.hostKeyFingerprint || '')}" placeholder="SHA256:...">
         </div>
         <div class="field">
           <label>连接超时（秒）</label>
           <input class="input" id="sdTimeout" type="number" value="${srv.connectTimeout || 15}">
         </div>
       </div>
     </details>
     <div id="sdProbeResult" class="field-hint"></div>`,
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

  document.getElementById('sdKeySelect').onchange = e => {
    if (e.target.value) document.getElementById('sdKeyPath').value = e.target.value;
  };

  document.getElementById('sdImportKeyBtn').onclick = () => {
    const inp = document.createElement('input');
    inp.type = 'file';
    inp.onchange = () => {
      const f = inp.files && inp.files[0];
      if (!f) return;
      const reader = new FileReader();
      reader.onload = async () => {
        try {
          const pp = document.getElementById('sdPassphrase').value;
          const res = await API.importKey({ name: f.name, content: String(reader.result || ''), passphrase: pp }, state.activeEnv);
          document.getElementById('sdKeyPath').value = res.path;
          const kRes = await API.keys(state.activeEnv);
          state.keys = kRes.keys || [];
          toast('私钥已安全入库 (0600)：' + res.name, 'ok');
        } catch (e) { toast('导入私钥失败：' + e.message, 'err'); }
      };
      reader.readAsText(f);
    };
    inp.click();
  };

  const collect = () => {
    const isKey = authType === 'key';
    return {
      id: srv.id,
      name: document.getElementById('sdName').value.trim() || document.getElementById('sdHost').value.trim(),
      note: document.getElementById('sdNote').value.trim(),
      host: document.getElementById('sdHost').value.trim(),
      port: parseInt(document.getElementById('sdPort').value, 10) || 22,
      username: document.getElementById('sdUser').value.trim() || 'root',
      authType,
      password: isKey ? '' : document.getElementById('sdPass').value,
      privateKeyPath: isKey ? document.getElementById('sdKeyPath').value.trim() : '',
      passphrase: isKey ? document.getElementById('sdPassphrase').value : '',
      hostKeyFingerprint: document.getElementById('sdFp').value.trim(),
      connectTimeout: parseInt(document.getElementById('sdTimeout').value, 10) || 15
    };
  };

  document.getElementById('sdTestBtn').onclick = async () => {
    const cur = collect();
    const resEl = document.getElementById('sdProbeResult');
    resEl.innerHTML = `<span class="badge badge-primary">正在握手测试…</span>`;
    try {
      const r = await API.testServer(cur, state.activeEnv);
      if (r.ok) {
        if (r.fingerprint && !document.getElementById('sdFp').value.trim()) {
          document.getElementById('sdFp').value = r.fingerprint;
        }
        resEl.innerHTML = `<span class="badge badge-ok">连接成功 · 延迟 ${r.latencyMs}ms · 指纹已获取</span>`;
      } else {
        resEl.innerHTML = `<span class="badge badge-danger">失败：${esc(r.error)}</span>`;
      }
    } catch (e) {
      resEl.innerHTML = `<span class="badge badge-danger">${esc(e.message)}</span>`;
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
