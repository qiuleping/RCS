import { createRouter, createWebHashHistory } from 'vue-router'

const routes = [
  { path: '/', redirect: '/monitor' },
  { path: '/monitor', name: 'monitor', component: () => import('./views/MonitorView.vue'), meta: { title: '实时监控' } },
  { path: '/tasks', name: 'tasks', component: () => import('./views/TaskCenterView.vue'), meta: { title: '任务中心' } },
  { path: '/map-editor', name: 'map-editor', component: () => import('./views/MapEditorView.vue'), meta: { title: '地图编辑' } },
  { path: '/alarms', name: 'alarms', component: () => import('./views/AlarmCenterView.vue'), meta: { title: '告警中心' } }
]

const router = createRouter({ history: createWebHashHistory(), routes })

router.afterEach((to) => {
  document.title = `${to.meta.title || 'RCS'} · 中力 RCS 调度系统 v1.0 原型`
})

export default router
