'use strict';

const IC = {
  rocket: `<svg width="16" height="16" viewBox="0 0 16 16" fill="none"><path d="M9.5 2.2c2.5-.2 4.3 1.6 4.1 4.1-.2 2.4-2 4.5-4.3 5.5l-1.8-1.8 1-1.9-1.9 1-1.8-1.8c1-2.3 3.1-4.1 5.5-5.1z" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"/><path d="M4.2 10.6L2.5 13.5l2.9-1.7" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/></svg>`,
  server: `<svg width="16" height="16" viewBox="0 0 16 16" fill="none"><rect x="2" y="2.5" width="12" height="4.5" rx="1.2" stroke="currentColor" stroke-width="1.4"/><rect x="2" y="9" width="12" height="4.5" rx="1.2" stroke="currentColor" stroke-width="1.4"/><circle cx="11.5" cy="4.75" r="0.8" fill="currentColor"/><circle cx="11.5" cy="11.25" r="0.8" fill="currentColor"/></svg>`,
  clock: `<svg width="16" height="16" viewBox="0 0 16 16" fill="none"><circle cx="8" cy="8" r="5.8" stroke="currentColor" stroke-width="1.4"/><path d="M8 4.8V8l2.4 1.6" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>`,
  gear: `<svg width="16" height="16" viewBox="0 0 16 16" fill="none"><circle cx="8" cy="8" r="2.2" stroke="currentColor" stroke-width="1.4"/><path d="M8 2v1.6M8 12.4V14M2 8h1.6M12.4 8H14M3.8 3.8l1.1 1.1M11.1 11.1l1.1 1.1M12.2 3.8l-1.1 1.1M4.9 11.1l-1.1 1.1" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>`,
  plus: `<svg width="14" height="14" viewBox="0 0 14 14" fill="none"><path d="M7 2.5v9M2.5 7h9" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>`,
  trash: `<svg width="14" height="14" viewBox="0 0 14 14" fill="none"><path d="M2.5 4h9M5.2 4V2.6h3.6V4M3.8 4l.5 7.4h5.4l.5-7.4" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"/></svg>`,
  close: `<svg width="15" height="15" viewBox="0 0 16 16" fill="none"><path d="M4 4l8 8M12 4l-8 8" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>`,
  grip: `<svg width="14" height="14" viewBox="0 0 14 14" fill="none"><circle cx="4.5" cy="4" r="1" fill="currentColor"/><circle cx="9.5" cy="4" r="1" fill="currentColor"/><circle cx="4.5" cy="7" r="1" fill="currentColor"/><circle cx="9.5" cy="7" r="1" fill="currentColor"/><circle cx="4.5" cy="10" r="1" fill="currentColor"/><circle cx="9.5" cy="10" r="1" fill="currentColor"/></svg>`,
  scan: `<svg width="15" height="15" viewBox="0 0 16 16" fill="none"><path d="M2.5 5.5V3.5a1 1 0 0 1 1-1h2M10.5 2.5h2a1 1 0 0 1 1 1v2M13.5 10.5v2a1 1 0 0 1-1 1h-2M5.5 13.5h-2a1 1 0 0 1-1-1v-2M2.5 8h11" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>`,
  play: `<svg width="14" height="14" viewBox="0 0 14 14" fill="none"><path d="M3.8 2.4L11 7l-7.2 4.6V2.4z" fill="currentColor"/></svg>`,
  sun: `<svg width="15" height="15" viewBox="0 0 16 16" fill="none"><circle cx="8" cy="8" r="3" stroke="currentColor" stroke-width="1.4"/><path d="M8 1.5v1.6M8 12.9v1.6M1.5 8h1.6M12.9 8h1.6M3.4 3.4l1.1 1.1M11.5 11.5l1.1 1.1M12.6 3.4l-1.1 1.1M4.5 11.5l-1.1 1.1" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>`
};

function esc(s) {
  return String(s == null ? '' : s)
    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}

function uid(prefix) {
  return (prefix || 'id') + '-' + Math.random().toString(36).slice(2, 8);
}

function fmtMs(ms) {
  if (ms == null || isNaN(ms) || ms <= 0) return '—';
  if (ms < 1000) return ms + 'ms';
  const s = ms / 1000;
  if (s < 60) return s.toFixed(1) + 's';
  const m = Math.floor(s / 60);
  return m + 'm' + String(Math.round(s - m * 60)).padStart(2, '0') + 's';
}

function fmtBytes(b) {
  if (!b || b <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB'];
  let idx = 0, val = b;
  while (val >= 1024 && idx < units.length - 1) { val /= 1024; idx++; }
  return (idx === 0 ? val : val.toFixed(1)) + ' ' + units[idx];
}

function fmtTime(ts) {
  const d = new Date(ts);
  if (isNaN(d.getTime())) return '—';
  const p = n => String(n).padStart(2, '0');
  return p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
}

let toastTimer = null;
function toast(msg, kind) {
  const el = document.getElementById('toast');
  if (!el) return;
  el.textContent = msg;
  el.className = 'toast show' + (kind === 'ok' ? ' is-ok' : kind === 'err' ? ' is-err' : '');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.className = 'toast'; }, 2600);
}

function openDrawer(title, subtitle, bodyHTML, footerHTML) {
  const bd = document.getElementById('drawerBackdrop');
  const dr = document.getElementById('drawer');
  dr.innerHTML = `
    <div class="drawer-hd">
      <div>
        <div style="font-size:16px;font-weight:600">${esc(title)}</div>
        ${subtitle ? `<div class="field-hint">${esc(subtitle)}</div>` : ''}
      </div>
      <button class="btn btn-ghost btn-sm" id="drawerCloseBtn" aria-label="关闭">${IC.close}</button>
    </div>
    <div class="drawer-bd" id="drawerBody">${bodyHTML}</div>
    <div class="drawer-ft" id="drawerFooter">${footerHTML || ''}</div>`;
  bd.hidden = false;
  dr.hidden = false;
  bd.onclick = closeDrawer;
  document.getElementById('drawerCloseBtn').onclick = closeDrawer;
}

function closeDrawer() {
  document.getElementById('drawerBackdrop').hidden = true;
  document.getElementById('drawer').hidden = true;
}

function openModal(title, bodyHTML, footerHTML) {
  const bd = document.getElementById('modalBackdrop');
  const md = document.getElementById('modal');
  md.innerHTML = `
    <div class="modal-hd">
      <div style="font-size:15.5px;font-weight:600">${esc(title)}</div>
      <button class="btn btn-ghost btn-sm" id="modalCloseBtn" aria-label="关闭">${IC.close}</button>
    </div>
    <div class="modal-bd" id="modalBody">${bodyHTML}</div>
    <div class="modal-ft" id="modalFooter">${footerHTML || ''}</div>`;
  bd.hidden = false;
  md.hidden = false;
  bd.onclick = closeModal;
  document.getElementById('modalCloseBtn').onclick = closeModal;
}

function closeModal() {
  document.getElementById('modalBackdrop').hidden = true;
  document.getElementById('modal').hidden = true;
}

function confirmDialog(title, message, confirmLabel, danger) {
  return new Promise(resolve => {
    openModal(
      title,
      `<p style="margin:0;color:var(--text-2);line-height:1.6">${esc(message)}</p>`,
      `<button class="btn" id="cfmCancel">取消</button>
       <button class="btn ${danger ? 'btn-danger' : 'btn-primary'}" id="cfmOk">${esc(confirmLabel || '确认')}</button>`
    );
    const done = val => { closeModal(); resolve(val); };
    document.getElementById('cfmCancel').onclick = () => done(false);
    document.getElementById('cfmOk').onclick = () => done(true);
  });
}

const STEP_META = {
  local_cmd: { label: '本地命令', desc: '在本机电脑运行打包或编译命令' },
  upload: { label: '上传文件', desc: '把本机产物上传到目标服务器' },
  remote_cmd: { label: '远端命令', desc: '在目标服务器上停服、重启或执行脚本' },
  health_check: { label: '健康检查', desc: '发布后自动探测端口或接口确认启动成功' }
};

const REMOTE_SNIPPETS = [
  { label: '停 Java 并后台启动 JAR', cmd: "pkill -f 'app.*\\.jar' || true\nnohup java -jar app.jar > app.log 2>&1 &" },
  { label: 'Systemd 重启服务', cmd: 'sudo systemctl restart my-service' },
  { label: '重载 Nginx', cmd: 'nginx -t && nginx -s reload' },
  { label: 'Docker Compose 重建', cmd: 'docker compose up -d --build' }
];

const TASK_TEMPLATES = {
  java: () => ({
    id: uid('task'),
    name: 'java-service',
    category: 'java',
    workDir: '',
    serverIds: [],
    steps: [
      { id: uid('st'), type: 'local_cmd', name: 'Maven 打包', workDir: '', command: 'mvn clean package -DskipTests', runOnce: true },
      { id: uid('st'), type: 'upload', name: '上传 JAR 包', localPath: 'target/*.jar', remotePath: '/opt/apps/java-service/', backupRemote: true },
      { id: uid('st'), type: 'remote_cmd', name: '重启 Java 服务', command: "cd /opt/apps/java-service && pkill -f 'java-service.*\\.jar' || true && nohup java -jar *.jar > app.log 2>&1 &" },
      { id: uid('st'), type: 'health_check', name: '端口健康检查', checkMode: 'tcp', checkPort: 8080, timeoutSec: 60, intervalSec: 2 }
    ]
  }),
  web: () => ({
    id: uid('task'),
    name: 'web-frontend',
    category: 'web',
    workDir: '',
    serverIds: [],
    steps: [
      { id: uid('st'), type: 'local_cmd', name: '前端打包', workDir: '', command: 'npm run build', runOnce: true },
      { id: uid('st'), type: 'upload', name: '上传静态站点', localPath: 'dist', remotePath: '/var/www/web-frontend', exclude: ['.DS_Store', '*.map'], cleanRemote: true, backupRemote: true },
      { id: uid('st'), type: 'remote_cmd', name: '重载 Nginx', command: 'nginx -s reload || true' }
    ]
  }),
  docker: () => ({
    id: uid('task'),
    name: 'docker-app',
    category: 'docker',
    workDir: '',
    serverIds: [],
    steps: [
      { id: uid('st'), type: 'upload', name: '同步代码与 Dockerfile', localPath: '.', remotePath: '/opt/docker/docker-app', exclude: ['.git', 'node_modules', 'logs'] },
      { id: uid('st'), type: 'remote_cmd', name: '重建并启动容器', command: 'cd /opt/docker/docker-app && docker compose up -d --build' }
    ]
  }),
  script: () => ({
    id: uid('task'),
    name: 'remote-script',
    category: 'script',
    workDir: '',
    serverIds: [],
    steps: [
      { id: uid('st'), type: 'remote_cmd', name: '执行远端脚本', command: 'echo "hello deploy"' }
    ]
  })
};

const LEVEL_BADGE = {
  dev: { text: '开发', cls: 'badge-primary' },
  test: { text: '测试', cls: 'badge-warn' },
  prod: { text: '生产', cls: 'badge-danger' }
};

const CATEGORY_LABEL = {
  java: 'Java 服务',
  web: '前端站点',
  docker: '容器服务',
  script: '脚本任务'
};
