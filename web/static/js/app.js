'use strict';

let currentPage = 'tasks';

function navigate(page) {
  currentPage = page;
  if (location.hash !== '#/' + page) {
    history.replaceState(null, '', '#/' + page);
  }
  if (page === 'history') {
    loadHistoryList().then(renderCurrentView);
  } else {
    renderCurrentView();
  }
  renderShell();
}

function renderShell() {
  const envObj = state.envs.find(e => e.id === state.activeEnv) || { id: state.activeEnv, name: state.activeEnv, level: 'test' };
  const isProd = envObj.level === 'prod';
  const lb = LEVEL_BADGE[envObj.level] || LEVEL_BADGE.test;

  document.getElementById('prodBanner').hidden = !isProd;
  document.documentElement.setAttribute('data-theme', state.theme === 'dark' ? 'dark' : 'light');

  const topbar = document.getElementById('topbar');
  topbar.innerHTML = `
    <div class="tb-left">
      <div class="brand" id="brandHome">
        <div class="brand-mark">${IC.rocket}</div>
        <span>EasyDeploy</span>
      </div>
      <div class="env-switch">
        <button class="env-btn${isProd ? ' is-prod' : ''}" id="envBtn">
          <span>${esc(envObj.name)}</span>
          <span class="badge ${lb.cls}" style="padding:1px 6px;font-size:11px">${lb.text}</span>
          <span style="font-size:11px;opacity:0.7">▾</span>
        </button>
        <div class="env-menu" id="envMenu" hidden>
          ${state.envs.map(e => {
            const elb = LEVEL_BADGE[e.level] || LEVEL_BADGE.test;
            return `<button class="env-menu-item${e.id === state.activeEnv ? ' is-active' : ''}" data-pick-env="${esc(e.id)}">
              <span>${esc(e.name)}</span>
              <span class="badge ${elb.cls}" style="font-size:11px">${elb.text}</span>
            </button>`;
          }).join('')}
          <div class="env-menu-foot">
            <button class="btn btn-sm" style="flex:1" id="menuNewEnv">${IC.plus} 新建/克隆</button>
            <button class="btn btn-ghost btn-sm" id="menuManageEnv">管理</button>
          </div>
        </div>
      </div>
    </div>
    <div class="tb-right">
      ${state.run && state.run.status === 'running'
        ? `<button class="btn btn-primary btn-sm" id="tbRunningBtn"><span class="dot dot-run" style="background:#fff"></span> 查看进行中发布</button>`
        : ''}
      <span class="save-pill" id="saveStatusPill">已自动保存</span>
      <button class="btn btn-ghost btn-sm" id="themeToggleBtn" title="${state.theme === 'dark' ? '切换浅色主题' : '切换暗色主题'}">${state.theme === 'dark' ? IC.sun : IC.moon}</button>
    </div>`;

  setSaveStatus(state.saveStatus);

  document.getElementById('brandHome').onclick = () => navigate('tasks');
  const runBtn = document.getElementById('tbRunningBtn');
  if (runBtn) runBtn.onclick = () => navigate('execution');

  const envBtn = document.getElementById('envBtn');
  const envMenu = document.getElementById('envMenu');
  envBtn.onclick = e => {
    e.stopPropagation();
    envMenu.hidden = !envMenu.hidden;
  };
  topbar.querySelectorAll('[data-pick-env]').forEach(btn => {
    btn.onclick = () => { envMenu.hidden = true; switchEnv(btn.dataset.pickEnv); };
  });
  document.getElementById('menuNewEnv').onclick = () => { envMenu.hidden = true; openCreateEnvModal(); };
  document.getElementById('menuManageEnv').onclick = () => { envMenu.hidden = true; navigate('settings'); };

  document.getElementById('themeToggleBtn').onclick = () => {
    state.theme = state.theme === 'dark' ? 'light' : 'dark';
    document.documentElement.setAttribute('data-theme', state.theme);
    const themeBtn = document.getElementById('themeToggleBtn');
    if (themeBtn) {
      themeBtn.innerHTML = state.theme === 'dark' ? IC.sun : IC.moon;
      themeBtn.title = state.theme === 'dark' ? '切换浅色主题' : '切换暗色主题';
    }
    if (state.settings) state.settings.theme = state.theme;
    API.saveSettings({
      maxWorkers: (state.settings && state.settings.maxWorkers) || 10,
      maxPerServer: (state.settings && state.settings.maxPerServer != null) ? state.settings.maxPerServer : 1,
      listenAddr: (state.settings && state.settings.listenAddrSetting) || '',
      autoOpen: state.settings ? state.settings.autoOpenBrowser : true,
      theme: state.theme
    }).catch(e => {
      if (e.status === 409) toast('发布运行中，主题将在本次发布结束后保存');
    });
  };

  renderSidebar();
}

function renderSidebar() {
  const side = document.getElementById('sidebar');
  if (currentPage === 'execution') {
    side.hidden = true;
    return;
  }
  side.hidden = false;
  const tasksCnt = ((state.config && state.config.tasks) || []).length;
  const srvsCnt = ((state.config && state.config.servers) || []).length;

  const navItem = (id, icon, label, count) => `
    <button class="nav-item${currentPage === id ? ' is-active' : ''}" data-nav="${id}">
      <span class="nav-ic">${icon}</span>
      <span>${label}</span>
      ${count != null ? `<span class="nav-count">${count}</span>` : ''}
    </button>`;

  side.innerHTML = `
    ${navItem('tasks', IC.rocket, '发布台', tasksCnt)}
    ${navItem('ops', IC.terminal || IC.server, '运维台', null)}
    ${navItem('servers', IC.server, '服务器池', srvsCnt)}
    ${navItem('history', IC.clock, '发布历史', null)}
    <div class="nav-spacer"></div>
    ${navItem('settings', IC.gear, '环境与设置', null)}`;

  side.querySelectorAll('[data-nav]').forEach(btn => {
    btn.onclick = () => navigate(btn.dataset.nav);
  });
}

function refreshSidebarCounts() {
  renderSidebar();
}

function renderCurrentView() {
  const root = document.getElementById('content');
  if (!state.ready) {
    root.innerHTML = `<div class="page"><div class="card" style="padding:24px">正在连接发布台…</div></div>`;
    return;
  }
  switch (currentPage) {
    case 'tasks':     renderTasksView(root); break;
    case 'ops':
      if (window.EasyDeployOps && typeof window.EasyDeployOps.renderOpsWorkbench === 'function') {
        window.EasyDeployOps.renderOpsWorkbench(root);
      } else {
        root.innerHTML = `<div class="page"><div class="card" style="padding:24px">正在加载运维工作台模块…</div></div>`;
      }
      break;
    case 'servers':   renderServersView(root); break;
    case 'history':   renderHistoryView(root); break;
    case 'settings':  renderSettingsView(root); break;
    case 'execution': renderExecutionView(root); break;
    default:          renderTasksView(root);
  }
}

async function switchEnv(id) {
  if (id === state.activeEnv) return;
  try {
    await flushAutoSave();
    const res = await API.selectEnv(id);
    state.activeEnv = res.active;
    state.config = res.config;
    state.selectedTaskIds = [];
    state.activePresetId = '';
    state.taskQuery = '';
    state.taskCategoryFilter = '';
    state.taskTagFilter = '';
    state.historyStatusFilter = '';
    state.historyQuery = '';
    const envsRes = await API.envs();
    state.envs = (envsRes && envsRes.envs) || [];
    if (currentPage === 'history') {
      await loadHistoryList();
    }
    renderShell();
    renderCurrentView();
    toast('已切换到环境：' + id, 'ok');
  } catch (e) {
    toast(e.message, 'err');
  }
}

async function reloadEnvListAndConfig() {
  const [envsRes, cfgRes] = await Promise.all([
    API.envs(),
    API.getEnv()
  ]);
  state.envs = (envsRes && envsRes.envs) || [];
  state.activeEnv = (envsRes && envsRes.active) || state.activeEnv;
  state.config = cfgRes;
  renderShell();
  renderCurrentView();
}

async function bootstrap() {
  try {
    const [envsRes, cfgRes, tplRes, stRes, curRes] = await Promise.all([
      API.envs(),
      API.getEnv(),
      API.templates(),
      API.settings(),
      API.currentDeploy()
    ]);
    state.envs = envsRes.envs || [];
    state.activeEnv = envsRes.active || 'default';
    state.config = cfgRes;
    state.templates = (tplRes && tplRes.templates) || [];
    state.settings = stRes;
    state.theme = (stRes && stRes.theme) || 'light';

    if (curRes && curRes.run) {
      state.run = curRes.run;
      state.runLogs = curRes.logs || {};
      state.runTruncated = curRes.truncatedNodes || {};
      if (typeof assignInitialLogSeqs === 'function') assignInitialLogSeqs(state.runLogs);
    }

    state.ready = true;
    ensureSSE();

    const hashPage = (location.hash || '').replace(/^#\/?/, '');
    if (curRes && curRes.running) {
      currentPage = 'execution';
    } else if (['tasks', 'ops', 'servers', 'history', 'settings', 'execution'].includes(hashPage)) {
      currentPage = hashPage;
    }

    renderShell();
    if (currentPage === 'history') await loadHistoryList();
    renderCurrentView();
  } catch (e) {
    document.getElementById('content').innerHTML = `
      <div class="page">
        <div class="card" style="padding:32px;text-align:center;display:flex;flex-direction:column;gap:12px;align-items:center">
          <div style="font-size:16px;font-weight:600">无法连接本地发布台</div>
          <div class="field-hint">${esc(e.message)}</div>
          <button class="btn btn-primary" onclick="bootstrap()">重新连接</button>
        </div>
      </div>`;
  }
}

document.addEventListener('click', () => {
  const envMenu = document.getElementById('envMenu');
  if (envMenu && !envMenu.hidden) envMenu.hidden = true;
});

document.addEventListener('keydown', e => {
  if (e.key !== 'Escape') return;
  const modal = document.getElementById('modal');
  if (modal && !modal.hidden) {
    const closeBtn = document.getElementById('modalCloseBtn');
    if (closeBtn) closeBtn.click(); else closeModal();
    return;
  }
  const drawer = document.getElementById('drawer');
  if (drawer && !drawer.hidden) {
    closeDrawer();
  }
});

bootstrap();
