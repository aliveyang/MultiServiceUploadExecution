// 原生 ES Module 入口：装配核心 API、独立 SSE 通道与 v3.0 运维工作台模块
import { OpsAPI } from './core/api.js';
import { renderOpsWorkbench, openOpsLogViewer, closeOpsLogStream } from './views/ops/index.js';

window.EasyDeployOps = {
  api: OpsAPI,
  renderOpsWorkbench,
  openOpsLogViewer,
  closeOpsLogStream,
};
