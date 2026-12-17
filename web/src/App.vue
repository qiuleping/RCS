<script setup>
import { computed, ref, onMounted, onBeforeUnmount } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import Glyph from './components/Glyph.vue'
import ToastHost from './components/ToastHost.vue'
import Drawer from './components/Drawer.vue'
import { app, currentMap, currentScene, switchMap, switchScene, switchFloor, floors, pushToast, rt } from './store'
import { MAPS, SCENES, CN } from './live/maps'
import { dataset } from './live/data'
import { startRealtime, stopRealtime, setMode, setPollInterval, simulateDrop } from './live/realtime'
import { api } from './live/api'

const route = useRoute()
const router = useRouter()
const connOpen = ref(false)
const search = ref('')
const profile = ref({ displayName: '王操作', roles: ['ops'] })

const nav = [
  { to: '/monitor', icon: 'monitor', label: '实时监控', key: 'monitor', perm: 'monitor.view' },
  { to: '/tasks', icon: 'tasks', label: '任务中心', key: 'tasks', perm: 'task.view' },
  { to: '/map-editor', icon: 'map', label: '地图编辑', key: 'map-editor', perm: 'map.edit' },
  { to: '/vehicles', icon: 'vehicle', label: '车辆管理', key: 'vehicles', perm: 'vehicle.control' },
  { to: '/resources', icon: 'resource', label: '资源管理', key: 'resources', perm: 'resource.release' },
  { to: '/alarms', icon: 'alarm', label: '告警中心', key: 'alarms', badge: true, perm: 'alarm.view' }
]
const navDisabled = [
  { icon: 'settings', label: '系统设置（BFF 未就绪）' }
]
const visibleNav = computed(() => {
  const perms = profile.value?.permissions
  if (!Array.isArray(perms) || !perms.length) return nav
  return nav.filter(n => !n.perm || perms.includes(n.perm))
})

const activeAlarms = computed(() => {
  void rt.revision
  return dataset.alarms.filter(a => a.status === 'active')
})
const activeCount = computed(() => activeAlarms.value.length)
const criticalCount = computed(() => activeAlarms.value.filter(a => a.level === 'critical').length)

const connText = computed(() => rt.mode === 'ws' ? 'WS 已连接' : rt.mode === 'polling' ? `降级轮询 ${rt.pollIntervalMs / 1000}s` : '连接断开')
const connClass = computed(() => rt.mode === 'ws' ? '' : rt.mode === 'polling' ? 'warn' : 'bad')

function onSearch () {
  if (!search.value.trim()) return
  app.taskKeyword = search.value.trim()
  router.push('/tasks')
}
function doDegrade () {
  connOpen.value = false
  setMode(rt.mode === 'polling' ? 'ws' : 'polling', rt.mode === 'polling' ? '' : 'ws_unavailable')
}
function doDrop () {
  connOpen.value = false
  simulateDrop()
}
function manualReconnect () {
  connOpen.value = false
  setMode('ws')
}

onMounted(async () => {
  startRealtime(app.mapId)
  rt.onToast = pushToast
  try {
    const res = await api.profile()
    profile.value = res.data
  } catch (e) { console.warn('[rcs] 读取 profile 失败', e) }
  window.addEventListener('click', closeConn)
})
onBeforeUnmount(() => {
  stopRealtime()
  window.removeEventListener('click', closeConn)
})
function closeConn (e) {
  if (!e.target.closest?.('.conn-wrap')) connOpen.value = false
}
</script>

<template>
  <div class="app">
    <header class="topbar">
      <div class="brand">
        <div class="brand-mark"><i /></div>
        <div class="brand-txt">RCS</div>
      </div>
      <div class="brand-name">
        <b>中力 RCS 调度系统</b>
        <span>v1.0 · {{ currentMap.code }}</span>
      </div>

      <div class="selectors">
        <div class="selector">
          <span class="selector-label">现场 SITE</span>
          <select :value="app.siteId" aria-label="现场">
            <option value="site-sh-01">华东一号仓</option>
          </select>
        </div>
        <div class="selector">
          <span class="selector-label">地图 MAP</span>
          <select :value="app.mapId" aria-label="地图" @change="switchMap($event.target.value)">
            <option v-for="m in MAPS" :key="m.id" :value="m.id">{{ m.code }}</option>
          </select>
        </div>
        <div class="selector">
          <span class="selector-label">场景 SCENE</span>
          <select :value="app.sceneId" aria-label="场景" @change="switchScene($event.target.value)">
            <option v-for="s in SCENES.filter(x => currentMap.sceneIds.includes(x.id))" :key="s.id" :value="s.id">{{ s.name }}</option>
          </select>
        </div>
        <div class="selector">
          <span class="selector-label">楼层 FLOOR</span>
          <select :value="app.floorId" aria-label="楼层" @change="switchFloor($event.target.value)">
            <option v-for="f in floors" :key="f.floorId" :value="f.floorId">{{ f.name }}</option>
          </select>
        </div>
      </div>

      <div class="top-search">
        <Glyph class="icon" name="search" :size="13" />
        <input
          v-model="search"
          placeholder="搜索任务 ID / 外部单号 / 载具号，回车定位"
          @keyup.enter="onSearch"
        />
      </div>

      <div class="top-right">
        <div class="conn-wrap" style="position:relative">
          <div class="conn" :class="connClass" title="实时通道状态（UI-011）" @click.stop="connOpen = !connOpen">
            <i class="dot" />
            <b>{{ connText }}</b>
            <span>{{ rt.latencyMs }}ms</span>
          </div>
          <div v-if="connOpen" class="conn-menu" @click.stop>
            <div class="micro" style="padding:6px 9px">实时通道调试</div>
            <button class="btn ghost" style="width:100%;justify-content:flex-start" @click="doDegrade">
              {{ rt.mode === 'polling' ? '恢复 WebSocket' : '切换为降级轮询（3s）' }}
            </button>
            <button class="btn ghost" style="width:100%;justify-content:flex-start" @click="doDrop">模拟断线（4.5s 自动重连）</button>
            <button class="btn ghost" style="width:100%;justify-content:flex-start" @click="manualReconnect">立即重连并续传</button>
            <div class="poll-cfg">
              <span class="micro">降级轮询周期</span>
              <select class="select" :value="rt.pollIntervalMs" @change="setPollInterval(Number($event.target.value))">
                <option :value="3000">3s（默认）</option>
                <option :value="5000">5s</option>
                <option :value="10000">10s</option>
              </select>
            </div>
            <div class="conn-meta mono">
              mode={{ rt.mode }} · lastEventId={{ rt.lastEventId.slice(0, 12) }}…<br />
              msg/s≈{{ rt.msgPerSec }} · 累计 {{ rt.eventSeq }}
            </div>
          </div>
        </div>

        <button class="alarm-bell" :class="{ hot: criticalCount > 0 }" title="活跃告警" @click="router.push('/alarms')">
          <Glyph name="bell" :size="13" />
          <span class="badge">{{ activeCount }}</span>
          <span v-if="criticalCount" class="mono" style="color:#f0a49a">{{ criticalCount }} 严重</span>
        </button>

        <div class="user-chip">
          <div class="avatar">W</div>
          <div class="meta">
            <b>{{ profile.displayName }}</b>
            <span>role={{ profile.roles?.[0] }} · site</span>
          </div>
        </div>
      </div>
    </header>

    <aside class="rail">
      <button
        v-for="n in visibleNav" :key="n.to"
        class="rail-btn" :class="{ active: route.path === n.to }"
        :title="n.label" @click="router.push(n.to)"
      >
        <Glyph :name="n.icon" :size="19" />
        <span v-if="n.badge && activeCount" class="rail-badge">{{ activeCount > 9 ? '9+' : activeCount }}</span>
        <span class="tip">{{ n.label }}</span>
      </button>
      <div class="rail-sep" />
      <button v-for="n in navDisabled" :key="n.label" class="rail-btn disabled" :title="n.label">
        <Glyph :name="n.icon" :size="18" />
        <span class="tip">{{ n.label }}</span>
      </button>
      <div class="rail-foot">
        <button class="rail-btn" title="原型说明与页面清单" @click="app.specOpen = true">
          <Glyph name="info" :size="18" />
          <span class="tip">原型说明 / 页面清单</span>
        </button>
      </div>
    </aside>

    <main class="stage">
      <router-view v-slot="{ Component }">
        <component :is="Component" />
      </router-view>
    </main>

    <ToastHost />

    <Drawer v-if="app.specOpen" title="页面清单与接口依赖" subtitle="RCS v1.0 · 真实 BFF（JWT + /api/v1 + /ws/v1）" width="600px" @close="app.specOpen = false">
      <div class="sec-title">页面清单与接口依赖</div>
      <table class="tbl">
        <thead><tr><th>页面</th><th>路由</th><th>主要接口</th><th>覆盖需求</th></tr></thead>
        <tbody>
          <tr><td class="strong">实时监控</td><td class="mono">#/monitor</td><td class="mono">WS /ws/v1、GET /overview、/vehicles、/elevators、/areas</td><td class="mono">UI-002/011、FLR-006、ARE-004、SCH-003</td></tr>
          <tr><td class="strong">任务中心</td><td class="mono">#/tasks</td><td class="mono">GET /tasks、/tasks/{id}、POST cancel / priority / manual-finish、/tasks/export</td><td class="mono">UI-003、EXT-003/005、SCH-007、FLR-007</td></tr>
          <tr><td class="strong">地图编辑</td><td class="mono">#/map-editor</td><td class="mono">GET/PUT /maps/{id}/graph、POST validate / publish / rollback、GET versions</td><td class="mono">MAP-003/004/005/006/009、UI-006</td></tr>
          <tr><td class="strong">告警中心</td><td class="mono">#/alarms</td><td class="mono">GET /alarms/{id}、POST ack/suppress/notify/close、/alarms/export、/alarm-rules</td><td class="mono">UI-007、NET-003/004/005</td></tr>
          <tr><td class="strong">车辆管理</td><td class="mono">#/vehicles</td><td class="mono">GET /vehicles、/vehicles/{id}、POST /control</td><td class="mono">UI-004、VEH-007</td></tr>
          <tr><td class="strong">资源管理</td><td class="mono">#/resources</td><td class="mono">GET /resources、/elevators；POST release/disable/reset</td><td class="mono">UI-005、RES-008、FLR-006</td></tr>
          <tr><td class="strong">系统设置</td><td class="mono">—</td><td class="mono">GET/PUT /config、GET /audit 未实现</td><td class="mono">UI-009（缺口，见交付报告）</td></tr>
        </tbody>
      </table>

      <div class="sec-title">状态口径（唯一出处 /dict/enums）</div>
      <div class="kv">
        <div><div class="k">任务状态 8</div><div class="v mono">wait / dispatch / load / unload / finished / finished_manual / failed / cancel</div></div>
        <div><div class="k">AGV 状态 7</div><div class="v mono">manual / idle / work / charging / offline / error / transition</div></div>
        <div><div class="k">优先级 4</div><div class="v mono">high / normal / low / none</div></div>
        <div><div class="k">区域状态 5</div><div class="v mono">normal / locking / locked / clearing / disabled</div></div>
        <div><div class="k">告警等级 4</div><div class="v mono">info / warn / error / critical</div></div>
        <div><div class="k">告警状态 4</div><div class="v mono">active / acked / closed / suppressed</div></div>
        <div class="full"><div class="k">电梯阶段 7</div><div class="v mono">call / door_open / enter_done / door_close / arrive / door_open_exit / exit_done</div></div>
      </div>

      <div class="sec-title">运行说明</div>
      <div class="danger-box">
        <Glyph name="info" :size="14" />
        <div>
          本页已接入真实 BFF：启动时自动以 ops.wang 登录，数据来自 PostgreSQL，实时通道为 /ws/v1（ticket），
          WS 不可用时按 ≥3s 轮询 /api/v1/realtime/snapshot?since=。左右数据规模（500 车）以当前地图运行态为准。
        </div>
      </div>
      <div class="flex wrap">
        <span class="chip">Vue 3.5</span>
        <span class="chip">Vite 6</span>
        <span class="chip">Canvas 2D</span>
        <span class="chip amber">ENUM 唯一出处</span>
        <span class="chip green">真实 BFF v1.0</span>
      </div>
    </Drawer>
  </div>
</template>

<style scoped>
.conn-menu {
  position: absolute; top: 32px; right: 0; width: 268px; z-index: 80;
  background: #121719; border: 1px solid var(--line-bright);
  box-shadow: 0 16px 40px rgba(0, 0, 0, 0.55); padding: 4px;
}
.conn-menu .btn { height: 26px; font-size: 11px; }
.poll-cfg { display: flex; align-items: center; gap: 6px; padding: 5px 9px; border-top: 1px solid var(--line-soft); }
.poll-cfg .select { height: 22px; font-size: 10px; margin-left: auto; }
.conn-meta { padding: 7px 9px; font-size: 9px; color: var(--text-mute); line-height: 1.6; border-top: 1px solid var(--line-soft); margin-top: 4px; }
.rail-badge {
  position: absolute; top: 4px; right: 6px; min-width: 14px; height: 14px;
  display: grid; place-items: center; background: var(--red); color: #fff;
  font-family: var(--mono); font-size: 8px; padding: 0 3px; line-height: 1;
}
</style>
