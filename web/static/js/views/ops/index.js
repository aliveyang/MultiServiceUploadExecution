import { renderOpsMatrix } from './matrix.js';
import { renderHostPulse } from './host-pulse.js';
import { openOpsLogViewer, closeOpsLogStream } from './log-viewer.js';

let activeTab = 'matrix';

export function renderOpsWorkbench(root) {
  root.innerHTML = `
    <div class="page">
      <div class="page-head">
        <div>
          <h1>全栈运维工作台</h1>
          <p class="page-sub">服务状态矩阵、一键生命周期管控、实时日志流与主机资源端口巡检</p>
        </div>
        <div style="display:flex;gap:6px">
          <button class="btn btn-sm ${activeTab === 'matrix' ? 'btn-primary' : ''}" id="opsTabMatrix">服务状态矩阵</button>
          <button class="btn btn-sm ${activeTab === 'pulse' ? 'btn-primary' : ''}" id="opsTabPulse">主机资源与端口</button>
        </div>
      </div>
      <div id="opsWorkbenchBody"></div>
    </div>`;

  const body = root.querySelector('#opsWorkbenchBody');
  root.querySelector('#opsTabMatrix').onclick = () => { activeTab = 'matrix'; renderOpsWorkbench(root); };
  root.querySelector('#opsTabPulse').onclick = () => { activeTab = 'pulse'; renderOpsWorkbench(root); };

  if (activeTab === 'pulse') {
    renderHostPulse(body);
  } else {
    renderOpsMatrix(body);
  }
}

export { openOpsLogViewer, closeOpsLogStream };
