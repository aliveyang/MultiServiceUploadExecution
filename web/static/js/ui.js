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
  play: `<svg width="14" height="14" viewBox="0 0 14 14" fill="none"><path d="M3.8 2.4L11 7l-7.2 4.6V2.4z" fill="currentColor"/></svg>`,
  sun: `<svg width="15" height="15" viewBox="0 0 16 16" fill="none"><circle cx="8" cy="8" r="3" stroke="currentColor" stroke-width="1.4"/><path d="M8 1.5v1.6M8 12.9v1.6M1.5 8h1.6M12.9 8h1.6M3.4 3.4l1.1 1.1M11.5 11.5l1.1 1.1M12.6 3.4l-1.1 1.1M4.5 11.5l-1.1 1.1" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>`,
  moon: `<svg width="15" height="15" viewBox="0 0 16 16" fill="none"><path d="M13.2 10.1A5.5 5.5 0 0 1 5.9 2.8a5.5 5.5 0 1 0 7.3 7.3z" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"/></svg>`,
  search: `<svg width="14" height="14" viewBox="0 0 16 16" fill="none"><circle cx="7" cy="7" r="4.5" stroke="currentColor" stroke-width="1.4"/><path d="M10.4 10.4L13.5 13.5" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>`,
  eye: `<svg width="14" height="14" viewBox="0 0 16 16" fill="none"><path d="M1.5 8s2.4-4.2 6.5-4.2S14.5 8 14.5 8s-2.4 4.2-6.5 4.2S1.5 8 1.5 8z" stroke="currentColor" stroke-width="1.35" stroke-linejoin="round"/><circle cx="8" cy="8" r="1.9" stroke="currentColor" stroke-width="1.35"/></svg>`,
  eyeOff: `<svg width="14" height="14" viewBox="0 0 16 16" fill="none"><path d="M2.2 2.2l11.6 11.6M6.5 4.1A6.8 6.8 0 0 1 8 3.8c4.1 0 6.5 4.2 6.5 4.2a11.3 11.3 0 0 1-2.2 2.7M4.1 5.3A11.4 11.4 0 0 0 1.5 8s2.4 4.2 6.5 4.2c1 0 1.9-.2 2.7-.6" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"/></svg>`,
  refresh: `<svg width="14" height="14" viewBox="0 0 16 16" fill="none"><path d="M13.5 7.5A5.5 5.5 0 1 0 12 11.8M13.5 3.5v4h-4" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/></svg>`,
  copy: `<svg width="14" height="14" viewBox="0 0 16 16" fill="none"><rect x="5.5" y="5.5" width="8" height="8" rx="1.4" stroke="currentColor" stroke-width="1.35"/><path d="M3.5 10.5H3a1.5 1.5 0 0 1-1.5-1.5V3A1.5 1.5 0 0 1 3 1.5h6A1.5 1.5 0 0 1 10.5 3v.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round"/></svg>`,
  sync: `<svg width="14" height="14" viewBox="0 0 16 16" fill="none"><path d="M2.5 5.5h9.5l-2.5-2.5M13.5 10.5H4l2.5 2.5" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"/></svg>`,
  format: `<svg width="14" height="14" viewBox="0 0 16 16" fill="none"><path d="M2.5 4h11M2.5 8h7.5M2.5 12h9.5" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>`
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
  if (s < 59.5) return s.toFixed(1) + 's';
  const totalSec = Math.round(s);
  const m = Math.floor(totalSec / 60);
  const rem = totalSec % 60;
  return m + 'm' + String(rem).padStart(2, '0') + 's';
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
  if (window.EasyDeployOps && typeof window.EasyDeployOps.closeOpsLogStream === 'function') {
    window.EasyDeployOps.closeOpsLogStream();
  }
  document.getElementById('drawerBackdrop').hidden = true;
  const dr = document.getElementById('drawer');
  dr.hidden = true;
  dr.classList.remove('drawer-wide');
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
    let settled = false;
    const done = val => {
      if (settled) return;
      settled = true;
      closeModal();
      resolve(val);
    };
    openModal(
      title,
      `<p style="margin:0;color:var(--text-2);line-height:1.6">${esc(message)}</p>`,
      `<button class="btn" id="cfmCancel">取消</button>
       <button class="btn ${danger ? 'btn-danger' : 'btn-primary'}" id="cfmOk">${esc(confirmLabel || '确认')}</button>`
    );
    document.getElementById('modalBackdrop').onclick = () => done(false);
    document.getElementById('modalCloseBtn').onclick = () => done(false);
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
  {
    label: '停 Java 并后台启动 JAR',
    cmd: "PIDS=$(pgrep -f '[j]ava.*app.*\\.jar' 2>/dev/null | grep -v -E \"^($$|$PPID)$\" || true)\nif [ -n \"$PIDS\" ]; then\n  kill $PIDS 2>/dev/null || true\n  for i in $(seq 1 15); do\n    ALIVE=\"\"\n    for p in $PIDS; do\n      kill -0 \"$p\" 2>/dev/null && ALIVE=\"$ALIVE $p\"\n    done\n    [ -z \"$ALIVE\" ] && break\n    sleep 1\n  done\n  ALIVE=\"\"\n  for p in $PIDS; do\n    kill -0 \"$p\" 2>/dev/null && ALIVE=\"$ALIVE $p\"\n  done\n  [ -n \"$ALIVE\" ] && kill -9 $ALIVE 2>/dev/null || true\nfi\nif command -v setsid >/dev/null 2>&1; then\n  setsid nohup java -jar app.jar </dev/null > app.log 2>&1 &\nelse\n  nohup java -jar app.jar </dev/null > app.log 2>&1 &\nfi\nPID=$!\nsleep 1\nkill -0 \"$PID\" 2>/dev/null || { tail -n 30 app.log >&2; exit 1; }"
  },
  { label: 'Systemd 重启服务', cmd: 'sudo systemctl restart my-service' },
  { label: '重载 Nginx', cmd: 'nginx -t && nginx -s reload' },
  { label: 'Docker Compose 重建', cmd: 'docker compose up -d --build' }
];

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
