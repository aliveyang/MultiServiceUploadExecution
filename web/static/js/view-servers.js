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
const ENV_PROTECTED_KEYS = new Set([
  'HOME', 'USER', 'LOGNAME', 'SHELL', 'PATH', 'PWD', 'OLDPWD',
  'UID', 'EUID', 'TERM', 'SHLVL', 'IFS', '_', 'MAIL', 'XDG_RUNTIME_DIR'
]);
const ENV_SENSITIVE_MARKERS = ['PASS', 'SECRET', 'TOKEN', 'AUTH', 'CREDENTIAL', 'PRIVATE', 'CERT', 'SIGNING', 'APIKEY', '_KEY', 'KEY_'];

function isProtectedEnvKey(key) {
  return ENV_PROTECTED_KEYS.has(key) || String(key || '').startsWith('SSH_');
}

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

function quoteEnvValueIfNeeded(val) {
  const s = String(val == null ? '' : val);
  if (s === '') return '';
  if (/^\s|\s$/.test(s) || s.startsWith("'") || s.startsWith('"')) {
    return "'" + s.replace(/'/g, `'\\''`) + "'";
  }
  return s;
}

function parseEnvValueToken(rawRight) {
  const str = String(rawRight == null ? '' : rawRight);
  const trimmedRight = str.trimEnd();
  if (trimmedRight.startsWith("'")) {
    if (trimmedRight.length < 2 || !trimmedRight.endsWith("'")) {
      return { ok: false, error: '单引号未闭合' };
    }
    const inner = trimmedRight.slice(1, -1);
    let out = '';
    for (let i = 0; i < inner.length;) {
      if (inner[i] === "'") {
        if (inner.startsWith("'\\''", i)) {
          out += "'";
          i += 4;
          continue;
        }
        return { ok: false, error: "单引号字面量格式错误（内部单引号请使用 '\\'' 转义）" };
      }
      out += inner[i];
      i++;
    }
    if (/[\r\n\0]/.test(out)) {
      return { ok: false, error: '变量值暂不支持包含换行符或空字符' };
    }
    return { ok: true, value: out };
  }
  if (trimmedRight.startsWith('"')) {
    if (trimmedRight.length < 2 || !trimmedRight.endsWith('"')) {
      return { ok: false, error: '双引号未闭合' };
    }
    const inner = trimmedRight.slice(1, -1);
    let out = '';
    for (let i = 0; i < inner.length; i++) {
      const ch = inner[i];
      if (ch === '\\') {
        if (i + 1 >= inner.length) {
          return { ok: false, error: '双引号未闭合' };
        }
        const next = inner[i + 1];
        if (next === '"' || next === '\\') {
          out += next;
          i++;
          continue;
        }
        out += '\\' + next;
        i++;
        continue;
      }
      if (ch === '"') {
        return { ok: false, error: '双引号字面量格式错误（内部双引号请使用 \\" 转义）' };
      }
      out += ch;
    }
    if (/[\r\n\0]/.test(out)) {
      return { ok: false, error: '变量值暂不支持包含换行符或空字符' };
    }
    return { ok: true, value: out };
  }
  if (/[\r\n\0]/.test(str)) {
    return { ok: false, error: '变量值暂不支持包含换行符或空字符' };
  }
  return { ok: true, value: str };
}

function parseManagedEnvText(text) {
  const normalized = String(text == null ? '' : text).replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  const rawLines = normalized.split('\n');
  const exportsMap = Object.create(null);
  const unsets = new Set();
  const firstSeen = Object.create(null);
  const lines = [];
  const errors = [];
  const errorLineSet = new Set();

  const pushErr = (lineNo, raw, msg) => {
    errorLineSet.add(lineNo);
    errors.push({ lineNo, message: msg });
    lines.push({ lineNo, type: 'error', raw });
  };

  rawLines.forEach((raw, idx) => {
    const lineNo = idx + 1;
    const trimmed = raw.trim();
    if (trimmed === '') {
      lines.push({ lineNo, type: 'blank', raw });
      return;
    }
    if (trimmed.startsWith('#')) {
      lines.push({ lineNo, type: 'comment', raw });
      return;
    }

    const unsetMatch = raw.match(/^(\s*)(unset)(?:([ \t]+)(.*?))?(\s*)$/);
    if (unsetMatch && (trimmed === 'unset' || /^[ \t]/.test(trimmed.slice(5)))) {
      const key = (unsetMatch[4] || '').trim();
      if (!key) {
        pushErr(lineNo, raw, 'unset 后缺少变量名');
        return;
      }
      const keyErr = validateClientEnvKey(key);
      if (keyErr) {
        pushErr(lineNo, raw, `变量名 ${key} 不合法：${keyErr}`);
        return;
      }
      if (isProtectedEnvKey(key)) {
        pushErr(lineNo, raw, `系统核心变量 ${key} 受保护，禁止执行 unset 屏蔽`);
        return;
      }
      if (firstSeen[key]) {
        pushErr(lineNo, raw, `变量 ${key} 与第 ${firstSeen[key]} 行重复`);
        return;
      }
      firstSeen[key] = lineNo;
      unsets.add(key);
      const afterKw = raw.slice(unsetMatch[1].length + 5);
      const spaceLead = (afterKw.match(/^[ \t]*/) || [''])[0];
      const keyPos = afterKw.indexOf(key, spaceLead.length);
      const tail = keyPos >= 0 ? afterKw.slice(keyPos + key.length) : '';
      lines.push({
        lineNo,
        type: 'unset',
        raw,
        lead: unsetMatch[1],
        kw: unsetMatch[2],
        mid: spaceLead,
        key,
        tail
      });
      return;
    }

    let lead = '';
    let kw = '';
    let kwSpace = '';
    let rest = raw;
    const expMatch = raw.match(/^(\s*)(export)([ \t]+)?([\s\S]*)$/);
    if (expMatch && (trimmed === 'export' || /^[ \t]/.test(trimmed.slice(6)))) {
      lead = expMatch[1];
      kw = expMatch[2];
      kwSpace = expMatch[3] || '';
      rest = expMatch[4] || '';
      if (!rest.trim()) {
        pushErr(lineNo, raw, 'export 后缺少 KEY=VALUE 赋值');
        return;
      }
    } else {
      const leadMatch = raw.match(/^(\s*)([\s\S]*)$/);
      lead = leadMatch ? leadMatch[1] : '';
      rest = leadMatch ? leadMatch[2] : raw;
    }

    const eqIdx = rest.indexOf('=');
    if (eqIdx < 0) {
      pushErr(lineNo, raw, "缺少 '='，格式应为 KEY=VALUE 或 unset KEY");
      return;
    }
    const leftRaw = rest.slice(0, eqIdx);
    const rightRaw = rest.slice(eqIdx + 1);
    const key = leftRaw.trim();
    if (!key) {
      pushErr(lineNo, raw, "等号左侧缺少变量名");
      return;
    }
    const keyErr = validateClientEnvKey(key);
    if (keyErr) {
      pushErr(lineNo, raw, `变量名 ${key} 不合法：${keyErr}`);
      return;
    }
    if (firstSeen[key]) {
      pushErr(lineNo, raw, `变量 ${key} 与第 ${firstSeen[key]} 行重复`);
      return;
    }
    const parsedVal = parseEnvValueToken(rightRaw);
    if (!parsedVal.ok) {
      pushErr(lineNo, raw, `变量 ${key} 值解析失败：${parsedVal.error}`);
      return;
    }

    firstSeen[key] = lineNo;
    exportsMap[key] = parsedVal.value;
    const keyStartInLeft = leftRaw.indexOf(key);
    lines.push({
      lineNo,
      type: 'export',
      raw,
      lead,
      kw,
      kwSpace,
      keyLead: leftRaw.slice(0, keyStartInLeft),
      key,
      keyTrail: leftRaw.slice(keyStartInLeft + key.length),
      val: rightRaw
    });
  });

  return {
    exports: exportsMap,
    unsets,
    lines,
    errors,
    errorLineSet,
    firstSeen
  };
}

function formatManagedEnvText(exportsMap, unsetsSet) {
  const out = [];
  Object.keys(exportsMap || {}).sort().forEach(k => {
    out.push(`${k}=${quoteEnvValueIfNeeded(exportsMap[k])}`);
  });
  Array.from(unsetsSet || []).sort().forEach(k => {
    out.push(`unset ${k}`);
  });
  return out.join('\n');
}

function renderEnvHighlightHTML(parsed) {
  return parsed.lines.map(line => {
    let inner = '';
    if (line.type === 'blank') {
      inner = '\u200b';
    } else if (line.type === 'comment') {
      inner = `<span class="env-tok-comment">${esc(line.raw)}</span>`;
    } else if (line.type === 'error') {
      inner = `<span class="env-tok-err">${esc(line.raw) || '\u200b'}</span>`;
    } else if (line.type === 'unset') {
      inner = `${esc(line.lead)}<span class="env-tok-unset">${esc(line.kw)}</span>${esc(line.mid)}<span class="env-tok-key">${esc(line.key)}</span>${esc(line.tail)}`;
    } else if (line.type === 'export') {
      const kwHTML = line.kw ? `<span class="env-tok-kw">${esc(line.kw)}</span>${esc(line.kwSpace)}` : '';
      inner = `${esc(line.lead)}${kwHTML}${esc(line.keyLead)}<span class="env-tok-key">${esc(line.key)}</span>${esc(line.keyTrail)}<span class="env-tok-eq">=</span><span class="env-tok-val">${esc(line.val)}</span>`;
    }
    return `<div class="env-hl-line${line.type === 'error' ? ' is-err' : ''}">${inner || '\u200b'}</div>`;
  }).join('');
}

function renderEnvGutterHTML(lineCount, errorLineSet) {
  const out = [];
  for (let i = 1; i <= lineCount; i++) {
    out.push(`<div class="env-gutter-num${errorLineSet.has(i) ? ' is-err' : ''}">${i}</div>`);
  }
  return out.join('');
}

async function copyTextToClipboard(text) {
  const content = String(text == null ? '' : text);
  if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
    try {
      await navigator.clipboard.writeText(content);
      return true;
    } catch (_) {}
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = content;
    ta.setAttribute('readonly', '');
    ta.style.cssText = 'position:fixed;left:-9999px;top:0;opacity:0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    return ok;
  } catch (_) {
    return false;
  }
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
    confirming: false,
    deploying: false,
    error: '',
    loadedSig: '',
    snapshot: null,
    baseText: '',
    editorText: '',
    inheritedOpen: false,
    inheritedQuery: '',
    revealed: new Set()
  };

  const isDrawerAlive = () => !drawerEl.hidden && document.body.contains(envPanel);

  const buildConnSignature = s => [
    s.host, s.port, s.username, s.authType, s.privateKeyPath, s.password, s.passphrase, s.hostKeyFingerprint, s.jumpServerId || ''
  ].join('\0');

  const hasValidConnFields = s => Boolean(s.host && s.username && (s.password || s.privateKeyPath));

  const getManagedBaseInfo = () => {
    const exportsMap = Object.create(null);
    const unsets = new Set();
    const itemMap = new Map();
    if (envState.snapshot && Array.isArray(envState.snapshot.items)) {
      envState.snapshot.items.forEach(it => {
        if (it.source === 'managed_add' || it.source === 'managed_override') {
          exportsMap[it.key] = it.value == null ? '' : String(it.value);
          itemMap.set(it.key, it);
        } else if (it.source === 'managed_unset') {
          unsets.add(it.key);
          itemMap.set(it.key, it);
        }
      });
    }
    return { exportsMap, unsets, itemMap };
  };

  const getInheritedItems = () => {
    if (!envState.snapshot || !Array.isArray(envState.snapshot.items)) return [];
    return envState.snapshot.items
      .filter(it => Boolean(it.hasInherited))
      .slice()
      .sort((a, b) => a.key.localeCompare(b.key));
  };

  const computePendingDiff = parsedOpt => {
    const parsed = parsedOpt || parseManagedEnvText(envState.editorText);
    const { itemMap } = getManagedBaseInfo();
    const setMap = Object.create(null);
    const unsetList = [];
    const removeList = [];
    const summaryLines = [];

    Object.keys(parsed.exports).forEach(k => {
      const val = parsed.exports[k];
      const base = itemMap.get(k);
      if (!base) {
        setMap[k] = val;
        summaryLines.push(`+ 新增 ${k}`);
      } else if (base.source === 'managed_unset') {
        setMap[k] = val;
        summaryLines.push(`~ 启用并设置 ${k}`);
      } else if (val !== (base.value == null ? '' : String(base.value))) {
        setMap[k] = val;
        summaryLines.push(`~ 修改 ${k}`);
      }
    });

    parsed.unsets.forEach(k => {
      const base = itemMap.get(k);
      if (!base || base.source !== 'managed_unset') {
        unsetList.push(k);
        summaryLines.push(`- 屏蔽 ${k}`);
      }
    });

    itemMap.forEach((base, k) => {
      const stillExport = Object.prototype.hasOwnProperty.call(parsed.exports, k);
      const stillUnset = parsed.unsets.has(k);
      if (!stillExport && !stillUnset) {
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
    const isClearingAll = itemMap.size > 0 && Object.keys(parsed.exports).length === 0 && parsed.unsets.size === 0;
    return { parsed, setMap, unsetList, removeList, total, summaryLines, isClearingAll };
  };

  const updateTabBadge = diffOpt => {
    const diff = diffOpt || computePendingDiff();
    if (diff.parsed.errors.length > 0) {
      tabEnvBadge.textContent = `!${diff.parsed.errors.length}`;
      tabEnvBadge.className = 'badge badge-danger num';
      tabEnvBadge.hidden = false;
    } else if (diff.total > 0) {
      tabEnvBadge.textContent = String(diff.total);
      tabEnvBadge.className = 'badge badge-warn num';
      tabEnvBadge.hidden = false;
    } else {
      tabEnvBadge.hidden = true;
    }
    return diff;
  };

  const renderInheritedRowsHTML = parsed => {
    const inheritedItems = getInheritedItems();
    const q = envState.inheritedQuery.trim().toLowerCase();
    const filtered = inheritedItems.filter(it => {
      if (!q) return true;
      if (it.key.toLowerCase().includes(q)) return true;
      return !it.sensitive && String(it.inheritedValue || '').toLowerCase().includes(q);
    });
    if (!filtered.length) {
      return `<div style="padding:18px;text-align:center" class="field-hint">${inheritedItems.length ? '没有匹配的原环境自带变量' : '远端无外部继承环境变量'}</div>`;
    }
    return filtered.map(it => {
      const k = it.key;
      const isOverridden = Object.prototype.hasOwnProperty.call(parsed.exports, k);
      const isUnset = parsed.unsets.has(k);
      const isMasked = Boolean(it.sensitive) && !envState.revealed.has(k);
      const rawInherited = it.inheritedValue == null ? '' : String(it.inheritedValue);
      const displayVal = isMasked ? '••••••••' : (rawInherited === '' ? '(空字符串)' : rawInherited);

      let statusBadge = '';
      if (isOverridden) {
        statusBadge = `<span class="badge badge-warn">已被托管覆盖</span>`;
      } else if (isUnset) {
        statusBadge = `<span class="badge badge-danger">已被托管屏蔽</span>`;
      }

      return `
        <div class="env-inherited-row${isUnset ? ' is-unset' : ''}" data-inh-row="${esc(k)}">
          <div class="env-inherited-main">
            <div class="env-row-key">
              <span class="mono">${esc(k)}</span>
              ${statusBadge}
              ${it.sensitive ? `<span class="badge">敏感</span>` : ''}
              ${it.protected ? `<span class="badge">核心变量</span>` : ''}
            </div>
            <div class="env-inherited-val-row">
              <code class="env-inherited-val mono${isMasked ? ' is-masked' : ''}" title="${isMasked ? '敏感变量已掩码' : esc(rawInherited)}">${esc(displayVal)}</code>
              ${it.sensitive ? `<button type="button" class="env-inh-eye-btn" data-inh-eye="${esc(k)}" title="${isMasked ? '显示明文' : '隐藏掩码'}">${isMasked ? IC.eye : IC.eyeOff}</button>` : ''}
            </div>
          </div>
          <div class="env-inherited-acts">
            <button type="button" class="btn btn-sm btn-ghost" data-inh-act="copy" data-inh-key="${esc(k)}" title="复制 KEY=原值">复制</button>
            <button type="button" class="btn btn-sm" data-inh-act="override" data-inh-key="${esc(k)}" title="写入或定位到上方托管编辑器">${isOverridden ? '定位覆盖项' : '覆盖到托管区'}</button>
            ${it.protected
              ? `<button type="button" class="btn btn-sm btn-ghost" disabled title="系统核心变量受保护，禁止屏蔽">受保护</button>`
              : `<button type="button" class="btn btn-sm btn-ghost" data-inh-act="toggle-unset" data-inh-key="${esc(k)}">${isUnset ? '取消屏蔽' : '屏蔽 (unset)'}</button>`}
          </div>
        </div>`;
    }).join('');
  };

  const renderInheritedCountBadges = parsed => {
    const inheritedItems = getInheritedItems();
    let overriddenCnt = 0;
    let unsetCnt = 0;
    inheritedItems.forEach(it => {
      if (Object.prototype.hasOwnProperty.call(parsed.exports, it.key)) overriddenCnt++;
      else if (parsed.unsets.has(it.key)) unsetCnt++;
    });
    const parts = [];
    if (overriddenCnt > 0) parts.push(`<span class="badge badge-warn num">已覆盖 ${overriddenCnt}</span>`);
    if (unsetCnt > 0) parts.push(`<span class="badge badge-danger num">已屏蔽 ${unsetCnt}</span>`);
    return { total: inheritedItems.length, badgesHTML: parts.join(' ') };
  };

  const scrollEditorToLine = (lineNo, selectStartOffset) => {
    const ta = document.getElementById('envCodeTextarea');
    const hl = document.getElementById('envCodeHighlight');
    const gutter = document.getElementById('envCodeGutter');
    if (!ta) return;
    const lineHeight = 21;
    const targetTop = Math.max(0, (lineNo - 1) * lineHeight - 42);
    ta.focus();
    ta.scrollTop = targetTop;
    if (hl) hl.scrollTop = ta.scrollTop;
    if (gutter) gutter.scrollTop = ta.scrollTop;

    const lines = ta.value.replace(/\r\n/g, '\n').split('\n');
    let offset = 0;
    for (let i = 0; i < lineNo - 1 && i < lines.length; i++) {
      offset += lines[i].length + 1;
    }
    const lineLen = (lines[lineNo - 1] || '').length;
    if (typeof selectStartOffset === 'number' && selectStartOffset <= lineLen) {
      ta.setSelectionRange(offset + selectStartOffset, offset + lineLen);
    } else {
      ta.setSelectionRange(offset, offset + lineLen);
    }
    const syncScroll = () => {
      if (hl) {
        hl.scrollTop = ta.scrollTop;
        hl.scrollLeft = ta.scrollLeft;
      }
      if (gutter) gutter.scrollTop = ta.scrollTop;
    };
    syncScroll();
    requestAnimationFrame(syncScroll);
  };

  const refreshEditorDerivedUI = () => {
    const diff = computePendingDiff();
    const parsed = diff.parsed;
    updateTabBadge(diff);

    const hl = document.getElementById('envCodeHighlight');
    const gutter = document.getElementById('envCodeGutter');
    const ta = document.getElementById('envCodeTextarea');
    if (hl) hl.innerHTML = renderEnvHighlightHTML(parsed);
    if (gutter) gutter.innerHTML = renderEnvGutterHTML(parsed.lines.length, parsed.errorLineSet);
    if (ta && hl && gutter) {
      hl.scrollTop = ta.scrollTop;
      hl.scrollLeft = ta.scrollLeft;
      gutter.scrollTop = ta.scrollTop;
    }

    const statsEl = document.getElementById('envManagedStats');
    if (statsEl) {
      const expCount = Object.keys(parsed.exports).length;
      const unsetCount = parsed.unsets.size;
      statsEl.textContent = `导出 ${expCount} · 屏蔽 ${unsetCount}`;
    }

    const errBox = document.getElementById('envEditorErrorBox');
    if (errBox) {
      if (parsed.errors.length > 0) {
        errBox.hidden = false;
        errBox.innerHTML = `
          <div style="font-weight:600;margin-bottom:4px">发现 ${parsed.errors.length} 处语法问题（点击可定位）：</div>
          <div class="env-error-list">
            ${parsed.errors.slice(0, 6).map(er => `<button type="button" class="env-error-item" data-err-line="${er.lineNo}">第 ${er.lineNo} 行：${esc(er.message)}</button>`).join('')}
            ${parsed.errors.length > 6 ? `<div class="field-hint">还有 ${parsed.errors.length - 6} 处错误，请修正后查看</div>` : ''}
          </div>`;
      } else {
        errBox.hidden = true;
        errBox.innerHTML = '';
      }
    }

    const countEl = document.getElementById('envPendingSummary');
    const discardBtn = document.getElementById('envDiscardBtn');
    const applyBtn = document.getElementById('envApplyBtn');
    const syncBtn = document.getElementById('envSyncBtn');
    const refreshBtn = document.getElementById('envRefreshBtn');
    const formatBtn = document.getElementById('envFormatBtn');
    if (ta) ta.readOnly = envState.applying;
    if (refreshBtn) refreshBtn.disabled = envState.applying;
    if (formatBtn) formatBtn.disabled = envState.applying;
    if (countEl) {
      if (parsed.errors.length > 0) {
        countEl.textContent = `存在 ${parsed.errors.length} 处语法错误，请修正后再应用`;
        countEl.style.color = 'var(--danger)';
      } else {
        countEl.style.color = '';
        countEl.textContent = diff.total > 0
          ? `待提交 ${diff.total} 项变更（新增/修改 ${Object.keys(diff.setMap).length} · 屏蔽 ${diff.unsetList.length} · 移除/恢复 ${diff.removeList.length}）`
          : '当前与远端托管配置一致';
      }
    }
    if (discardBtn) {
      discardBtn.disabled = envState.editorText === envState.baseText || envState.applying;
    }
    if (applyBtn) {
      applyBtn.disabled = parsed.errors.length > 0 || diff.total === 0 || envState.applying || envState.deploying;
      applyBtn.textContent = envState.applying ? '正在写入远端…' : (diff.total > 0 ? `应用到远端 (${diff.total})` : '应用到远端');
    }
    if (syncBtn) {
      syncBtn.disabled = parsed.errors.length > 0 || envState.applying || envState.deploying;
    }

    const inhStatsEl = document.getElementById('envInheritedStats');
    if (inhStatsEl) {
      const info = renderInheritedCountBadges(parsed);
      inhStatsEl.innerHTML = `<span class="badge num">共 ${info.total} 项</span>${info.badgesHTML ? ' ' + info.badgesHTML : ''}`;
    }
    const inhListEl = document.getElementById('envInheritedList');
    if (inhListEl) {
      inhListEl.innerHTML = renderInheritedRowsHTML(parsed);
    }
  };

  const upsertManagedLineInEditor = (key, mode, value) => {
    const normalized = String(envState.editorText || '').replace(/\r\n/g, '\n').replace(/\r/g, '\n');
    const rawLines = normalized === '' ? [] : normalized.split('\n');
    const targetLine = mode === 'unset'
      ? `unset ${key}`
      : `${key}=${quoteEnvValueIfNeeded(value)}`;

    let replacedIdx = -1;
    const nextLines = [];
    rawLines.forEach(raw => {
      const t = raw.trim();
      let lineKey = '';
      if (/^unset[ \t]+/.test(t)) {
        lineKey = t.slice(5).trim();
      } else if (t && !t.startsWith('#')) {
        const body = /^export[ \t]+/.test(t) ? t.slice(6).trimStart() : t;
        const eq = body.indexOf('=');
        if (eq > 0) lineKey = body.slice(0, eq).trim();
      }
      if (lineKey === key) {
        if (mode === 'remove_unset' && /^unset[ \t]+/.test(t)) {
          return;
        }
        if (replacedIdx === -1 && mode !== 'remove_unset') {
          replacedIdx = nextLines.length;
          nextLines.push(targetLine);
        }
        return;
      }
      nextLines.push(raw);
    });

    let targetLineNo = replacedIdx >= 0 ? replacedIdx + 1 : 0;
    if (mode !== 'remove_unset' && replacedIdx === -1) {
      while (nextLines.length > 0 && nextLines[nextLines.length - 1].trim() === '') {
        nextLines.pop();
      }
      nextLines.push(targetLine);
      targetLineNo = nextLines.length;
    }

    envState.editorText = nextLines.join('\n');
    const ta = document.getElementById('envCodeTextarea');
    if (ta) ta.value = envState.editorText;
    refreshEditorDerivedUI();
    if (targetLineNo > 0) {
      const selOffset = mode === 'set' ? key.length + 1 : undefined;
      scrollEditorToLine(targetLineNo, selOffset);
    }
  };

  const renderEnvPanel = () => {
    if (!isDrawerAlive()) return;
    const curSrv = collect();

    if (!hasValidConnFields(curSrv)) {
      updateTabBadge();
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
      updateTabBadge();
      envPanel.innerHTML = `
        <div class="card" style="padding:28px;text-align:center">
          <div style="font-weight:600;margin-bottom:6px">正在通过 SSH 读取远端用户环境变量…</div>
          <div class="field-hint mono">${esc(curSrv.username)}@${esc(curSrv.host)}:${curSrv.port || 22}</div>
        </div>`;
      return;
    }

    if (envState.error) {
      updateTabBadge();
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

    const parsed = parseManagedEnvText(envState.editorText);
    const mountedList = Array.isArray(snap.mountedFiles) ? snap.mountedFiles : [];
    const inhInfo = renderInheritedCountBadges(parsed);

    envPanel.innerHTML = `
      ${envState.deploying ? `<div class="prod-alert">当前有发布任务正在执行：远端环境变量仅支持只读查看，暂禁止应用或批量同步修改。</div>` : ''}
      <div class="env-meta-bar">
        <div class="env-meta-items">
          <span>用户：<strong class="mono">${esc(snap.user || curSrv.username)}</strong></span>
          <span>家目录：<code class="mono">${esc(snap.home || '~')}</code></span>
          <span>托管文件：<code class="mono">${esc(snap.managedFile || '~/.easydeploy_env')}</code></span>
          <span title="${esc(mountedList.join('、') || '首次写入时自动挂载到 ~/.profile 及已存在的 rc 文件')}">已挂载入口：<strong>${mountedList.length}</strong> 个</span>
        </div>
        <button type="button" class="btn btn-sm" id="envRefreshBtn" ${envState.applying ? 'disabled' : ''}>${IC.refresh} 刷新</button>
      </div>

      <div class="env-section-card">
        <div class="env-section-hd">
          <div class="env-section-title-group">
            <span class="env-section-title">本程序托管（<code class="mono">~/.easydeploy_env</code>）</span>
            <span class="badge badge-primary num" id="envManagedStats">导出 ${Object.keys(parsed.exports).length} · 屏蔽 ${parsed.unsets.size}</span>
          </div>
          <div class="env-section-actions">
            <button type="button" class="btn btn-sm" id="envCopyBtn" title="复制当前编辑器配置到剪贴板">${IC.copy} 一键复制</button>
            <button type="button" class="btn btn-sm" id="envFormatBtn" title="清理空行注释并按字母序整理为 KEY=VALUE">${IC.format} 整理格式</button>
            <button type="button" class="btn btn-sm" id="envSyncBtn" title="将当前托管变量批量同步到同环境其他服务器">${IC.sync} 同步到其他服务器…</button>
          </div>
        </div>
        <div class="field-hint env-editor-tip">
          支持标准 <code class="mono">KEY=VALUE</code>，也兼容直接粘贴 <code class="mono">export KEY=VALUE</code>、<code class="mono">unset KEY</code> 与 <code class="mono"># 注释</code>；应用后将清理注释并按变量名排序写回远端（支持 <kbd>Ctrl+Enter</kbd>）。
        </div>
        <div class="env-editor-shell">
          <div class="env-editor-gutter mono" id="envCodeGutter" aria-hidden="true"></div>
          <div class="env-editor-stage">
            <pre class="env-editor-hl mono" id="envCodeHighlight" aria-hidden="true"></pre>
            <textarea class="env-editor-ta mono"
                      id="envCodeTextarea"
                      spellcheck="false"
                      autocomplete="off"
                      autocapitalize="off"
                      wrap="off"
                      placeholder="# 每行一条环境变量，例如：&#10;APP_ENV=prod&#10;JAVA_OPTS=-Xms512m -Xmx1g&#10;unset HTTP_PROXY"></textarea>
          </div>
        </div>
        <div class="env-error-box" id="envEditorErrorBox" hidden></div>
        <div class="env-apply-bar">
          <div class="field-hint" id="envPendingSummary"></div>
          <div style="display:flex;gap:8px">
            <button type="button" class="btn btn-sm" id="envDiscardBtn">放弃修改</button>
            <button type="button" class="btn btn-sm btn-primary" id="envApplyBtn">应用到远端</button>
          </div>
        </div>
      </div>

      <details class="env-inherited-group" id="envInheritedDetails" ${envState.inheritedOpen ? 'open' : ''}>
        <summary class="env-inherited-summary">
          <div class="env-section-title-group">
            <span class="env-inherited-arrow" aria-hidden="true">▸</span>
            <span class="env-section-title">原环境自带（外部继承）</span>
            <span id="envInheritedStats"><span class="badge num">共 ${inhInfo.total} 项</span>${inhInfo.badgesHTML ? ' ' + inhInfo.badgesHTML : ''}</span>
          </div>
          <span class="field-hint">来自远端系统与 shell 默认配置 · 展开可搜索、复制或覆盖/屏蔽</span>
        </summary>
        <div class="env-inherited-body">
          <div class="env-inherited-toolbar">
            <div class="task-search" style="flex:1;max-width:300px">
              <span class="task-search-ic">${IC.search}</span>
              <input class="input" id="envInheritedSearch" value="${esc(envState.inheritedQuery)}" placeholder="搜索原环境自带变量名或值…">
            </div>
            <span class="field-hint">点击「覆盖到托管区」或「屏蔽」将自动写入上方编辑器，待确认应用后生效</span>
          </div>
          <div class="env-inherited-list" id="envInheritedList"></div>
        </div>
      </details>
    `;

    const ta = document.getElementById('envCodeTextarea');
    if (ta) ta.value = envState.editorText;
    refreshEditorDerivedUI();

    const refreshBtn = document.getElementById('envRefreshBtn');
    if (refreshBtn) refreshBtn.onclick = () => loadRemoteEnv(true);

    const hl = document.getElementById('envCodeHighlight');
    const gutter = document.getElementById('envCodeGutter');
    if (ta) {
      ta.oninput = () => {
        envState.editorText = ta.value;
        refreshEditorDerivedUI();
      };
      ta.onscroll = () => {
        if (hl) {
          hl.scrollTop = ta.scrollTop;
          hl.scrollLeft = ta.scrollLeft;
        }
        if (gutter) gutter.scrollTop = ta.scrollTop;
      };
      ta.onkeydown = e => {
        if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
          e.preventDefault();
          applyRemoteEnvChanges();
        }
      };
    }

    const errBox = document.getElementById('envEditorErrorBox');
    if (errBox) {
      errBox.onclick = e => {
        const btn = e.target.closest('[data-err-line]');
        if (!btn) return;
        const lineNo = parseInt(btn.dataset.errLine, 10);
        if (lineNo > 0) scrollEditorToLine(lineNo);
      };
    }

    const copyBtn = document.getElementById('envCopyBtn');
    if (copyBtn) {
      copyBtn.onclick = async () => {
        const textToCopy = envState.editorText;
        if (!textToCopy.trim()) {
          toast('当前托管区为空，无需复制', 'err');
          return;
        }
        const ok = await copyTextToClipboard(textToCopy);
        if (ok) {
          const p = parseManagedEnvText(textToCopy);
          const cnt = Object.keys(p.exports).length + p.unsets.size;
          toast(p.errors.length === 0 && cnt > 0 ? `已复制 ${cnt} 项托管配置到剪贴板` : '已复制编辑器内容到剪贴板', 'ok');
        } else {
          toast('复制失败，请手动选中文本框内容复制', 'err');
        }
      };
    }

    const formatBtn = document.getElementById('envFormatBtn');
    if (formatBtn) {
      formatBtn.onclick = () => {
        const p = parseManagedEnvText(envState.editorText);
        if (p.errors.length > 0) {
          toast(`存在 ${p.errors.length} 处语法错误，请先修正后再整理格式`, 'err');
          scrollEditorToLine(p.errors[0].lineNo);
          return;
        }
        const formatted = formatManagedEnvText(p.exports, p.unsets);
        envState.editorText = formatted;
        if (ta) ta.value = formatted;
        refreshEditorDerivedUI();
        toast('已整理为标准排序格式', 'ok');
      };
    }

    const syncBtn = document.getElementById('envSyncBtn');
    if (syncBtn) {
      syncBtn.onclick = () => openSyncEnvModal();
    }

    const discardBtn = document.getElementById('envDiscardBtn');
    if (discardBtn) {
      discardBtn.onclick = () => {
        envState.editorText = envState.baseText;
        if (ta) ta.value = envState.editorText;
        refreshEditorDerivedUI();
        toast('已恢复为远端当前托管配置', 'ok');
      };
    }

    const applyBtn = document.getElementById('envApplyBtn');
    if (applyBtn) {
      applyBtn.onclick = () => applyRemoteEnvChanges();
    }

    const detailsEl = document.getElementById('envInheritedDetails');
    if (detailsEl) {
      detailsEl.ontoggle = () => {
        envState.inheritedOpen = detailsEl.open;
      };
    }

    const inhSearchInp = document.getElementById('envInheritedSearch');
    if (inhSearchInp) {
      inhSearchInp.oninput = () => {
        envState.inheritedQuery = inhSearchInp.value;
        const listEl = document.getElementById('envInheritedList');
        if (listEl) {
          listEl.innerHTML = renderInheritedRowsHTML(parseManagedEnvText(envState.editorText));
        }
      };
    }

    const inhListEl = document.getElementById('envInheritedList');
    if (inhListEl) {
      inhListEl.onclick = async e => {
        const eyeBtn = e.target.closest('[data-inh-eye]');
        if (eyeBtn) {
          const k = eyeBtn.dataset.inhEye;
          if (envState.revealed.has(k)) envState.revealed.delete(k);
          else envState.revealed.add(k);
          inhListEl.innerHTML = renderInheritedRowsHTML(parseManagedEnvText(envState.editorText));
          return;
        }
        const actBtn = e.target.closest('[data-inh-act]');
        if (!actBtn) return;
        const act = actBtn.dataset.inhAct;
        const k = actBtn.dataset.inhKey;
        const inhItem = getInheritedItems().find(x => x.key === k);
        if (!inhItem) return;
        const inhVal = inhItem.inheritedValue == null ? '' : String(inhItem.inheritedValue);

        if (act === 'copy') {
          const line = `${k}=${quoteEnvValueIfNeeded(inhVal)}`;
          const ok = await copyTextToClipboard(line);
          toast(ok ? `已复制 ${k} 到剪贴板` : '复制失败', ok ? 'ok' : 'err');
        } else if (act === 'override') {
          const p = parseManagedEnvText(envState.editorText);
          if (Object.prototype.hasOwnProperty.call(p.exports, k) && p.firstSeen[k]) {
            const targetLine = p.lines[p.firstSeen[k] - 1];
            const eqOffset = targetLine ? targetLine.raw.indexOf('=') + 1 : undefined;
            scrollEditorToLine(p.firstSeen[k], eqOffset);
            toast(`已定位到托管变量 ${k}`, 'ok');
          } else {
            upsertManagedLineInEditor(k, 'set', inhVal);
            toast(`已将 ${k} 加入上方托管编辑器，确认后点击「应用到远端」生效`, 'ok');
          }
        } else if (act === 'toggle-unset') {
          if (inhItem.protected) return;
          const p = parseManagedEnvText(envState.editorText);
          if (p.unsets.has(k)) {
            upsertManagedLineInEditor(k, 'remove_unset', '');
            toast(`已从托管编辑器移除 unset ${k}`, 'ok');
          } else {
            upsertManagedLineInEditor(k, 'unset', '');
            toast(`已添加 unset ${k} 到上方托管编辑器`, 'ok');
          }
        }
      };
    }
  };

  function openSyncEnvModal() {
    if (envState.deploying) {
      toast('发布执行中，暂不允许同步远端环境变量', 'err');
      return;
    }
    const parsed = parseManagedEnvText(envState.editorText);
    if (parsed.errors.length > 0) {
      toast(`存在 ${parsed.errors.length} 处语法错误，请先修正后再同步`, 'err');
      scrollEditorToLine(parsed.errors[0].lineNo);
      return;
    }

    const curSrv = collect();
    const allServers = ((state.config && state.config.servers) || []).filter(x => x.id !== curSrv.id);
    if (!allServers.length) {
      toast('当前环境没有其他可同步的服务器', 'err');
      return;
    }

    const expKeys = Object.keys(parsed.exports).sort();
    const unsetKeys = Array.from(parsed.unsets).sort();
    const envObj = (state.envs || []).find(e => e.id === state.activeEnv);
    const isProd = Boolean(envObj && envObj.level === 'prod');
    let syncMode = 'merge'; // merge | replace
    let syncing = false;
    const selectedIds = new Set(allServers.filter(hasValidConnFields).map(x => x.id));

    const bodyHTML = `
      <div class="env-sync-modal">
        <div class="field-hint">
          将当前编辑器中的 <strong>${expKeys.length}</strong> 项导出、<strong>${unsetKeys.length}</strong> 项屏蔽推送到同环境其他服务器（来源：${esc(curSrv.name || curSrv.host)}）。
        </div>

        <div class="field">
          <label>同步模式</label>
          <div class="env-sync-modes">
            <label class="env-sync-mode-card is-active" data-sync-mode-card="merge">
              <input type="radio" name="envSyncMode" value="merge" checked>
              <div>
                <div style="font-weight:600;font-size:13px">合并覆盖（推荐）</div>
                <div class="field-hint">仅新增或更新当前配置中的变量，保留目标机原有的其他独有托管变量。</div>
              </div>
            </label>
            <label class="env-sync-mode-card" data-sync-mode-card="replace">
              <input type="radio" name="envSyncMode" value="replace">
              <div>
                <div style="font-weight:600;font-size:13px;color:var(--danger)">完全同步镜像</div>
                <div class="field-hint">强制目标机 <code class="mono">~/.easydeploy_env</code> 与当前文本完全一致，目标机多余的托管变量将被移除。</div>
              </div>
            </label>
          </div>
        </div>

        <div class="field">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:8px">
            <label style="margin:0">目标服务器（<span id="envSyncSelCount">${selectedIds.size}</span>/${allServers.length}）</label>
            <div style="display:flex;gap:6px">
              <button type="button" class="btn btn-sm btn-ghost" id="envSyncSelAll">全选可用</button>
              <button type="button" class="btn btn-sm btn-ghost" id="envSyncSelNone">清空</button>
            </div>
          </div>
          <div class="env-sync-srv-list" id="envSyncSrvList">
            ${allServers.map(s => {
              const valid = hasValidConnFields(s);
              return `
                <label class="env-sync-srv-item${valid ? '' : ' is-disabled'}">
                  <input type="checkbox" data-sync-srv="${esc(s.id)}" ${valid && selectedIds.has(s.id) ? 'checked' : ''} ${valid ? '' : 'disabled'}>
                  <span style="font-weight:500">${esc(s.name || s.host)}</span>
                  <span class="mono field-hint">${esc(s.username)}@${esc(s.host)}:${s.port || 22}</span>
                  ${valid ? '' : '<span class="badge badge-danger" style="margin-left:auto">连接信息未补全</span>'}
                </label>`;
            }).join('')}
          </div>
        </div>

        <div id="envSyncWarnBox" class="prod-alert" hidden></div>
        <label class="env-sync-confirm-box" id="envSyncConfirmWrap" hidden>
          <input type="checkbox" id="envSyncConfirmCheck">
          <span id="envSyncConfirmText"></span>
        </label>
        <div id="envSyncResultBox" hidden></div>
      </div>`;

    openModal(
      '批量同步环境变量到其他服务器',
      bodyHTML,
      `<button type="button" class="btn" id="envSyncCloseBtn">关闭</button>
       <button type="button" class="btn btn-primary" id="envSyncStartBtn">开始同步</button>`
    );

    const warnBox = document.getElementById('envSyncWarnBox');
    const confirmWrap = document.getElementById('envSyncConfirmWrap');
    const confirmCheck = document.getElementById('envSyncConfirmCheck');
    const confirmText = document.getElementById('envSyncConfirmText');
    const startBtn = document.getElementById('envSyncStartBtn');
    const closeBtn = document.getElementById('envSyncCloseBtn');
    const selCountEl = document.getElementById('envSyncSelCount');
    const resultBox = document.getElementById('envSyncResultBox');

    const updateSyncModalState = () => {
      document.querySelectorAll('[data-sync-mode-card]').forEach(card => {
        card.classList.toggle('is-active', card.dataset.syncModeCard === syncMode);
      });
      if (selCountEl) selCountEl.textContent = String(selectedIds.size);

      const isEmptyMerge = syncMode === 'merge' && expKeys.length === 0 && unsetKeys.length === 0;
      const needsConfirm = isProd || syncMode === 'replace';

      if (warnBox) {
        if (isEmptyMerge) {
          warnBox.hidden = false;
          warnBox.textContent = '当前编辑器为空，「合并覆盖」模式不会执行任何变更；若要清空目标机托管环境变量，请切换为「完全同步镜像」。';
        } else if (syncMode === 'replace' && expKeys.length === 0 && unsetKeys.length === 0) {
          warnBox.hidden = false;
          warnBox.textContent = '注意：当前编辑器为空，「完全同步镜像」将清空所选目标机 ~/.easydeploy_env 中的全部托管变量！';
        } else if (isProd) {
          warnBox.hidden = false;
          warnBox.textContent = `当前处于生产环境「${envObj.name}」，同步将直接修改目标服务器远端环境变量。`;
        } else {
          warnBox.hidden = true;
        }
      }

      if (confirmWrap && confirmText && confirmCheck) {
        if (needsConfirm && !isEmptyMerge) {
          confirmWrap.hidden = false;
          confirmText.textContent = syncMode === 'replace'
            ? `我已确认按「完全同步镜像」覆写所选 ${selectedIds.size} 台服务器的托管环境变量${isProd ? '（生产环境）' : ''}`
            : `我已核对变量内容，确认向生产环境「${envObj.name}」的 ${selectedIds.size} 台服务器写入`;
        } else {
          confirmWrap.hidden = true;
          confirmCheck.checked = false;
        }
      }

      if (startBtn) {
        const confirmOk = !needsConfirm || (confirmCheck && confirmCheck.checked);
        startBtn.disabled = syncing || selectedIds.size === 0 || isEmptyMerge || !confirmOk;
        startBtn.textContent = syncing ? '正在同步…' : `开始同步 (${selectedIds.size} 台)`;
      }
      if (closeBtn) closeBtn.disabled = syncing;
    };

    document.querySelectorAll('input[name="envSyncMode"]').forEach(radio => {
      radio.onchange = () => {
        syncMode = radio.value;
        if (confirmCheck) confirmCheck.checked = false;
        updateSyncModalState();
      };
    });

    document.querySelectorAll('[data-sync-srv]').forEach(cb => {
      cb.onchange = () => {
        const id = cb.dataset.syncSrv;
        if (cb.checked) selectedIds.add(id); else selectedIds.delete(id);
        if (confirmCheck) confirmCheck.checked = false;
        updateSyncModalState();
      };
    });

    const selAllBtn = document.getElementById('envSyncSelAll');
    if (selAllBtn) {
      selAllBtn.onclick = () => {
        document.querySelectorAll('[data-sync-srv]').forEach(cb => {
          if (!cb.disabled) {
            cb.checked = true;
            selectedIds.add(cb.dataset.syncSrv);
          }
        });
        if (confirmCheck) confirmCheck.checked = false;
        updateSyncModalState();
      };
    }

    const selNoneBtn = document.getElementById('envSyncSelNone');
    if (selNoneBtn) {
      selNoneBtn.onclick = () => {
        document.querySelectorAll('[data-sync-srv]').forEach(cb => { cb.checked = false; });
        selectedIds.clear();
        if (confirmCheck) confirmCheck.checked = false;
        updateSyncModalState();
      };
    }

    if (confirmCheck) confirmCheck.onchange = updateSyncModalState;
    if (closeBtn) closeBtn.onclick = () => { if (!syncing) closeModal(); };
    document.getElementById('modalBackdrop').onclick = () => { if (!syncing) closeModal(); };
    document.getElementById('modalCloseBtn').onclick = () => { if (!syncing) closeModal(); };

    if (startBtn) {
      startBtn.onclick = async () => {
        if (syncing || selectedIds.size === 0) return;
        syncing = true;
        updateSyncModalState();
        if (resultBox) {
          resultBox.hidden = false;
          resultBox.innerHTML = `<div class="field-hint">正在并发写入 ${selectedIds.size} 台服务器，请稍候…</div>`;
        }
        try {
          const res = await API.syncServerEnv({
            serverIds: Array.from(selectedIds),
            mode: syncMode,
            set: parsed.exports,
            unset: unsetKeys
          }, state.activeEnv);
          const list = Array.isArray(res.results) ? res.results : [];
          if (resultBox) {
            resultBox.hidden = false;
            resultBox.innerHTML = `
              <div class="env-sync-summary">
                <span>同步完成：成功 <strong>${res.succeeded || 0}</strong> 台${res.failed ? `，失败 <strong style="color:var(--danger)">${res.failed}</strong> 台` : ''}</span>
              </div>
              <div class="env-sync-results">
                ${list.map(item => `
                  <div class="env-sync-res-row">
                    <div>
                      <span style="font-weight:600">${esc(item.serverName || item.serverId)}</span>
                      ${item.host ? `<span class="mono field-hint">(${esc(item.host)})</span>` : ''}
                    </div>
                    ${item.ok
                      ? `<span class="badge badge-ok num">成功 · 已托管 ${item.managedCount || 0} 项</span>`
                      : `<span class="badge badge-danger" title="${esc(item.error || '')}">失败：${esc(item.error || '未知错误')}</span>`}
                  </div>`).join('')}
              </div>`;
          }
          toast(`批量同步完成：${res.succeeded || 0}/${res.total || list.length} 台成功`, res.failed ? 'err' : 'ok');
        } catch (e) {
          if (resultBox) {
            resultBox.hidden = false;
            resultBox.innerHTML = `<div class="badge badge-danger">批量同步请求失败：${esc(e.message)}</div>`;
          }
          toast('批量同步失败：' + e.message, 'err');
        } finally {
          syncing = false;
          if (confirmCheck) confirmCheck.checked = false;
          updateSyncModalState();
        }
      };
    }

    updateSyncModalState();
  }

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
    const sigChanged = Boolean(envState.loadedSig && envState.loadedSig !== sig);
    renderEnvPanel();

    try {
      const res = await API.listServerEnv(curSrv, state.activeEnv);
      if (!isDrawerAlive() || seq !== envState.loadSeq) return;
      envState.snapshot = res.snapshot;
      envState.deploying = Boolean(res.deploying);
      const { exportsMap, unsets } = getManagedBaseInfo();
      const nextBaseText = formatManagedEnvText(exportsMap, unsets);
      if (force || sigChanged || !envState.loadedSig || envState.editorText === envState.baseText) {
        envState.editorText = nextBaseText;
      }
      envState.baseText = nextBaseText;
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
    if (envState.confirming || envState.applying || envState.deploying) return;
    const diff = computePendingDiff();
    if (diff.parsed.errors.length > 0) {
      toast(`存在 ${diff.parsed.errors.length} 处语法错误，请修正后再应用`, 'err');
      scrollEditorToLine(diff.parsed.errors[0].lineNo);
      return;
    }
    if (diff.total === 0) return;

    envState.confirming = true;
    try {
      if (diff.isClearingAll) {
        const okClear = await confirmDialog(
          '清空托管环境变量',
          '当前编辑器为空，应用后将清空远端 ~/.easydeploy_env 中的全部托管环境变量，原覆盖项将恢复继承。确定继续吗？',
          '确认清空',
          true
        );
        if (!okClear || !isDrawerAlive()) return;
      }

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
    } finally {
      envState.confirming = false;
    }

    const curSrv = collect();
    const seq = ++envState.applySeq;
    envState.applying = true;
    refreshEditorDerivedUI();

    try {
      const res = await API.applyServerEnv({
        server: curSrv,
        set: diff.setMap,
        unset: diff.unsetList,
        remove: diff.removeList
      }, state.activeEnv);
      if (!isDrawerAlive() || seq !== envState.applySeq) return;
      envState.snapshot = res.snapshot;
      const { exportsMap, unsets } = getManagedBaseInfo();
      envState.baseText = formatManagedEnvText(exportsMap, unsets);
      envState.editorText = envState.baseText;
      envState.loadedSig = buildConnSignature(curSrv);
      envState.applying = false;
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
        refreshEditorDerivedUI();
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
