'use strict';

function renderSettingsView(root) {
  const st = state.settings || { maxWorkers: 10, maxPerServer: 1, listenAddr: '127.0.0.1:8080', autoOpenBrowser: true, listenAddrDefault: '127.0.0.1:8080', workspaceRoot: '', desktopNotify: true };
  const envs = state.envs || [];
  const curMaxPerServer = st.maxPerServer != null ? st.maxPerServer : 1;
  const varsObj = (state.config && state.config.variables) || {};
  const varKeys = Object.keys(varsObj).sort();

  root.innerHTML = `
    <div class="page">
      <div class="page-head">
        <div>
          <h1 class="page-title">环境与设置</h1>
          <div class="page-sub">管理开发 / 测试 / 生产环境，导出分享任务模板（自动剥离密码），或调整并发参数</div>
        </div>
      </div>

      <div class="card" style="padding:18px;display:flex;flex-direction:column;gap:14px">
        <div style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:10px">
          <div>
            <strong style="font-size:15px">环境管理</strong>
            <div class="field-hint">支持按“测试 → 生产”一键克隆任务，并标记生产环境红色警示防误发</div>
          </div>
          <button class="btn btn-primary btn-sm" id="stNewEnvBtn">${IC.plus} 新建或克隆环境</button>
        </div>

        <div style="display:flex;flex-direction:column;gap:8px">
          ${envs.map(e => {
            const lb = LEVEL_BADGE[e.level] || LEVEL_BADGE.test;
            const cur = e.id === state.activeEnv;
            return `
              <div style="display:flex;align-items:center;justify-content:space-between;padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);gap:10px;flex-wrap:wrap">
                <div style="display:flex;align-items:center;gap:8px">
                  <strong>${esc(e.name)}</strong>
                  <span class="badge ${lb.cls}">${lb.text}</span>
                  ${cur ? '<span class="badge badge-ok">当前使用中</span>' : ''}
                  <span class="field-hint mono">${esc(e.id)} · ${e.serverCount} 台服务器 · ${e.taskCount} 个任务</span>
                </div>
                <div style="display:flex;gap:6px">
                  ${!cur ? `<button class="btn btn-sm" data-env-use="${esc(e.id)}">切换</button>` : ''}
                  <button class="btn btn-sm" data-env-edit="${esc(e.id)}">修改名称/级别</button>
                  ${envs.length > 1 ? `<button class="btn btn-ghost btn-sm" data-env-del="${esc(e.id)}" title="删除">${IC.trash}</button>` : ''}
                </div>
              </div>`;
          }).join('')}
        </div>
      </div>

      <div class="card" style="padding:18px;display:flex;flex-direction:column;gap:12px">
        <div style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:10px">
          <div>
            <strong style="font-size:15px">环境变量表（${'${KEY}'} 占位符）</strong>
            <div class="field-hint">可在当前环境的命令、上传路径和健康检查地址中使用 ${'${KEY}'}，发布时自动替换为对应值</div>
          </div>
          <div style="display:flex;gap:6px;align-items:center">
            <input class="input mono" id="evNewKey" style="height:30px;width:140px" placeholder="变量名 如 PROFILE">
            <input class="input mono" id="evNewVal" style="height:30px;width:170px" placeholder="变量值 如 prod">
            <button class="btn btn-sm btn-primary" id="evAddBtn">${IC.plus} 添加</button>
          </div>
        </div>
        <div class="vars-table" id="evVarsTable">
          ${varKeys.length
            ? varKeys.map(k => `
                <div class="vars-row">
                  <input class="input mono" value="${esc(k)}" disabled>
                  <input class="input mono" data-ev-val="${esc(k)}" value="${esc(varsObj[k])}">
                  <button class="btn btn-ghost btn-sm" data-ev-del="${esc(k)}" title="删除">${IC.trash}</button>
                </div>`).join('')
            : '<div class="field-hint">暂无自定义环境变量，内置可用变量：${ENV_NAME}、${SERVER_HOST}、${SERVER_NAME}、${TASK_NAME}、${RUN_ID}</div>'}
        </div>
      </div>

      <div class="card" style="padding:18px;display:flex;flex-direction:column;gap:12px">
        <div>
          <strong style="font-size:15px">配置分享与导入导出（安全脱敏）</strong>
          <div class="field-hint">导出时自动清空所有密码与私钥口令，可放心发给同事复用项目与步骤编排</div>
        </div>
        <div style="display:flex;gap:10px;flex-wrap:wrap">
          <button class="btn" id="stExportBtn">导出当前环境（已脱敏）</button>
          <button class="btn" id="stImportMergeBtn">增量合并导入（保留本机服务器与目录）</button>
          <button class="btn" id="stImportBtn">覆盖导入 JSON</button>
        </div>
      </div>

      <div class="card" style="padding:18px;display:flex;flex-direction:column;gap:14px">
        <strong style="font-size:15px">控制台运行参数</strong>
        <div class="grid-2">
          <div class="field">
            <label>最大并发服务器数（默认 10）</label>
            <input class="input" type="number" id="stMaxWorkers" value="${st.maxWorkers || 10}">
          </div>
          <div class="field">
            <label>单机最大并发数（默认 1 串行，0 不限）</label>
            <input class="input" type="number" min="0" max="50" id="stMaxPerServer" value="${curMaxPerServer}">
          </div>
        </div>
        <div class="field">
          <label>本机项目根目录（不随配置导出；任务填写相对路径时自动以此目录为起点）</label>
          <div style="display:flex;gap:8px">
            <input class="input mono" id="stWorkspaceRoot" value="${esc(st.workspaceRoot || '')}" placeholder="例如 D:\\code\\company-repos">
            <button class="btn" type="button" id="stPickWsRootBtn">浏览</button>
          </div>
        </div>
        <div class="field">
          <label>本地监听地址（仅限本地回环，修改后重启生效，默认 127.0.0.1:8080）</label>
          <input class="input mono" id="stListenAddr" value="${esc(st.listenAddrSetting || st.listenAddr || '127.0.0.1:8080')}">
        </div>
        <div style="display:flex;gap:20px;flex-wrap:wrap;font-size:13px">
          <label style="display:flex;align-items:center;gap:8px;cursor:pointer">
            <input type="checkbox" id="stAutoOpen" ${st.autoOpenBrowser ? 'checked' : ''}> 启动时自动打开浏览器
          </label>
          <label style="display:flex;align-items:center;gap:8px;cursor:pointer">
            <input type="checkbox" id="stDesktopNotify" ${st.desktopNotify !== false ? 'checked' : ''}> 发布完成/失败时发送桌面提醒
          </label>
        </div>
        <div style="display:flex;align-items:center;gap:12px;flex-wrap:wrap">
          <button class="btn btn-primary" id="stSaveBtn">保存运行参数</button>
          ${st.listenAddrRestart ? '<span class="badge badge-warn">监听地址已修改，重启发布台后生效</span>' : ''}
          <span class="field-hint">系统安全红线恒定生效：高危远端系统目录清理/备份拦截 + 本地回环 CSRF 防护</span>
        </div>
      </div>
    </div>`;

  document.getElementById('stNewEnvBtn').onclick = openCreateEnvModal;

  root.querySelectorAll('[data-env-use]').forEach(btn => {
    btn.onclick = () => switchEnv(btn.dataset.envUse);
  });

  root.querySelectorAll('[data-env-edit]').forEach(btn => {
    btn.onclick = () => {
      const env = envs.find(x => x.id === btn.dataset.envEdit);
      if (!env) return;
      openModal(
        `修改环境：${env.name}`,
        `<div class="field"><label>环境显示名称</label><input class="input" id="emName" value="${esc(env.name)}"></div>
         <div class="field"><label>环境级别</label>
           <select class="select" id="emLevel">
             <option value="dev"${env.level === 'dev' ? ' selected' : ''}>开发</option>
             <option value="test"${env.level === 'test' ? ' selected' : ''}>测试</option>
             <option value="prod"${env.level === 'prod' ? ' selected' : ''}>生产（开启顶部红条与发布警示）</option>
           </select>
         </div>`,
        `<button class="btn" id="emCancel">取消</button><button class="btn btn-primary" id="emSave">保存</button>`
      );
      document.getElementById('emCancel').onclick = closeModal;
      document.getElementById('emSave').onclick = async () => {
        try {
          await API.updateEnvMeta(env.id, {
            name: document.getElementById('emName').value.trim(),
            level: document.getElementById('emLevel').value
          });
          closeModal();
          await reloadEnvListAndConfig();
          toast('环境信息已更新', 'ok');
        } catch (e) { toast(e.message, 'err'); }
      };
    };
  });

  root.querySelectorAll('[data-env-del]').forEach(btn => {
    btn.onclick = async () => {
      const id = btn.dataset.envDel;
      const ok = await confirmDialog('删除环境', `确定删除环境「${id}」吗？该环境下的服务器和任务配置将被移除。`, '确认删除', true);
      if (!ok) return;
      try {
        await flushAutoSave();
        await API.deleteEnv(id);
        await reloadEnvListAndConfig();
        toast('已删除环境 ' + id, 'ok');
      } catch (e) { toast(e.message, 'err'); }
    };
  });

  document.getElementById('stExportBtn').onclick = async () => {
    try {
      const data = await API.exportEnv(state.activeEnv);
      const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = `${state.activeEnv}-export.json`;
      a.click();
      URL.revokeObjectURL(a.href);
      toast('已导出脱敏配置', 'ok');
    } catch (e) { toast('导出失败：' + e.message, 'err'); }
  };

  document.getElementById('evAddBtn').onclick = () => {
    const k = document.getElementById('evNewKey').value.trim();
    const v = document.getElementById('evNewVal').value;
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(k)) {
      toast('变量名仅支持字母、数字与下划线，且不能以数字开头', 'err');
      return;
    }
    if (!state.config) return;
    state.config.variables = state.config.variables || {};
    state.config.variables[k] = v;
    scheduleAutoSave();
    renderCurrentView();
  };
  root.querySelectorAll('[data-ev-val]').forEach(inp => {
    inp.oninput = () => {
      if (!state.config || !state.config.variables) return;
      state.config.variables[inp.dataset.evVal] = inp.value;
      scheduleAutoSave();
    };
  });
  root.querySelectorAll('[data-ev-del]').forEach(btn => {
    btn.onclick = () => {
      if (!state.config || !state.config.variables) return;
      delete state.config.variables[btn.dataset.evDel];
      scheduleAutoSave();
      renderCurrentView();
    };
  });

  const pickWsBtn = document.getElementById('stPickWsRootBtn');
  if (pickWsBtn && typeof pickFolderWithButton === 'function') {
    pickWsBtn.onclick = () => pickFolderWithButton(pickWsBtn, p => {
      const inp = document.getElementById('stWorkspaceRoot');
      if (inp) inp.value = p;
    });
  }

  const triggerImport = mode => {
    const inp = document.createElement('input');
    inp.type = 'file';
    inp.accept = '.json,application/json';
    inp.onchange = () => {
      const f = inp.files && inp.files[0];
      if (!f) return;
      const reader = new FileReader();
      reader.onload = async () => {
        try {
          const parsed = JSON.parse(String(reader.result || '{}'));
          const msg = mode === 'merge'
            ? `确定将「${f.name}」增量合并导入当前环境吗？（保留现有服务器池与本地目录）`
            : `确定将「${f.name}」覆盖导入当前环境（未包含的密码需稍后补填）？`;
          const ok = await confirmDialog('导入确认', msg, '确认导入', false);
          if (!ok) return;
          await flushAutoSave();
          state.config = await API.importEnv(parsed, state.activeEnv, mode);
          await reloadEnvListAndConfig();
          toast(mode === 'merge' ? '已增量合并配置' : '配置导入成功，如需补填密码请前往服务器池', 'ok');
        } catch (e) { toast('导入失败：' + e.message, 'err'); }
      };
      reader.readAsText(f);
    };
    inp.click();
  };
  document.getElementById('stImportBtn').onclick = () => triggerImport('replace');
  document.getElementById('stImportMergeBtn').onclick = () => triggerImport('merge');

  document.getElementById('stSaveBtn').onclick = async () => {
    try {
      const mpsRaw = parseInt(document.getElementById('stMaxPerServer').value, 10);
      const maxPerServer = Number.isNaN(mpsRaw) ? 1 : mpsRaw;
      const res = await API.saveSettings({
        maxWorkers: parseInt(document.getElementById('stMaxWorkers').value, 10) || 10,
        maxPerServer,
        listenAddr: document.getElementById('stListenAddr').value.trim(),
        autoOpen: document.getElementById('stAutoOpen').checked,
        theme: state.theme,
        workspaceRoot: document.getElementById('stWorkspaceRoot').value.trim(),
        desktopNotify: document.getElementById('stDesktopNotify').checked
      });
      state.settings = await API.settings();
      renderCurrentView();
      toast(res.restartRequired ? '设置已保存（监听地址重启后生效）' : '运行参数已保存', 'ok');
    } catch (e) { toast(e.message, 'err'); }
  };
}

function openCreateEnvModal() {
  const envs = state.envs || [];
  openModal(
    '新建或克隆环境',
    `<div class="grid-2">
       <div class="field"><label>环境标识 (英文/数字)</label><input class="input mono" id="neId" placeholder="例如 prod 或 staging"></div>
       <div class="field"><label>显示名称</label><input class="input" id="neName" placeholder="例如 生产环境"></div>
     </div>
     <div class="grid-2">
       <div class="field"><label>安全级别</label>
         <select class="select" id="neLevel">
           <option value="dev">开发</option>
           <option value="test" selected>测试</option>
           <option value="prod">生产（红色强警示）</option>
         </select>
       </div>
       <div class="field"><label>复制任务自</label>
         <select class="select" id="neClone">
           <option value="">空白环境</option>
           ${envs.map(e => `<option value="${esc(e.id)}"${e.id === state.activeEnv ? ' selected' : ''}>复制：${esc(e.name)}</option>`).join('')}
         </select>
       </div>
     </div>
     <label style="display:flex;align-items:center;gap:8px;font-size:13px;cursor:pointer">
       <input type="checkbox" id="neClearSrv" checked> 克隆时清空服务器列表（仅复用任务步骤，新环境重新绑机器）
     </label>`,
    `<button class="btn" id="neCancel">取消</button><button class="btn btn-primary" id="neSubmit">创建并切换</button>`
  );
  document.getElementById('neCancel').onclick = closeModal;
  document.getElementById('neSubmit').onclick = async () => {
    const id = document.getElementById('neId').value.trim();
    if (!id) { toast('请填写环境标识', 'err'); return; }
    try {
      await flushAutoSave();
      await API.createEnv({
        id,
        name: document.getElementById('neName').value.trim() || id,
        level: document.getElementById('neLevel').value,
        cloneFrom: document.getElementById('neClone').value,
        clearServers: document.getElementById('neClearSrv').checked
      });
      closeModal();
      state.selectedTaskIds = [];
      state.activePresetId = '';
      await reloadEnvListAndConfig();
      toast('已创建并切换到环境 ' + id, 'ok');
    } catch (e) { toast('创建失败：' + e.message, 'err'); }
  };
}
