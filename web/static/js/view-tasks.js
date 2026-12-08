'use strict';

const STEP_SHORT_LABEL = {
  local_cmd: '本地',
  upload: '上传',
  remote_cmd: '远端',
  health_check: '探活'
};

function getFilteredTasks(tasks) {
  const q = (state.taskQuery || '').trim().toLowerCase();
  const catFilter = (state.taskCategoryFilter || '').trim().toLowerCase();
  const tagFilter = (state.taskTagFilter || '').trim();
  return tasks.filter(t => {
    if (catFilter && (t.category || 'script').toLowerCase() !== catFilter) {
      return false;
    }
    if (tagFilter && !(t.tags || []).includes(tagFilter)) {
      return false;
    }
    if (!q) return true;
    const name = (t.name || '').toLowerCase();
    const cat = (CATEGORY_LABEL[t.category] || t.category || '').toLowerCase();
    const tags = (t.tags || []).join(' ').toLowerCase();
    return name.includes(q) || cat.includes(q) || tags.includes(q);
  });
}

const STRATEGY_BADGE = {
  rolling: '逐台滚动',
  canary: '金丝雀'
};

function renderTaskRowsHTML(visibleTasks, servers, validSel) {
  if (visibleTasks.length === 0) {
    return `<div style="padding:28px;text-align:center" class="field-hint">没有匹配当前筛选条件的发布任务</div>`;
  }
  return visibleTasks.map(t => {
    const checked = validSel.has(t.id);
    const srvPills = (t.serverIds || []).map(sid => {
      const s = servers.find(x => x.id === sid);
      if (!s) return `<span class="srv-pill is-warn">未知服务器</span>`;
      const noAuth = !s.password && !s.privateKeyPath;
      return `<span class="srv-pill${noAuth ? ' is-warn' : ''}" title="${noAuth ? '尚未补填登录密码或私钥' : esc(s.host)}">${esc(s.name)}</span>`;
    }).join('');
    const enabledSteps = (t.steps || []).filter(st => st.enabled !== false);
    const stepChain = enabledSteps.map(st => `<span class="step-chip">${esc(STEP_SHORT_LABEL[st.type] || st.type)}</span>`).join('<span class="step-chain-sep">→</span>');
    const stgBadge = STRATEGY_BADGE[t.deployStrategy] ? `<span class="badge badge-warn">${STRATEGY_BADGE[t.deployStrategy]}</span>` : '';
    const tagBadges = (t.tags || []).map(tag => `<span class="badge">${esc(tag)}</span>`).join('');

    return `
      <div class="task-row" draggable="true" data-task-row="${esc(t.id)}">
        <span class="task-drag-handle" title="拖拽调整顺序">${IC.grip}</span>
        <input type="checkbox" class="task-chk" data-tid="${esc(t.id)}" ${checked ? 'checked' : ''} style="width:16px;height:16px;cursor:pointer">
        <div class="task-main">
          <div class="task-title-line">
            <span class="task-name" data-edit-task="${esc(t.id)}">${esc(t.name)}</span>
            <span class="badge">${esc(CATEGORY_LABEL[t.category] || '任务')}</span>
            ${stgBadge}
            ${tagBadges}
            ${stepChain ? `<span class="step-chain">${stepChain}</span>` : `<span class="field-hint">0 个启用步骤</span>`}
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
}

function renderTasksView(root) {
  const cfg = state.config || { servers: [], tasks: [], presets: [] };
  const tasks = cfg.tasks || [];
  const servers = cfg.servers || [];
  const presets = cfg.presets || [];

  const validSel = new Set(state.selectedTaskIds);
  const selectedTasks = tasks.filter(t => validSel.has(t.id));
  const visibleTasks = getFilteredTasks(tasks);

  let bodyHTML = '';
  if (tasks.length === 0) {
    bodyHTML = `
      <div class="card guide-box">
        <div>
          <h2 style="margin:0 0 6px;font-size:17px">欢迎使用内网发布台，3 步完成首次发布</h2>
          <p class="field-hint" style="margin:0">无需手写 JSON，从可自定义的发布模板快速创建任务，自由组合编译、上传与重启步骤。</p>
        </div>
        <div class="guide-steps">
          <div class="guide-step">
            <span class="badge ${servers.length ? 'badge-ok' : 'badge-primary'}">第 1 步</span>
            <strong>添加内网服务器</strong>
            <p>${servers.length ? `当前已录入 ${servers.length} 台服务器，可继续补充或直接进入下一步。` : '先在服务器池填入 IP、账号和登录密码（或私钥路径）。'}</p>
            <div><button class="btn btn-sm" id="guideGoServers">${servers.length ? '管理服务器' : '去添加服务器'}</button></div>
          </div>
          <div class="guide-step">
            <span class="badge badge-primary">第 2 步</span>
            <strong>从模板创建发布任务</strong>
            <p>内置 Java / 前端 / 容器 / 脚本模板，均支持直接修改内容或新增自定义模板。</p>
            <div><button class="btn btn-primary btn-sm" id="guideTplBtn">${IC.plus} 选择模板新建</button></div>
          </div>
          <div class="guide-step">
            <span class="badge">第 3 步</span>
            <strong>自定义模板并一键发布</strong>
            <p>一个任务可绑定多台服务器，任务步骤也可随时「存为模板」反复复用。</p>
            <div><button class="btn btn-sm" id="guideAddTplBtn">新增自定义模板</button></div>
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

    const allTags = [...new Set(tasks.flatMap(t => t.tags || []).filter(Boolean))];
    const filterStrip = `
      <div class="filter-strip">
        <button type="button" class="filter-pill${!state.taskCategoryFilter ? ' is-active' : ''}" data-cat-filter="">全部分类</button>
        ${['java', 'web', 'docker', 'script'].map(cat =>
          `<button type="button" class="filter-pill${state.taskCategoryFilter === cat ? ' is-active' : ''}" data-cat-filter="${cat}">${esc(CATEGORY_LABEL[cat])}</button>`
        ).join('')}
        ${allTags.length ? `<span style="width:1px;height:16px;background:var(--border);margin:0 4px"></span>` : ''}
        ${allTags.map(tag =>
          `<button type="button" class="filter-pill${state.taskTagFilter === tag ? ' is-active' : ''}" data-tag-filter="${esc(tag)}">#${esc(tag)}</button>`
        ).join('')}
      </div>`;

    const toolbar = `
      <div class="task-toolbar">
        <div style="display:flex;align-items:center;gap:12px;flex-wrap:wrap">
          <label style="display:inline-flex;align-items:center;gap:8px;font-size:12.5px;cursor:pointer;color:var(--text-2)">
            <input type="checkbox" id="taskSelectAllChk" style="width:15px;height:15px;cursor:pointer">
            <span id="taskSelectAllLabel" class="num">全选可见（${visibleTasks.filter(t => validSel.has(t.id)).length}/${visibleTasks.length}）</span>
          </label>
          ${filterStrip}
        </div>
        <div class="task-search">
          <span class="task-search-ic">${IC.search}</span>
          <input class="input" id="taskSearchInput" placeholder="搜索任务名或标签…" value="${esc(state.taskQuery || '')}">
        </div>
      </div>`;

    bodyHTML = `
      ${presetBar}
      <div class="card task-list">
        ${toolbar}
        <div id="taskListBody">${renderTaskRowsHTML(visibleTasks, servers, validSel)}</div>
      </div>`;
  }

  const envObj = state.envs.find(e => e.id === state.activeEnv) || { level: 'test' };
  const isProd = envObj.level === 'prod';
  const prodMustPick = isProd && selectedTasks.length === 0 && !state.activePresetId;
  const deployBtnLabel = selectedTasks.length
    ? `发布已选（${selectedTasks.length}）`
    : (isProd ? '请先勾选任务' : '发布全部');

  root.innerHTML = `
    <div class="page">
      <div class="page-head">
        <div>
          <h1 class="page-title">发布台</h1>
          <div class="page-sub num">已选 ${selectedTasks.length} 个任务 · 绑定与步骤改动实时自动保存${isProd ? ' · 生产环境禁止未勾选全量误发' : ''}</div>
        </div>
        <div class="page-actions">
          <button class="btn" id="manageTplsBtn">管理模板</button>
          <button class="btn" id="newTaskBtn">${IC.plus} 新建任务</button>
          <button class="btn btn-primary" id="deploySelectedBtn" ${(tasks.length === 0 || prodMustPick) ? 'disabled' : ''}>${IC.play} ${deployBtnLabel}</button>
        </div>
      </div>
      ${bodyHTML}
    </div>`;

  // 绑定事件
  const goServers = document.getElementById('guideGoServers');
  if (goServers) goServers.onclick = () => navigate('servers');
  const guideTpl = document.getElementById('guideTplBtn');
  if (guideTpl) guideTpl.onclick = openNewTaskTemplateModal;
  const guideAddTpl = document.getElementById('guideAddTplBtn');
  if (guideAddTpl) guideAddTpl.onclick = () => openTemplateEditorDrawer(null);

  document.getElementById('manageTplsBtn').onclick = openNewTaskTemplateModal;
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

  const syncSelectAllState = () => {
    const vis = getFilteredTasks(tasks);
    const set = new Set(state.selectedTaskIds);
    const visSel = vis.filter(t => set.has(t.id)).length;
    const allChk = document.getElementById('taskSelectAllChk');
    const allLbl = document.getElementById('taskSelectAllLabel');
    if (allChk) {
      allChk.checked = vis.length > 0 && visSel === vis.length;
      allChk.indeterminate = visSel > 0 && visSel < vis.length;
    }
    if (allLbl) allLbl.textContent = `全选可见（${visSel}/${vis.length}）`;
  };

  const bindRowEvents = () => {
    const bodyEl = document.getElementById('taskListBody') || root;
    bodyEl.querySelectorAll('.task-chk').forEach(chk => {
      chk.onchange = () => {
        state.activePresetId = '';
        const tid = chk.dataset.tid;
        const set = new Set(state.selectedTaskIds);
        if (chk.checked) set.add(tid); else set.delete(tid);
        state.selectedTaskIds = [...set];
        renderCurrentView();
      };
    });
    bodyEl.querySelectorAll('[data-edit-task]').forEach(el => {
      el.onclick = () => openTaskEditorDrawer(el.dataset.editTask);
    });
    bodyEl.querySelectorAll('[data-deploy-one]').forEach(el => {
      el.onclick = () => openDeployConfirmDrawer({ taskIds: [el.dataset.deployOne] });
    });

    let dragTaskId = '';
    bodyEl.querySelectorAll('[data-task-row]').forEach(row => {
      row.ondragstart = () => { dragTaskId = row.dataset.taskRow; row.classList.add('is-dragging'); };
      row.ondragend = () => { row.classList.remove('is-dragging'); dragTaskId = ''; };
      row.ondragover = e => { e.preventDefault(); };
      row.ondrop = e => {
        e.preventDefault();
        const toId = row.dataset.taskRow;
        if (!dragTaskId || !toId || dragTaskId === toId) return;
        const fromIdx = tasks.findIndex(x => x.id === dragTaskId);
        const toIdx = tasks.findIndex(x => x.id === toId);
        if (fromIdx < 0 || toIdx < 0) return;
        const moved = tasks.splice(fromIdx, 1)[0];
        tasks.splice(toIdx, 0, moved);
        scheduleAutoSave();
        renderCurrentView();
      };
    });
  };

  root.querySelectorAll('[data-cat-filter]').forEach(btn => {
    btn.onclick = () => {
      state.taskCategoryFilter = btn.dataset.catFilter;
      renderCurrentView();
    };
  });
  root.querySelectorAll('[data-tag-filter]').forEach(btn => {
    btn.onclick = () => {
      const t = btn.dataset.tagFilter;
      state.taskTagFilter = state.taskTagFilter === t ? '' : t;
      renderCurrentView();
    };
  });

  syncSelectAllState();
  bindRowEvents();

  const selectAllChk = document.getElementById('taskSelectAllChk');
  if (selectAllChk) {
    selectAllChk.onchange = () => {
      state.activePresetId = '';
      const vis = getFilteredTasks(tasks);
      const set = new Set(state.selectedTaskIds);
      if (selectAllChk.checked) {
        vis.forEach(t => set.add(t.id));
      } else {
        vis.forEach(t => set.delete(t.id));
      }
      state.selectedTaskIds = [...set];
      renderCurrentView();
    };
  }

  const searchInp = document.getElementById('taskSearchInput');
  if (searchInp) {
    searchInp.oninput = () => {
      state.taskQuery = searchInp.value;
      const listBody = document.getElementById('taskListBody');
      if (listBody) {
        const vis = getFilteredTasks(tasks);
        listBody.innerHTML = renderTaskRowsHTML(vis, servers, new Set(state.selectedTaskIds));
        syncSelectAllState();
        bindRowEvents();
      }
    };
  }
}

async function pickFolderWithButton(btn, onPicked) {
  if (!btn || btn.disabled) return;
  const origText = btn.textContent;
  btn.disabled = true;
  btn.textContent = '等待选择…';
  try {
    const r = await API.pickPath('folder');
    if (r && r.status === 'error') {
      toast('目录选择失败：' + (r.error || '未知错误'), 'err');
      return;
    }
    if (r && r.path) {
      await onPicked(r.path);
    }
  } catch (e) {
    toast('目录选择失败：' + e.message, 'err');
  } finally {
    btn.disabled = false;
    btn.textContent = origText;
  }
}

function shortPath(p) {
  if (!p || p.length <= 42) return p;
  return '...' + p.slice(-39);
}

/* ------------------------------------------------------------
   发布任务模板选择与自定义管理
   ------------------------------------------------------------ */
async function ensureTemplatesLoaded() {
  if (Array.isArray(state.templates) && state.templates.length > 0) return;
  try {
    const res = await API.templates();
    state.templates = (res && res.templates) || [];
  } catch (e) {
    toast('加载模板失败：' + e.message, 'err');
  }
}

async function openNewTaskTemplateModal() {
  await ensureTemplatesLoaded();

  const renderModalBody = () => {
    const body = document.getElementById('modalBody');
    if (!body) return;
    const tpls = state.templates || [];
    const cardsHTML = tpls.length
      ? `<div class="grid-2">
          ${tpls.map(tpl => {
            const desc = tpl.description || `包含 ${(tpl.steps || []).length} 个发布步骤`;
            return `
              <div class="card tpl-card" role="button" tabindex="0" data-pick-tpl="${esc(tpl.id)}">
                <div class="tpl-card-hd">
                  <div style="display:flex;align-items:center;gap:6px;min-width:0;flex-wrap:wrap">
                    <strong style="font-size:14px">${esc(tpl.name)}</strong>
                    <span class="badge">${esc(CATEGORY_LABEL[tpl.category] || '任务')}</span>
                  </div>
                  <div style="display:flex;align-items:center;gap:2px;flex-shrink:0">
                    <button type="button" class="btn btn-ghost btn-sm" data-edit-tpl="${esc(tpl.id)}" title="编辑模板">编辑</button>
                    <button type="button" class="btn btn-ghost btn-sm" data-del-tpl="${esc(tpl.id)}" title="删除模板">${IC.trash}</button>
                  </div>
                </div>
                <div class="field-hint" style="line-height:1.45">${esc(desc)}</div>
              </div>`;
          }).join('')}
        </div>`
      : `<div class="card" style="padding:22px;text-align:center">
           <div style="font-weight:600;margin-bottom:4px">当前没有可用模板</div>
           <div class="field-hint">点击左下角「+ 新增模板」创建自定义发布模板，或点击「恢复默认」重置内置模板。</div>
         </div>`;

    body.innerHTML = `
      <div class="field-hint">点击模板卡片即可新建任务；也可点击卡片右上角「编辑」修改内容，或新增自定义模板：</div>
      ${cardsHTML}`;

    body.querySelectorAll('[data-pick-tpl]').forEach(card => {
      const createFromCard = () => {
        const tpl = (state.templates || []).find(x => x.id === card.dataset.pickTpl);
        if (!tpl) return;
        const tasks = state.config.tasks || (state.config.tasks = []);
        const baseName = (tpl.defaultName || tpl.name || 'new-task').trim();
        let name = baseName, idx = 2;
        while (tasks.some(x => x.name === name)) { name = baseName + '-' + (idx++); }
        const newTask = {
          id: uid('task'),
          name,
          category: tpl.category || 'script',
          workDir: tpl.workDir || '',
          serverIds: [],
          steps: JSON.parse(JSON.stringify(tpl.steps || [])).map(st => ({ ...st, id: uid('st') }))
        };
        tasks.push(newTask);
        closeModal();
        scheduleAutoSave(true);
        openTaskEditorDrawer(newTask.id);
        renderCurrentView();
      };
      card.onclick = createFromCard;
      card.onkeydown = e => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          createFromCard();
        }
      };
    });

    body.querySelectorAll('[data-edit-tpl]').forEach(btn => {
      btn.onclick = e => {
        e.stopPropagation();
        closeModal();
        openTemplateEditorDrawer(btn.dataset.editTpl, { reopenModal: true });
      };
    });

    body.querySelectorAll('[data-del-tpl]').forEach(btn => {
      btn.onclick = async e => {
        e.stopPropagation();
        const tid = btn.dataset.delTpl;
        const tpl = (state.templates || []).find(x => x.id === tid);
        if (!tpl) return;
        const ok = await confirmDialog('删除模板', `确定删除发布模板「${tpl.name}」吗？`, '确认删除', true);
        if (!ok) {
          openNewTaskTemplateModal();
          return;
        }
        try {
          const next = (state.templates || []).filter(x => x.id !== tid);
          const res = await API.saveTemplates(next);
          state.templates = (res && res.templates) || next;
          toast('已删除模板', 'ok');
          openNewTaskTemplateModal();
        } catch (err) {
          toast('删除模板失败：' + err.message, 'err');
          openNewTaskTemplateModal();
        }
      };
    });
  };

  openModal(
    '选择或管理发布模板',
    '',
    `<button class="btn" id="tplAddBtn">${IC.plus} 新增模板</button>
     <button class="btn btn-ghost" id="tplResetBtn" style="margin-right:auto">恢复默认</button>
     <button class="btn" id="tplCancelBtn">取消</button>`
  );
  renderModalBody();

  document.getElementById('tplCancelBtn').onclick = closeModal;
  document.getElementById('tplAddBtn').onclick = () => {
    closeModal();
    openTemplateEditorDrawer(null, { reopenModal: true });
  };
  document.getElementById('tplResetBtn').onclick = async () => {
    const ok = await confirmDialog('恢复默认模板', '确定恢复内置的 4 个默认模板吗？当前自定义模板列表将被替换。', '确认恢复', true);
    if (!ok) {
      openNewTaskTemplateModal();
      return;
    }
    try {
      const res = await API.resetTemplates();
      state.templates = (res && res.templates) || [];
      toast('已恢复默认模板', 'ok');
      openNewTaskTemplateModal();
    } catch (err) {
      toast('恢复默认模板失败：' + err.message, 'err');
      openNewTaskTemplateModal();
    }
  };
}

function openTemplateEditorDrawer(tplId, opts) {
  const options = opts || {};
  const existing = tplId ? (state.templates || []).find(x => x.id === tplId) : null;
  const isNew = !existing;
  const draft = existing
    ? JSON.parse(JSON.stringify(existing))
    : (options.initialDraft
        ? JSON.parse(JSON.stringify(options.initialDraft))
        : {
            id: uid('tpl'),
            name: '',
            description: '',
            category: 'script',
            defaultName: '',
            workDir: '',
            steps: [
              { id: uid('st'), type: 'remote_cmd', name: '执行远端命令', command: '' }
            ]
          });
  if (!draft.id) draft.id = uid('tpl');
  draft.steps = draft.steps || [];

  const renderBody = () => {
    const body = document.getElementById('drawerBody');
    if (!body) return;
    const stepsHTML = (draft.steps || []).map((st, idx) => renderStepCard(st, idx)).join('');
    body.innerHTML = `
      <div class="card" style="padding:14px;display:flex;flex-direction:column;gap:12px">
        <div class="grid-2">
          <div class="field">
            <label>模板名称</label>
            <input class="input" id="tplEdName" value="${esc(draft.name || '')}" placeholder="例如 SpringBoot 服务发布">
          </div>
          <div class="field">
            <label>项目类型</label>
            <select class="select" id="tplEdCat">
              <option value="java"${draft.category === 'java' ? ' selected' : ''}>Java 服务</option>
              <option value="web"${draft.category === 'web' ? ' selected' : ''}>前端站点</option>
              <option value="docker"${draft.category === 'docker' ? ' selected' : ''}>容器服务</option>
              <option value="script"${(!draft.category || draft.category === 'script') ? ' selected' : ''}>脚本任务</option>
            </select>
          </div>
        </div>
        <div class="grid-2">
          <div class="field">
            <label>新建任务的默认名称（可选）</label>
            <input class="input" id="tplEdDefName" value="${esc(draft.defaultName || '')}" placeholder="例如 my-service">
          </div>
          <div class="field">
            <label>模板简介（可选）</label>
            <input class="input" id="tplEdDesc" value="${esc(draft.description || '')}" placeholder="例如 编译打包 → 上传 → 重启">
          </div>
        </div>
        <div class="field">
          <label>默认项目本地目录（可选）</label>
          <div style="display:flex;gap:8px">
            <input class="input mono" id="tplEdWorkDir" value="${esc(draft.workDir || '')}" placeholder="例如 D:\\projects\\my-app">
            <button class="btn" type="button" id="tplPickWorkDir">浏览</button>
          </div>
        </div>
      </div>

      <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap">
        <strong style="font-size:14.5px">模板步骤（按顺序执行，可拖拽调整）</strong>
        <div style="display:flex;gap:6px;flex-wrap:wrap">
          <button class="btn btn-sm" data-add-step="local_cmd">+ 本地命令</button>
          <button class="btn btn-sm" data-add-step="upload">+ 上传文件</button>
          <button class="btn btn-sm" data-add-step="remote_cmd">+ 远端命令</button>
          <button class="btn btn-sm" data-add-step="health_check">+ 健康检查</button>
        </div>
      </div>

      <div class="step-list" id="tplStepList">
        ${stepsHTML || '<div class="field-hint">当前还没有步骤，点击上方按钮添加积木。</div>'}
      </div>`;

    document.getElementById('tplEdName').oninput = e => {
      draft.name = e.target.value;
      const hdTitle = document.querySelector('#drawer .drawer-hd > div > div');
      if (hdTitle) hdTitle.textContent = draft.name || (isNew ? '新增发布模板' : '编辑发布模板');
    };
    document.getElementById('tplEdCat').onchange = e => { draft.category = e.target.value; };
    document.getElementById('tplEdDefName').oninput = e => { draft.defaultName = e.target.value; };
    document.getElementById('tplEdDesc').oninput = e => { draft.description = e.target.value; };
    document.getElementById('tplEdWorkDir').oninput = e => { draft.workDir = e.target.value; };
    const pickBtn = document.getElementById('tplPickWorkDir');
    pickBtn.onclick = () => pickFolderWithButton(pickBtn, selectedPath => {
      const inp = document.getElementById('tplEdWorkDir');
      if (!inp) return;
      draft.workDir = selectedPath;
      inp.value = selectedPath;
    });

    bindStepListEvents(body, () => draft, {}, renderBody);
  };

  openDrawer(
    isNew ? (draft.name || '新增发布模板') : `编辑模板：${draft.name}`,
    '模板保存在本地工作区 templates.json 中，跨环境通用',
    '',
    `${!isNew ? `<button class="btn btn-danger btn-sm" id="tplDelBtn" style="margin-right:auto">${IC.trash} 删除模板</button>` : '<span style="margin-right:auto"></span>'}
     <button class="btn" id="tplCloseBtn">取消</button>
     <button class="btn btn-primary" id="tplSaveBtn">保存模板</button>`
  );
  renderBody();

  const finishBack = () => {
    if (options.reopenModal) openNewTaskTemplateModal();
  };

  const cancelAndBack = () => {
    closeDrawer();
    finishBack();
  };
  document.getElementById('tplCloseBtn').onclick = cancelAndBack;
  document.getElementById('drawerCloseBtn').onclick = cancelAndBack;
  document.getElementById('drawerBackdrop').onclick = cancelAndBack;

  const delBtn = document.getElementById('tplDelBtn');
  if (delBtn) {
    delBtn.onclick = async () => {
      const ok = await confirmDialog('删除模板', `确定删除发布模板「${existing.name}」吗？`, '确认删除', true);
      if (!ok) return;
      try {
        const next = (state.templates || []).filter(x => x.id !== existing.id);
        const res = await API.saveTemplates(next);
        state.templates = (res && res.templates) || next;
        closeDrawer();
        toast('模板已删除', 'ok');
        finishBack();
      } catch (err) {
        toast('删除模板失败：' + err.message, 'err');
      }
    };
  }

  document.getElementById('tplSaveBtn').onclick = async () => {
    if (!draft.name || !draft.name.trim()) {
      toast('请填写模板名称', 'err');
      return;
    }
    const payload = {
      id: draft.id,
      name: draft.name.trim(),
      description: (draft.description || '').trim(),
      category: draft.category || 'script',
      defaultName: (draft.defaultName || '').trim(),
      workDir: (draft.workDir || '').trim(),
      steps: draft.steps || []
    };
    const list = JSON.parse(JSON.stringify(state.templates || []));
    const idx = list.findIndex(x => x.id === payload.id);
    if (idx >= 0) list[idx] = payload; else list.push(payload);
    try {
      const res = await API.saveTemplates(list);
      state.templates = (res && res.templates) || list;
      closeDrawer();
      toast('模板已保存', 'ok');
      finishBack();
    } catch (err) {
      toast('保存模板失败：' + err.message, 'err');
    }
  };
}

/* ------------------------------------------------------------
   自由积木步骤编辑器抽屉
   ------------------------------------------------------------ */
function openTaskEditorDrawer(taskId) {
  const getTask = () => ((state.config && state.config.tasks) || []).find(t => t.id === taskId);
  const initialTask = getTask();
  if (!initialTask) return;

  const renderDrawerContent = () => {
    const task = getTask();
    const body = document.getElementById('drawerBody');
    if (!body || !task) return;
    const servers = (state.config && state.config.servers) || [];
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
    const customVarKeys = Object.keys((state.config && state.config.variables) || {});
    const varTips = ['${ENV_NAME}', '${SERVER_HOST}', '${SERVER_NAME}', '${TASK_NAME}', '${RUN_ID}', ...customVarKeys.map(k => '${' + k + '}')];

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
        <div class="grid-2">
          <div class="field">
            <label>多机发布策略</label>
            <select class="select" id="edTaskStrategy">
              <option value=""${(!task.deployStrategy || task.deployStrategy === 'parallel') ? ' selected' : ''}>并发全量（同时发布所有目标机）</option>
              <option value="rolling"${task.deployStrategy === 'rolling' ? ' selected' : ''}>逐台滚动（前一台失败即熔断）</option>
              <option value="canary"${task.deployStrategy === 'canary' ? ' selected' : ''}>金丝雀（先发首台，人工确认后再发其余）</option>
            </select>
          </div>
          <div class="field">
            <label>标签分类（逗号分隔，可选）</label>
            <input class="input" id="edTaskTags" value="${esc((task.tags || []).join(', '))}" placeholder="例如 核心, 网关, 定时">
          </div>
        </div>
        <div class="field">
          <label>项目本地目录（支持相对“本机项目根目录”的路径，无需手写 cd）</label>
          <div style="display:flex;gap:8px">
            <input class="input mono" id="edTaskWorkDir" value="${esc(task.workDir || '')}" placeholder="例如 D:\\projects\\my-app">
            <button class="btn" type="button" id="edPickWorkDir">浏览</button>
          </div>
        </div>
        <div class="field">
          <label>目标服务器（可同时选多台，一对多发布）</label>
          <div style="display:flex;gap:6px;flex-wrap:wrap">${srvSelHTML}</div>
        </div>
        <div class="field-hint">可用变量占位符：<code class="mono">${esc(varTips.join('  '))}</code></div>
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

    bindTaskEditorEvents(getTask, renderDrawerContent);
  };

  openDrawer(
    initialTask.name,
    '所有修改即时自动保存，无需额外点击保存按钮',
    '',
    `<button class="btn btn-danger btn-sm" id="edDeleteTaskBtn" style="margin-right:auto">${IC.trash} 删除任务</button>
     <button class="btn" id="edSyncTaskBtn">同步到环境</button>
     <button class="btn" id="edSaveTplBtn">存为模板</button>
     <button class="btn" id="edDupTaskBtn">复制任务</button>
     <button class="btn btn-primary" id="edDeployTaskBtn">${IC.play} 立即发布</button>`
  );
  renderDrawerContent();

  document.getElementById('edDeleteTaskBtn').onclick = async () => {
    const task = getTask();
    if (!task) return;
    const ok = await confirmDialog('删除任务', `确定删除发布任务「${task.name}」吗？`, '确认删除', true);
    if (!ok) return;
    state.config.tasks = (state.config.tasks || []).filter(t => t.id !== task.id);
    state.selectedTaskIds = (state.selectedTaskIds || []).filter(id => id !== task.id);
    (state.config.presets || []).forEach(p => {
      (p.stages || []).forEach(st => {
        st.taskIds = (st.taskIds || []).filter(id => id !== task.id);
      });
    });
    closeDrawer();
    scheduleAutoSave(true);
    renderCurrentView();
  };
  document.getElementById('edSyncTaskBtn').onclick = () => {
    const task = getTask();
    if (!task) return;
    const otherEnvs = (state.envs || []).filter(e => e.id !== state.activeEnv);
    if (!otherEnvs.length) {
      toast('当前只有一个环境，请先新建其他环境后再同步');
      return;
    }
    openModal(
      `同步任务到其他环境：${task.name}`,
      `<div class="field">
         <label>选择目标环境（将复制步骤、标签与策略，保留目标环境已有的服务器绑定）</label>
         <select class="select" id="syncTargetEnv">
           ${otherEnvs.map(e => `<option value="${esc(e.id)}">${esc(e.name)} (${esc(e.id)})</option>`).join('')}
         </select>
       </div>`,
      `<button class="btn" id="syncCancelBtn">取消</button>
       <button class="btn btn-primary" id="syncConfirmBtn">确认同步</button>`
    );
    document.getElementById('syncCancelBtn').onclick = closeModal;
    document.getElementById('syncConfirmBtn').onclick = async () => {
      const targetEnv = document.getElementById('syncTargetEnv').value;
      try {
        await flushAutoSave();
        await API.syncTasks({ targetEnv, taskIds: [task.id] }, state.activeEnv);
        closeModal();
        toast(`已将「${task.name}」同步到环境 ${targetEnv}`, 'ok');
      } catch (e) {
        toast('同步失败：' + e.message, 'err');
      }
    };
  };
  document.getElementById('edSaveTplBtn').onclick = () => {
    const task = getTask();
    if (!task) return;
    closeDrawer();
    openTemplateEditorDrawer(null, {
      initialDraft: {
        id: uid('tpl'),
        name: task.name || '自定义模板',
        description: '',
        category: task.category || 'script',
        defaultName: task.name || '',
        workDir: task.workDir || '',
        steps: JSON.parse(JSON.stringify(task.steps || [])).map(st => ({ ...st, id: uid('st') }))
      }
    });
  };
  document.getElementById('edDupTaskBtn').onclick = () => {
    const task = getTask();
    if (!task) return;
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
    openDeployConfirmDrawer({ taskIds: [taskId] });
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
        <summary>更多选项（工作目录覆盖、多机执行策略、超时时间）</summary>
        <div style="margin-top:8px;display:flex;flex-direction:column;gap:8px">
          <div class="grid-2">
            <div class="field">
              <label>单独指定工作目录（留空则沿用任务项目目录）</label>
              <input class="input mono" data-st-field="workDir" data-idx="${idx}" value="${esc(st.workDir || '')}">
            </div>
            <div class="field">
              <label>超时时间（秒，默认 600）</label>
              <input class="input" type="number" min="0" data-st-num="timeoutSec" data-idx="${idx}" value="${st.timeoutSec > 0 ? st.timeoutSec : ''}" placeholder="600">
            </div>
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
          <input class="input mono" data-st-field="remotePath" data-idx="${idx}" value="${esc(st.remotePath || '')}" placeholder="例如 /opt/apps/my-app/">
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
        <summary>传输加速、备份轮转与排除规则</summary>
        <div style="margin-top:8px;display:flex;flex-direction:column;gap:8px">
          <div class="grid-2">
            <div class="field">
              <label>传输模式</label>
              <select class="select" data-st-field="transferMode" data-idx="${idx}">
                <option value="sftp"${(!st.transferMode || st.transferMode === 'sftp') ? ' selected' : ''}>标准 SFTP 传输</option>
                <option value="archive"${st.transferMode === 'archive' ? ' selected' : ''}>tar.gz 压缩传输（大目录/多小文件加速）</option>
                <option value="incremental"${st.transferMode === 'incremental' ? ' selected' : ''}>增量同步（跳过未变更文件）</option>
              </select>
            </div>
            <div class="field">
              <label>保留最近备份数（0 表示不自动清理）</label>
              <input class="input" type="number" min="0" data-st-num="backupKeep" data-idx="${idx}" value="${st.backupKeep != null ? st.backupKeep : ''}" placeholder="5">
            </div>
          </div>
          <div class="field">
            <label>排除规则（如 .git, node_modules, *.map）</label>
            <input class="input mono" data-st-csv="exclude" data-idx="${idx}" value="${esc((st.exclude || []).join(', '))}" placeholder="用逗号分隔，例如 .git, node_modules, *.map">
          </div>
        </div>
      </details>`;
  } else if (st.type === 'remote_cmd') {
    const loadProfile = st.loadProfile !== false;
    fieldsHTML = `
      <div class="field">
        <label>远端执行命令</label>
        <textarea class="textarea" data-st-field="command" data-idx="${idx}" placeholder="例如 cd /opt/apps && nohup java -jar app.jar </dev/null > app.log 2>&1 &">${esc(st.command || '')}</textarea>
      </div>
      <div class="snippet-row">
        <span class="field-hint">常用片段：</span>
        ${REMOTE_SNIPPETS.map((sn, sIdx) => `<button type="button" class="snippet-btn" data-snippet="${sIdx}" data-idx="${idx}">${esc(sn.label)}</button>`).join('')}
      </div>
      <details class="step-adv">
        <summary>更多选项（登录环境加载、超时时间、失败兜底）</summary>
        <div style="margin-top:8px;display:flex;flex-direction:column;gap:8px">
          <label style="display:flex;align-items:center;gap:8px;font-size:12.5px;cursor:pointer">
            <input type="checkbox" data-st-bool="loadProfile" data-idx="${idx}" ${loadProfile ? 'checked' : ''}>
            执行前自动加载登录环境（/etc/profile 与 ~/.bash_profile，默认开启）
          </label>
          <div class="grid-2">
            <div class="field">
              <label>超时时间（秒，默认 300）</label>
              <input class="input" type="number" min="0" data-st-num="timeoutSec" data-idx="${idx}" value="${st.timeoutSec > 0 ? st.timeoutSec : ''}" placeholder="300">
            </div>
            <div class="field">
              <label>失败兜底命令（可选）</label>
              <input class="input mono" data-st-field="onFailCommand" data-idx="${idx}" value="${esc(st.onFailCommand || '')}" placeholder="上面命令失败时自动触发的补救命令">
            </div>
          </div>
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
    <div class="step-card${on ? '' : ' is-off'}" draggable="true" data-step-type="${esc(st.type)}" data-step-idx="${idx}">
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

function bindTaskEditorEvents(getTask, rerender) {
  const body = document.getElementById('drawerBody');
  const syncTaskView = () => { scheduleAutoSave(); renderCurrentView(); };

  document.getElementById('edTaskName').oninput = e => {
    const task = getTask();
    if (!task) return;
    task.name = e.target.value;
    const hdTitle = document.querySelector('#drawer .drawer-hd > div > div');
    if (hdTitle) hdTitle.textContent = task.name || '未命名任务';
    syncTaskView();
  };
  document.getElementById('edTaskCat').onchange = e => {
    const task = getTask();
    if (!task) return;
    task.category = e.target.value;
    syncTaskView();
  };
  document.getElementById('edTaskStrategy').onchange = e => {
    const task = getTask();
    if (!task) return;
    task.deployStrategy = e.target.value;
    syncTaskView();
  };
  document.getElementById('edTaskTags').oninput = e => {
    const task = getTask();
    if (!task) return;
    task.tags = e.target.value.split(',').map(x => x.trim()).filter(Boolean);
    syncTaskView();
  };
  document.getElementById('edTaskWorkDir').oninput = e => {
    const task = getTask();
    if (!task) return;
    task.workDir = e.target.value;
    syncTaskView();
  };
  const pickWorkDirBtn = document.getElementById('edPickWorkDir');
  pickWorkDirBtn.onclick = () => pickFolderWithButton(pickWorkDirBtn, selectedPath => {
    const task = getTask();
    const inp = document.getElementById('edTaskWorkDir');
    if (!task || !inp) return;
    task.workDir = selectedPath;
    inp.value = selectedPath;
    syncTaskView();
  });

  body.querySelectorAll('.ed-srv-chk').forEach(chk => {
    chk.onchange = () => {
      const task = getTask();
      if (!task) return;
      const list = [...body.querySelectorAll('.ed-srv-chk:checked')].map(c => c.value);
      task.serverIds = list;
      chk.parentElement.classList.toggle('is-active', chk.checked);
      syncTaskView();
    };
  });

  bindStepListEvents(body, getTask, {
    onField: () => scheduleAutoSave(),
    onStructure: syncTaskView
  }, rerender);
}

function bindStepListEvents(body, getTarget, hooks, rerender) {
  const onField = (hooks && hooks.onField) || (() => {});
  const onStructure = (hooks && hooks.onStructure) || (() => {});

  body.querySelectorAll('[data-add-step]').forEach(btn => {
    btn.onclick = () => {
      const target = getTarget();
      if (!target) return;
      const type = btn.dataset.addStep;
      const step = { id: uid('st'), type, name: STEP_META[type].label };
      if (type === 'local_cmd') { step.runOnce = true; step.command = ''; }
      if (type === 'upload') { step.backupRemote = true; step.backupKeep = 5; }
      if (type === 'health_check') { step.checkMode = 'tcp'; step.checkPort = 8080; step.timeoutSec = 60; step.intervalSec = 2; }
      target.steps = target.steps || [];
      target.steps.push(step);
      onStructure();
      rerender();
    };
  });

  body.querySelectorAll('[data-st-field]').forEach(el => {
    const idx = parseInt(el.dataset.idx, 10);
    const key = el.dataset.stField;
    const handler = () => {
      const target = getTarget();
      if (!target || !target.steps || !target.steps[idx]) return;
      target.steps[idx][key] = el.value;
      onField();
      if (key === 'checkMode') rerender();
    };
    if (el.tagName === 'SELECT') {
      el.onchange = handler;
    } else {
      el.oninput = handler;
    }
  });

  body.querySelectorAll('[data-st-num]').forEach(el => {
    const idx = parseInt(el.dataset.idx, 10);
    const key = el.dataset.stNum;
    el.oninput = () => {
      const target = getTarget();
      if (!target || !target.steps || !target.steps[idx]) return;
      if (el.value.trim() === '') {
        delete target.steps[idx][key];
        onField();
        return;
      }
      const n = parseInt(el.value, 10);
      if (!isNaN(n)) {
        target.steps[idx][key] = n;
        onField();
      }
    };
  });

  body.querySelectorAll('[data-st-bool]').forEach(el => {
    const idx = parseInt(el.dataset.idx, 10);
    const key = el.dataset.stBool;
    el.onchange = () => {
      const target = getTarget();
      if (!target || !target.steps || !target.steps[idx]) return;
      target.steps[idx][key] = el.checked;
      onField();
    };
  });

  body.querySelectorAll('[data-st-csv]').forEach(el => {
    const idx = parseInt(el.dataset.idx, 10);
    const key = el.dataset.stCsv;
    el.oninput = () => {
      const target = getTarget();
      if (!target || !target.steps || !target.steps[idx]) return;
      target.steps[idx][key] = el.value.split(',').map(x => x.trim()).filter(Boolean);
      onField();
    };
  });

  body.querySelectorAll('[data-st-toggle]').forEach(el => {
    el.onclick = () => {
      const target = getTarget();
      const idx = parseInt(el.dataset.stToggle, 10);
      if (!target || !target.steps || !target.steps[idx]) return;
      target.steps[idx].enabled = target.steps[idx].enabled === false;
      onStructure();
      rerender();
    };
  });

  body.querySelectorAll('[data-st-del]').forEach(el => {
    el.onclick = () => {
      const target = getTarget();
      const idx = parseInt(el.dataset.stDel, 10);
      if (!target || !target.steps || !target.steps[idx]) return;
      target.steps.splice(idx, 1);
      onStructure();
      rerender();
    };
  });

  body.querySelectorAll('[data-snippet]').forEach(btn => {
    btn.onclick = () => {
      const target = getTarget();
      const idx = parseInt(btn.dataset.idx, 10);
      const sn = REMOTE_SNIPPETS[parseInt(btn.dataset.snippet, 10)];
      if (!sn || !target || !target.steps || !target.steps[idx]) return;
      target.steps[idx].command = sn.cmd;
      onField();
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
      const target = getTarget();
      const to = parseInt(card.dataset.stepIdx, 10);
      if (!target || !target.steps || dragFrom < 0 || dragFrom === to) return;
      const moved = target.steps.splice(dragFrom, 1)[0];
      target.steps.splice(to, 0, moved);
      onStructure();
      rerender();
    };
  });
}

/* ------------------------------------------------------------
   常用组合管理弹窗（替代手填 Stage 数字，直观划分波次）
   ------------------------------------------------------------ */
function openManagePresetsModal() {
  if (!state.config) return;
  state.config.presets = state.config.presets || [];

  const renderBody = () => {
    const bd = document.getElementById('modalBody');
    const cfg = state.config;
    if (!bd || !cfg) return;
    const presets = cfg.presets || (cfg.presets = []);
    const tasks = cfg.tasks || [];
    bd.innerHTML = `
      <div class="field-hint">把常用任务存为组合，还可分“第1批（先发）”和“第2批（成功后发）”替代复杂编号。</div>
      ${presets.map((p, pIdx) => `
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
      presets.push({ id: uid('pre'), name: '常用发布组合', stages: [{ name: '第 1 批', taskIds: tasks.map(t => t.id) }] });
      scheduleAutoSave();
      renderBody();
      renderCurrentView();
    };
    bd.querySelectorAll('[data-pr-name]').forEach(el => {
      el.oninput = () => {
        const p = presets[parseInt(el.dataset.prName, 10)];
        if (!p) return;
        p.name = el.value;
        scheduleAutoSave();
        renderCurrentView();
      };
    });
    bd.querySelectorAll('[data-pr-del]').forEach(el => {
      el.onclick = () => {
        const idx = parseInt(el.dataset.prDel, 10);
        const removed = presets.splice(idx, 1)[0];
        if (removed && state.activePresetId === removed.id) {
          state.activePresetId = '';
        }
        scheduleAutoSave(); renderBody(); renderCurrentView();
      };
    });
    bd.querySelectorAll('[data-pr-add-stage]').forEach(el => {
      el.onclick = () => {
        const p = presets[parseInt(el.dataset.prAddStage, 10)];
        if (!p) return;
        p.stages = p.stages || [];
        p.stages.push({ name: '第 ' + (p.stages.length + 1) + ' 批', taskIds: [] });
        scheduleAutoSave(); renderBody();
      };
    });
    bd.querySelectorAll('[data-pr-del-stage]').forEach(el => {
      el.onclick = () => {
        const [pi, si] = el.dataset.prDelStage.split(':').map(Number);
        if (!presets[pi]) return;
        presets[pi].stages.splice(si, 1);
        scheduleAutoSave(); renderBody(); renderCurrentView();
      };
    });
    bd.querySelectorAll('[data-pr-chk]').forEach(chk => {
      chk.onchange = () => {
        const [pi, si] = chk.dataset.prChk.split(':').map(Number);
        if (!presets[pi] || !presets[pi].stages[si]) return;
        const st = presets[pi].stages[si];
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
