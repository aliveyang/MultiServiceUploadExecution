'use strict';

function renderTasksView(root) {
  const cfg = state.config || { servers: [], tasks: [], presets: [] };
  const tasks = cfg.tasks || [];
  const servers = cfg.servers || [];
  const presets = cfg.presets || [];

  const validSel = new Set(state.selectedTaskIds);
  const selectedTasks = tasks.filter(t => validSel.has(t.id));

  let bodyHTML = '';
  if (tasks.length === 0) {
    bodyHTML = `
      <div class="card guide-box">
        <div>
          <h2 style="margin:0 0 6px;font-size:17px">欢迎使用内网发布台，3 步完成首次发布</h2>
          <p class="field-hint" style="margin:0">无需手写 JSON，选中你的项目目录即可自动识别 Java / 前端工程并生成发布步骤。</p>
        </div>
        <div class="guide-steps">
          <div class="guide-step">
            <span class="badge ${servers.length ? 'badge-ok' : 'badge-primary'}">第 1 步</span>
            <strong>添加内网服务器</strong>
            <p>${servers.length ? `当前已录入 ${servers.length} 台服务器，可继续补充或直接进入下一步。` : '先在服务器池填入 IP、账号和登录密码（或选私钥）。'}</p>
            <div><button class="btn btn-sm" id="guideGoServers">${servers.length ? '管理服务器' : '去添加服务器'}</button></div>
          </div>
          <div class="guide-step">
            <span class="badge badge-primary">第 2 步</span>
            <strong>扫描目录自动建任务</strong>
            <p>支持直接选总目录（如 ifrs9），一次性识别里面所有的 Maven JAR 和前端项目。</p>
            <div><button class="btn btn-primary btn-sm" id="guideScanBtn">${IC.scan} 扫描项目目录</button></div>
          </div>
          <div class="guide-step">
            <span class="badge">第 3 步</span>
            <strong>勾选并一键发布</strong>
            <p>一个任务可绑定多台服务器，发布前还能临时跳过打包或剔除单台机器。</p>
            <div><button class="btn btn-sm" id="guideTplBtn">或从模板新建</button></div>
          </div>
        </div>
      </div>`;
  } else {
    const presetBar = `
      <div class="preset-bar">
        <span class="field-hint" style="margin-right:4px">快捷组合：</span>
        <button class="preset-chip${!state.activePresetId ? ' is-active' : ''}" data-preset="">全部自选</button>
        ${presets.map(p => {
          const total = (p.stages || []).reduce((n, s) => n + (s.taskIds || []).length, 0);
          return `<button class="preset-chip${state.activePresetId === p.id ? ' is-active' : ''}" data-preset="${esc(p.id)}">${esc(p.name)}（${total}）</button>`;
        }).join('')}
        <button class="btn btn-ghost btn-sm" id="managePresetsBtn">管理组合</button>
      </div>`;

    const rows = tasks.map(t => {
      const checked = validSel.has(t.id);
      const srvPills = (t.serverIds || []).map(sid => {
        const s = servers.find(x => x.id === sid);
        if (!s) return `<span class="srv-pill is-warn">未知服务器</span>`;
        const noAuth = !s.password && !s.privateKeyPath;
        return `<span class="srv-pill${noAuth ? ' is-warn' : ''}" title="${noAuth ? '尚未补填登录密码或私钥' : esc(s.host)}">${esc(s.name)}</span>`;
      }).join('');
      const activeSteps = (t.steps || []).filter(st => st.enabled !== false).length;

      return `
        <div class="task-row">
          <input type="checkbox" class="task-chk" data-tid="${esc(t.id)}" ${checked ? 'checked' : ''} style="width:16px;height:16px;cursor:pointer">
          <div class="task-main">
            <div class="task-title-line">
              <span class="task-name" data-edit-task="${esc(t.id)}">${esc(t.name)}</span>
              <span class="badge">${esc(CATEGORY_LABEL[t.category] || '任务')}</span>
              <span class="field-hint">${activeSteps}/${(t.steps || []).length} 个步骤</span>
            </div>
            <div class="task-meta">
              ${srvPills || '<span class="badge badge-warn">未绑定服务器</span>'}
              ${t.workDir ? `<span class="mono muted" title="${esc(t.workDir)}">${esc(shortPath(t.workDir))}</span>` : ''}
            </div>
          </div>
          <div style="display:flex;align-items:center;gap:6px">
            <button class="btn btn-sm" data-edit-task="${esc(t.id)}">编辑步骤</button>
            <button class="btn btn-primary btn-sm" data-deploy-one="${esc(t.id)}">${IC.play} 发布</button>
          </div>
        </div>`;
    }).join('');

    bodyHTML = `
      ${presetBar}
      <div class="card task-list">${rows}</div>`;
  }

  root.innerHTML = `
    <div class="page">
      <div class="page-head">
        <div>
          <h1 class="page-title">发布台</h1>
          <div class="page-sub">已选 ${selectedTasks.length} 个任务 · 绑定与步骤改动实时自动保存</div>
        </div>
        <div class="page-actions">
          <button class="btn" id="scanProjectBtn">${IC.scan} 扫描目录导入</button>
          <button class="btn" id="newTaskBtn">${IC.plus} 新建任务</button>
          <button class="btn btn-primary" id="deploySelectedBtn" ${tasks.length === 0 ? 'disabled' : ''}>${IC.play} ${selectedTasks.length ? `发布已选（${selectedTasks.length}）` : '发布全部'}</button>
        </div>
      </div>
      ${bodyHTML}
    </div>`;

  // 绑定事件
  const goServers = document.getElementById('guideGoServers');
  if (goServers) goServers.onclick = () => navigate('servers');
  const guideScan = document.getElementById('guideScanBtn');
  if (guideScan) guideScan.onclick = openScanProjectModal;
  const guideTpl = document.getElementById('guideTplBtn');
  if (guideTpl) guideTpl.onclick = openNewTaskTemplateModal;

  document.getElementById('scanProjectBtn').onclick = openScanProjectModal;
  document.getElementById('newTaskBtn').onclick = openNewTaskTemplateModal;
  document.getElementById('deploySelectedBtn').onclick = () => {
    if (state.activePresetId) {
      const p = (cfg.presets || []).find(x => x.id === state.activePresetId);
      if (p) return openDeployConfirmDrawer({ preset: p });
    }
    const ids = selectedTasks.length ? selectedTasks.map(t => t.id) : tasks.map(t => t.id);
    openDeployConfirmDrawer({ taskIds: ids });
  };

  const managePresetsBtn = document.getElementById('managePresetsBtn');
  if (managePresetsBtn) managePresetsBtn.onclick = openManagePresetsModal;

  root.querySelectorAll('.preset-chip').forEach(btn => {
    btn.onclick = () => {
      const pid = btn.dataset.preset;
      state.activePresetId = pid;
      if (pid) {
        const p = (cfg.presets || []).find(x => x.id === pid);
        const ids = [];
        if (p) (p.stages || []).forEach(st => (st.taskIds || []).forEach(id => ids.push(id)));
        state.selectedTaskIds = ids;
      }
      renderCurrentView();
    };
  });

  root.querySelectorAll('.task-chk').forEach(chk => {
    chk.onchange = () => {
      state.activePresetId = '';
      const tid = chk.dataset.tid;
      const set = new Set(state.selectedTaskIds);
      if (chk.checked) set.add(tid); else set.delete(tid);
      state.selectedTaskIds = [...set];
      renderCurrentView();
    };
  });

  root.querySelectorAll('[data-edit-task]').forEach(el => {
    el.onclick = () => openTaskEditorDrawer(el.dataset.editTask);
  });

  root.querySelectorAll('[data-deploy-one]').forEach(el => {
    el.onclick = () => openDeployConfirmDrawer({ taskIds: [el.dataset.deployOne] });
  });
}

function shortPath(p) {
  if (!p || p.length <= 42) return p;
  return '...' + p.slice(-39);
}

/* ------------------------------------------------------------
   扫描本地项目目录（支持父目录一次导入多个 Java/Web 项目）
   ------------------------------------------------------------ */
function openScanProjectModal() {
  openModal(
    '扫描项目目录自动创建任务',
    `<div class="field">
       <label>选择本地项目目录（或包含多个子项目的父目录，如 ifrs9）</label>
       <div style="display:flex;gap:8px">
         <input class="input mono" id="scanDirInput" placeholder="例如 D:\\code\\chengdu-mysql-i9\\ifrs9">
         <button class="btn" id="scanPickBtn">浏览目录</button>
       </div>
       <div class="field-hint">仅识别 pom.xml / package.json / Dockerfile / go.mod 等构建标识，不会读取任何密钥或配置内容。</div>
     </div>
     <div id="scanResultBox" style="display:flex;flex-direction:column;gap:8px"></div>`,
    `<button class="btn" id="scanCloseBtn">取消</button>
     <button class="btn" id="scanRunBtn">开始扫描</button>
     <button class="btn btn-primary" id="scanImportBtn" hidden>导入所选任务</button>`
  );

  let detected = [];
  const input = document.getElementById('scanDirInput');
  const box = document.getElementById('scanResultBox');
  const importBtn = document.getElementById('scanImportBtn');

  const doScan = async () => {
    const p = input.value.trim();
    if (!p) { toast('请先输入或选择目录路径'); return; }
    box.innerHTML = `<div class="field-hint">正在扫描目录…</div>`;
    try {
      const res = await API.detectProject(p);
      detected = res.projects || [];
      if (detected.length === 0) {
        box.innerHTML = `<div class="badge badge-warn">未识别到常见项目标识（pom.xml / package.json / Dockerfile / go.mod）</div>`;
        importBtn.hidden = true;
        return;
      }
      const srvs = (state.config && state.config.servers) || [];
      const srvPick = srvs.length ? `
        <div class="field" style="margin-top:6px">
          <label>同时为导入的任务绑定服务器（可选）</label>
          <div style="display:flex;gap:6px;flex-wrap:wrap">
            ${srvs.map(s => `<label style="display:inline-flex;align-items:center;gap:4px;font-size:12.5px;cursor:pointer">
              <input type="checkbox" class="scan-srv-chk" value="${esc(s.id)}"> ${esc(s.name)}
            </label>`).join('')}
          </div>
        </div>` : '';

      box.innerHTML = `
        <div class="field-hint">共识别出 ${detected.length} 个项目：</div>
        ${detected.map((d, idx) => `
          <label class="detect-item" style="cursor:pointer">
            <input type="checkbox" class="scan-proj-chk" value="${idx}" checked>
            <div style="flex:1;min-width:0">
              <div style="font-weight:600">${esc(d.suggestedName)} <span class="badge">${esc(CATEGORY_LABEL[d.category] || d.category)}</span></div>
              <div class="field-hint mono">${esc(d.marker)} · ${esc(d.workDir)}</div>
            </div>
          </label>`).join('')}
        ${srvPick}`;
      importBtn.hidden = false;
    } catch (e) {
      box.innerHTML = `<div class="badge badge-danger">${esc(e.message)}</div>`;
      importBtn.hidden = true;
    }
  };

  document.getElementById('scanPickBtn').onclick = async () => {
    try {
      const r = await API.pickPath('folder');
      if (r && r.path) {
        input.value = r.path;
        doScan();
      }
    } catch (e) { toast('打开目录选择器失败：' + e.message, 'err'); }
  };
  document.getElementById('scanRunBtn').onclick = doScan;
  document.getElementById('scanCloseBtn').onclick = closeModal;

  importBtn.onclick = () => {
    const idxs = [...box.querySelectorAll('.scan-proj-chk:checked')].map(c => parseInt(c.value, 10));
    if (!idxs.length) { toast('请至少勾选一个项目'); return; }
    const bindSrvIds = [...box.querySelectorAll('.scan-srv-chk:checked')].map(c => c.value);
    const tasks = state.config.tasks || (state.config.tasks = []);

    idxs.forEach(i => {
      const draft = JSON.parse(JSON.stringify(detected[i].task));
      // 保证 ID 与名称唯一
      let id = draft.id, n = 2;
      while (tasks.some(t => t.id === id)) { id = draft.id + '-' + (n++); }
      draft.id = id;
      draft.serverIds = bindSrvIds.slice();
      (draft.steps || []).forEach(st => { st.id = uid('st'); });
      tasks.push(draft);
    });

    closeModal();
    scheduleAutoSave(true);
    toast(`已成功导入 ${idxs.length} 个发布任务`, 'ok');
    renderCurrentView();
  };
}

/* ------------------------------------------------------------
   从模板新建单个任务
   ------------------------------------------------------------ */
function openNewTaskTemplateModal() {
  openModal(
    '新建发布任务',
    `<div class="field-hint">选择最贴近你的场景模板，生成后可自由增删和拖拽调整步骤：</div>
     <div class="grid-2">
       <button class="card btn" style="height:auto;padding:14px;flex-direction:column;align-items:flex-start" data-tpl="java">
         <strong>Java / Maven 服务</strong>
         <span class="field-hint">Maven 打包 → 备份并上传 JAR → 重启 → 健康检查</span>
       </button>
       <button class="card btn" style="height:auto;padding:14px;flex-direction:column;align-items:flex-start" data-tpl="web">
         <strong>前端静态站点</strong>
         <span class="field-hint">npm build → 备份并清空目录传 dist → 重载 Nginx</span>
       </button>
       <button class="card btn" style="height:auto;padding:14px;flex-direction:column;align-items:flex-start" data-tpl="docker">
         <strong>Docker Compose</strong>
         <span class="field-hint">同步目录 → docker compose up -d --build</span>
       </button>
       <button class="card btn" style="height:auto;padding:14px;flex-direction:column;align-items:flex-start" data-tpl="script">
         <strong>纯远端脚本</strong>
         <span class="field-hint">直接在选定服务器上执行命令或维护脚本</span>
       </button>
     </div>`,
    `<button class="btn" id="tplCancelBtn">取消</button>`
  );
  document.getElementById('tplCancelBtn').onclick = closeModal;
  document.getElementById('modalBody').querySelectorAll('[data-tpl]').forEach(btn => {
    btn.onclick = () => {
      const t = TASK_TEMPLATES[btn.dataset.tpl]();
      const tasks = state.config.tasks || (state.config.tasks = []);
      let name = t.name, idx = 2;
      while (tasks.some(x => x.name === name)) { name = t.name + '-' + (idx++); }
      t.name = name;
      tasks.push(t);
      closeModal();
      scheduleAutoSave(true);
      openTaskEditorDrawer(t.id);
      renderCurrentView();
    };
  });
}

/* ------------------------------------------------------------
   自由积木步骤编辑器抽屉
   ------------------------------------------------------------ */
function openTaskEditorDrawer(taskId) {
  const task = (state.config.tasks || []).find(t => t.id === taskId);
  if (!task) return;
  const servers = (state.config && state.config.servers) || [];

  const renderDrawerContent = () => {
    const body = document.getElementById('drawerBody');
    if (!body) return;
    const srvSelHTML = servers.length
      ? servers.map(s => {
          const on = (task.serverIds || []).includes(s.id);
          return `<label class="preset-chip${on ? ' is-active' : ''}" style="cursor:pointer">
            <input type="checkbox" class="ed-srv-chk" value="${esc(s.id)}" ${on ? 'checked' : ''} hidden>
            ${esc(s.name)} <span class="mono" style="font-size:11px;opacity:0.75">(${esc(s.host)})</span>
          </label>`;
        }).join('')
      : `<span class="field-hint">暂无服务器，请先到「服务器池」添加后再绑定。</span>`;

    const stepsHTML = (task.steps || []).map((st, idx) => renderStepCard(st, idx)).join('');

    body.innerHTML = `
      <div class="card" style="padding:14px;display:flex;flex-direction:column;gap:12px">
        <div class="grid-2">
          <div class="field">
            <label>任务名称</label>
            <input class="input" id="edTaskName" value="${esc(task.name)}">
          </div>
          <div class="field">
            <label>项目类型</label>
            <select class="select" id="edTaskCat">
              <option value="java"${task.category === 'java' ? ' selected' : ''}>Java 服务</option>
              <option value="web"${task.category === 'web' ? ' selected' : ''}>前端站点</option>
              <option value="docker"${task.category === 'docker' ? ' selected' : ''}>容器服务</option>
              <option value="script"${task.category === 'script' ? ' selected' : ''}>脚本任务</option>
            </select>
          </div>
        </div>
        <div class="field">
          <label>项目本地目录（本机命令和相对上传路径都默认从这里起步，无需手写 cd）</label>
          <div style="display:flex;gap:8px">
            <input class="input mono" id="edTaskWorkDir" value="${esc(task.workDir || '')}" placeholder="例如 D:\\code\\chengdu-mysql-i9\\ifrs9\\ifrs9-app">
            <button class="btn" type="button" id="edPickWorkDir">浏览</button>
          </div>
        </div>
        <div class="field">
          <label>目标服务器（可同时选多台，一对多发布）</label>
          <div style="display:flex;gap:6px;flex-wrap:wrap">${srvSelHTML}</div>
        </div>
      </div>

      <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap">
        <strong style="font-size:14.5px">发布步骤（按顺序执行，可拖拽调整）</strong>
        <div style="display:flex;gap:6px;flex-wrap:wrap">
          <button class="btn btn-sm" data-add-step="local_cmd">+ 本地命令</button>
          <button class="btn btn-sm" data-add-step="upload">+ 上传文件</button>
          <button class="btn btn-sm" data-add-step="remote_cmd">+ 远端命令</button>
          <button class="btn btn-sm" data-add-step="health_check">+ 健康检查</button>
        </div>
      </div>

      <div class="step-list" id="edStepList">
        ${stepsHTML || '<div class="field-hint">当前还没有步骤，点击上方按钮添加积木。</div>'}
      </div>`;

    bindTaskEditorEvents(task, renderDrawerContent);
  };

  openDrawer(
    task.name,
    '所有修改即时自动保存，无需额外点击保存按钮',
    '',
    `<button class="btn btn-danger btn-sm" id="edDeleteTaskBtn" style="margin-right:auto">${IC.trash} 删除任务</button>
     <button class="btn" id="edDupTaskBtn">复制任务</button>
     <button class="btn btn-primary" id="edDeployTaskBtn">${IC.play} 立即发布</button>`
  );
  renderDrawerContent();

  document.getElementById('edDeleteTaskBtn').onclick = async () => {
    const ok = await confirmDialog('删除任务', `确定删除发布任务「${task.name}」吗？`, '确认删除', true);
    if (!ok) return;
    state.config.tasks = state.config.tasks.filter(t => t.id !== task.id);
    closeDrawer();
    scheduleAutoSave(true);
    renderCurrentView();
  };
  document.getElementById('edDupTaskBtn').onclick = () => {
    const cp = JSON.parse(JSON.stringify(task));
    cp.id = uid('task');
    cp.name = task.name + '-copy';
    (cp.steps || []).forEach(st => { st.id = uid('st'); });
    state.config.tasks.push(cp);
    scheduleAutoSave(true);
    openTaskEditorDrawer(cp.id);
    renderCurrentView();
  };
  document.getElementById('edDeployTaskBtn').onclick = () => {
    closeDrawer();
    openDeployConfirmDrawer({ taskIds: [task.id] });
  };
}

function renderStepCard(st, idx) {
  const on = st.enabled !== false;
  const meta = STEP_META[st.type] || { label: st.type };
  let fieldsHTML = '';

  if (st.type === 'local_cmd') {
    const runOnce = st.runOnce !== false;
    fieldsHTML = `
      <div class="field">
        <label>执行命令（多行将按顺序执行）</label>
        <textarea class="textarea" data-st-field="command" data-idx="${idx}" placeholder="例如 mvn clean package -DskipTests">${esc(st.command || '')}</textarea>
      </div>
      <details class="step-adv">
        <summary>更多选项（工作目录覆盖、多机执行策略）</summary>
        <div style="margin-top:8px;display:flex;flex-direction:column;gap:8px">
          <div class="field">
            <label>单独指定工作目录（留空则沿用任务项目目录）</label>
            <input class="input mono" data-st-field="workDir" data-idx="${idx}" value="${esc(st.workDir || '')}">
          </div>
          <label style="display:flex;align-items:center;gap:8px;font-size:12.5px;cursor:pointer">
            <input type="checkbox" data-st-bool="runOnce" data-idx="${idx}" ${runOnce ? 'checked' : ''}>
            任务绑定多台服务器时，本机命令只执行一次（推荐）
          </label>
        </div>
      </details>`;
  } else if (st.type === 'upload') {
    fieldsHTML = `
      <div class="grid-2">
        <div class="field">
          <label>本地路径（支持 target/*.jar 通配符）</label>
          <input class="input mono" data-st-field="localPath" data-idx="${idx}" value="${esc(st.localPath || '')}" placeholder="例如 target/*.jar 或 dist">
        </div>
        <div class="field">
          <label>服务器目标路径</label>
          <input class="input mono" data-st-field="remotePath" data-idx="${idx}" value="${esc(st.remotePath || '')}" placeholder="例如 /opt/apps/ifrs9/">
        </div>
      </div>
      <div style="display:flex;gap:16px;flex-wrap:wrap;font-size:12.5px">
        <label style="display:inline-flex;align-items:center;gap:6px;cursor:pointer">
          <input type="checkbox" data-st-bool="backupRemote" data-idx="${idx}" ${st.backupRemote ? 'checked' : ''}> 上传前自动备份旧版本 (.bak)
        </label>
        <label style="display:inline-flex;align-items:center;gap:6px;cursor:pointer">
          <input type="checkbox" data-st-bool="cleanRemote" data-idx="${idx}" ${st.cleanRemote ? 'checked' : ''}> 上传前清空目标目录
        </label>
      </div>
      <details class="step-adv">
        <summary>排除规则（可选，如 *.log, *.map）</summary>
        <div class="field" style="margin-top:8px">
          <input class="input mono" data-st-csv="exclude" data-idx="${idx}" value="${esc((st.exclude || []).join(', '))}" placeholder="用逗号分隔，例如 .git, node_modules, *.map">
        </div>
      </details>`;
  } else if (st.type === 'remote_cmd') {
    fieldsHTML = `
      <div class="field">
        <label>远端执行命令</label>
        <textarea class="textarea" data-st-field="command" data-idx="${idx}" placeholder="例如 cd /opt/apps && nohup java -jar app.jar > app.log 2>&1 &">${esc(st.command || '')}</textarea>
      </div>
      <div class="snippet-row">
        <span class="field-hint">常用片段：</span>
        ${REMOTE_SNIPPETS.map((sn, sIdx) => `<button type="button" class="snippet-btn" data-snippet="${sIdx}" data-idx="${idx}">${esc(sn.label)}</button>`).join('')}
      </div>
      <details class="step-adv">
        <summary>失败兜底命令（可选）</summary>
        <div class="field" style="margin-top:8px">
          <input class="input mono" data-st-field="onFailCommand" data-idx="${idx}" value="${esc(st.onFailCommand || '')}" placeholder="当上面命令执行失败时自动触发的补救命令">
        </div>
      </details>`;
  } else if (st.type === 'health_check') {
    const mode = st.checkMode || 'tcp';
    fieldsHTML = `
      <div class="grid-2">
        <div class="field">
          <label>探测方式</label>
          <select class="select" data-st-field="checkMode" data-idx="${idx}">
            <option value="tcp"${mode === 'tcp' ? ' selected' : ''}>TCP 端口探测</option>
            <option value="http"${mode === 'http' ? ' selected' : ''}>HTTP 接口检查</option>
          </select>
        </div>
        ${mode === 'http'
          ? `<div class="field"><label>接口地址</label><input class="input mono" data-st-field="checkURL" data-idx="${idx}" value="${esc(st.checkURL || '')}" placeholder="http://127.0.0.1:8080/actuator/health"></div>`
          : `<div class="field"><label>监听端口号</label><input class="input mono" type="number" data-st-num="checkPort" data-idx="${idx}" value="${st.checkPort || 8080}"></div>`}
      </div>
      <details class="step-adv">
        <summary>超时与轮询间隔（默认 ${st.timeoutSec || 60}s / ${st.intervalSec || 2}s）</summary>
        <div class="grid-2" style="margin-top:8px">
          <div class="field"><label>最大等待秒数</label><input class="input" type="number" data-st-num="timeoutSec" data-idx="${idx}" value="${st.timeoutSec || 60}"></div>
          <div class="field"><label>探测间隔秒数</label><input class="input" type="number" data-st-num="intervalSec" data-idx="${idx}" value="${st.intervalSec || 2}"></div>
        </div>
      </details>`;
  }

  return `
    <div class="step-card${on ? '' : ' is-off'}" draggable="true" data-step-idx="${idx}">
      <div class="step-hd">
        <span class="drag-handle" title="拖拽调整顺序">${IC.grip}</span>
        <span class="step-type-tag">${esc(meta.label)}</span>
        <input class="input" style="height:28px;flex:1;font-weight:600" data-st-field="name" data-idx="${idx}" value="${esc(st.name || meta.label)}">
        <button type="button" class="switch${on ? ' on' : ''}" data-st-toggle="${idx}" title="${on ? '启用中' : '已跳过'}"></button>
        <button type="button" class="btn btn-ghost btn-sm" data-st-del="${idx}" title="删除步骤">${IC.trash}</button>
      </div>
      ${fieldsHTML}
    </div>`;
}

function bindTaskEditorEvents(task, rerender) {
  const body = document.getElementById('drawerBody');
  const syncTaskView = () => { scheduleAutoSave(); renderCurrentView(); };

  document.getElementById('edTaskName').oninput = e => { task.name = e.target.value; syncTaskView(); };
  document.getElementById('edTaskCat').onchange = e => { task.category = e.target.value; syncTaskView(); };
  document.getElementById('edTaskWorkDir').oninput = e => { task.workDir = e.target.value; syncTaskView(); };
  document.getElementById('edPickWorkDir').onclick = async () => {
    try {
      const r = await API.pickPath('folder');
      if (r && r.path) {
        task.workDir = r.path;
        document.getElementById('edTaskWorkDir').value = r.path;
        syncTaskView();
      }
    } catch (e) { toast('目录选择失败：' + e.message, 'err'); }
  };

  body.querySelectorAll('.ed-srv-chk').forEach(chk => {
    chk.onchange = () => {
      const list = [...body.querySelectorAll('.ed-srv-chk:checked')].map(c => c.value);
      task.serverIds = list;
      chk.parentElement.classList.toggle('is-active', chk.checked);
      syncTaskView();
    };
  });

  body.querySelectorAll('[data-add-step]').forEach(btn => {
    btn.onclick = () => {
      const type = btn.dataset.addStep;
      const step = { id: uid('st'), type, name: STEP_META[type].label };
      if (type === 'local_cmd') { step.runOnce = true; step.command = ''; }
      if (type === 'upload') { step.backupRemote = true; }
      if (type === 'health_check') { step.checkMode = 'tcp'; step.checkPort = 8080; step.timeoutSec = 60; step.intervalSec = 2; }
      task.steps = task.steps || [];
      task.steps.push(step);
      scheduleAutoSave();
      rerender();
      renderCurrentView();
    };
  });

  body.querySelectorAll('[data-st-field]').forEach(el => {
    const idx = parseInt(el.dataset.idx, 10);
    const key = el.dataset.stField;
    const handler = () => {
      task.steps[idx][key] = el.value;
      scheduleAutoSave();
      if (key === 'checkMode') rerender();
    };
    el.oninput = handler;
    el.onchange = handler;
  });

  body.querySelectorAll('[data-st-num]').forEach(el => {
    const idx = parseInt(el.dataset.idx, 10);
    const key = el.dataset.stNum;
    el.oninput = () => {
      const n = parseInt(el.value, 10);
      if (!isNaN(n)) { task.steps[idx][key] = n; scheduleAutoSave(); }
    };
  });

  body.querySelectorAll('[data-st-bool]').forEach(el => {
    const idx = parseInt(el.dataset.idx, 10);
    const key = el.dataset.stBool;
    el.onchange = () => { task.steps[idx][key] = el.checked; scheduleAutoSave(); };
  });

  body.querySelectorAll('[data-st-csv]').forEach(el => {
    const idx = parseInt(el.dataset.idx, 10);
    const key = el.dataset.stCsv;
    el.oninput = () => {
      task.steps[idx][key] = el.value.split(',').map(x => x.trim()).filter(Boolean);
      scheduleAutoSave();
    };
  });

  body.querySelectorAll('[data-st-toggle]').forEach(el => {
    el.onclick = () => {
      const idx = parseInt(el.dataset.stToggle, 10);
      task.steps[idx].enabled = task.steps[idx].enabled === false;
      scheduleAutoSave();
      rerender();
      renderCurrentView();
    };
  });

  body.querySelectorAll('[data-st-del]').forEach(el => {
    el.onclick = () => {
      const idx = parseInt(el.dataset.stDel, 10);
      task.steps.splice(idx, 1);
      scheduleAutoSave();
      rerender();
      renderCurrentView();
    };
  });

  body.querySelectorAll('[data-snippet]').forEach(btn => {
    btn.onclick = () => {
      const idx = parseInt(btn.dataset.idx, 10);
      const sn = REMOTE_SNIPPETS[parseInt(btn.dataset.snippet, 10)];
      if (!sn) return;
      task.steps[idx].command = sn.cmd;
      scheduleAutoSave();
      rerender();
    };
  });

  // 拖拽排序
  let dragFrom = -1;
  body.querySelectorAll('.step-card').forEach(card => {
    card.ondragstart = () => { dragFrom = parseInt(card.dataset.stepIdx, 10); card.classList.add('is-dragging'); };
    card.ondragend = () => { card.classList.remove('is-dragging'); dragFrom = -1; };
    card.ondragover = e => { e.preventDefault(); };
    card.ondrop = e => {
      e.preventDefault();
      const to = parseInt(card.dataset.stepIdx, 10);
      if (dragFrom < 0 || dragFrom === to) return;
      const moved = task.steps.splice(dragFrom, 1)[0];
      task.steps.splice(to, 0, moved);
      scheduleAutoSave();
      rerender();
    };
  });
}

/* ------------------------------------------------------------
   常用组合管理弹窗（替代手填 Stage 数字，直观划分波次）
   ------------------------------------------------------------ */
function openManagePresetsModal() {
  const cfg = state.config;
  cfg.presets = cfg.presets || [];
  const tasks = cfg.tasks || [];

  const renderBody = () => {
    const bd = document.getElementById('modalBody');
    if (!bd) return;
    bd.innerHTML = `
      <div class="field-hint">把常用任务存为组合，还可分“第1批（先发）”和“第2批（成功后发）”替代复杂编号。</div>
      ${cfg.presets.map((p, pIdx) => `
        <div class="card" style="padding:12px;display:flex;flex-direction:column;gap:8px">
          <div style="display:flex;align-items:center;gap:8px">
            <input class="input" style="height:30px;font-weight:600" data-pr-name="${pIdx}" value="${esc(p.name)}">
            <button class="btn btn-ghost btn-sm" data-pr-del="${pIdx}">${IC.trash}</button>
          </div>
          ${(p.stages || []).map((st, sIdx) => `
            <div style="padding:8px;border-radius:6px;background:var(--surface-2);display:flex;flex-direction:column;gap:6px">
              <div style="display:flex;align-items:center;justify-content:space-between">
                <strong style="font-size:12.5px">第 ${sIdx + 1} 批执行</strong>
                ${p.stages.length > 1 ? `<button class="btn btn-ghost btn-sm" data-pr-del-stage="${pIdx}:${sIdx}">移除此批</button>` : ''}
              </div>
              <div style="display:flex;gap:6px;flex-wrap:wrap">
                ${tasks.map(t => {
                  const on = (st.taskIds || []).includes(t.id);
                  return `<label class="preset-chip${on ? ' is-active' : ''}" style="height:26px;font-size:12px">
                    <input type="checkbox" data-pr-chk="${pIdx}:${sIdx}" value="${esc(t.id)}" ${on ? 'checked' : ''} hidden>
                    ${esc(t.name)}
                  </label>`;
                }).join('')}
              </div>
            </div>`).join('')}
          <div><button class="btn btn-sm" data-pr-add-stage="${pIdx}">+ 增加下一批（前一批全成功后再发）</button></div>
        </div>`).join('') || '<div class="field-hint">暂无自定义组合。</div>'}
      <button class="btn" id="addPresetBtn">${IC.plus} 新增组合</button>`;

    document.getElementById('addPresetBtn').onclick = () => {
      cfg.presets.push({ id: uid('pre'), name: '常用发布组合', stages: [{ name: '第 1 批', taskIds: tasks.map(t => t.id) }] });
      scheduleAutoSave();
      renderBody();
      renderCurrentView();
    };
    bd.querySelectorAll('[data-pr-name]').forEach(el => {
      el.oninput = () => { cfg.presets[parseInt(el.dataset.prName, 10)].name = el.value; scheduleAutoSave(); renderCurrentView(); };
    });
    bd.querySelectorAll('[data-pr-del]').forEach(el => {
      el.onclick = () => {
        cfg.presets.splice(parseInt(el.dataset.prDel, 10), 1);
        scheduleAutoSave(); renderBody(); renderCurrentView();
      };
    });
    bd.querySelectorAll('[data-pr-add-stage]').forEach(el => {
      el.onclick = () => {
        const p = cfg.presets[parseInt(el.dataset.prAddStage, 10)];
        p.stages.push({ name: '第 ' + (p.stages.length + 1) + ' 批', taskIds: [] });
        scheduleAutoSave(); renderBody();
      };
    });
    bd.querySelectorAll('[data-pr-del-stage]').forEach(el => {
      el.onclick = () => {
        const [pi, si] = el.dataset.prDelStage.split(':').map(Number);
        cfg.presets[pi].stages.splice(si, 1);
        scheduleAutoSave(); renderBody(); renderCurrentView();
      };
    });
    bd.querySelectorAll('[data-pr-chk]').forEach(chk => {
      chk.onchange = () => {
        const [pi, si] = chk.dataset.prChk.split(':').map(Number);
        const st = cfg.presets[pi].stages[si];
        const set = new Set(st.taskIds || []);
        if (chk.checked) set.add(chk.value); else set.delete(chk.value);
        st.taskIds = [...set];
        scheduleAutoSave(); renderBody(); renderCurrentView();
      };
    });
  };

  openModal('管理常用组合', '', `<button class="btn btn-primary" id="prDoneBtn">完成</button>`);
  renderBody();
  document.getElementById('prDoneBtn').onclick = closeModal;
}
