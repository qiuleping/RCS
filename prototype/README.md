# RCS v1.0 关键页面原型（Vue 3 + Vite）

中力 RCS 调度系统 v1.0 的四个核心页面交互原型：实时监控、任务中心、地图编辑、告警中心。
页面字段与状态严格对齐 `docs/prototype/interaction-spec.md` 与上游 `api-contract.md`（BFF 信封、8/9/4/7/5/4 枚举）。

## 运行

```bash
npm install
npm run dev        # http://localhost:5273
```

构建与本地预览：

```bash
npm run build
npm run preview    # http://localhost:5274
```

要求 Node.js ≥ 18。

## 目录

```
src/
├── App.vue                 全局框架（现场/地图/场景/楼层、实时连接、告警角标、导航）
├── router.js               4 个页面路由（hash 模式，便于静态部署）
├── store.js                全局选择器、Toast、时间格式化、CSV 导出
├── styles/base.css         设计系统（暗色工业控制台、状态色、表格/抽屉/弹窗）
├── components/
│   ├── Glyph.vue           内联 SVG 图标
│   ├── StatusPill.vue      统一状态 pill（取字典中文标签）
│   ├── Drawer.vue          右侧详情抽屉（Esc 关闭）
│   ├── ConfirmDialog.vue   二次确认弹窗
│   ├── ToastHost.vue       操作回执/错误提示
│   └── map/MapCanvas.vue   Canvas 2D 地图（500 车、图层、编辑工具、命中测试）
├── views/
│   ├── MonitorView.vue     实时监控
│   ├── TaskCenterView.vue  任务中心
│   ├── MapEditorView.vue   地图编辑
│   └── AlarmCenterView.vue 告警中心
└── mock/
    ├── maps.js             地图/楼层/区域/站点/边/库位/电梯生成 + 枚举字典
    ├── data.js             车辆、任务、告警、规则的确定性 Mock 数据
    ├── api.js              BFF 接口模拟（含静态校验八类阻断）
    └── realtime.js         实时通道模拟（位置、任务推进、告警、降级/断线续传）
```

## 数据与边界

- 纯前端 Mock，不连接后端；`api.js` 返回 `{ code, message, traceId, data, page }`，便于替换为 OpenAPI 生成的客户端。
- WH-MAIN 预置 500 台车辆（2F 480 / 1F 12 / 3F 8），用于验证 500 车 Canvas 渲染路径；10 万任务规模与接口性能以真实压测为准。
- 地图草稿预置 2 个阻断问题（孤立站点、重复坐标），用于演示“校验 → 定位 → 修复 → 发布 → 回滚”闭环；校验面板提供“修复演示阻断项”按钮。
- 顶栏连接状态下拉可演示：降级轮询（3s）、模拟断线（4.5s 自动续传）、立即重连。
- 车辆/资源/设置等页面不在本次原型范围，左侧导航为禁用态并有提示。

## 交互说明

完整的页面清单、操作路径、状态流转、接口依赖与验收自查见
[`docs/prototype/interaction-spec.md`](../docs/prototype/interaction-spec.md)。
