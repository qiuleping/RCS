<script setup>
import { ref, computed, onMounted, onBeforeUnmount, watch } from 'vue'
import { useRouter } from 'vue-router'
import MapCanvas from '../components/map/MapCanvas.vue'
import Drawer from '../components/Drawer.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import StatusPill from '../components/StatusPill.vue'
import Glyph from '../components/Glyph.vue'
import { getGraph, CN, VEHICLE_TYPES, ENUMS } from '../live/maps'
import { dataset, vehiclesById, tasksById, overview, iso, nowIso, OPERATOR } from '../live/data'
import { api } from '../live/api'
import { rt } from '../live/realtime'
import { app, currentMap, floors, fmt, ago, pushToast, toastError, cn } from '../store'

const router = useRouter()
const graph = computed(() => getGraph(app.mapId))
const mapRef = ref(null)
const ov = ref(null)
const events = computed(() => rt.feed.slice(0, 9))
const selectedVehicle = ref(null)
const selectedTask = ref(null)
const selectedTaskDetail = ref(null)
const selectedElevator = ref(null)
const vehicleSnap = ref(null)
const layerOpen = ref(true)
const filterOpen = ref(false)
const statusFilter = ref([])
const typeFilter = ref('')
const layers = ref({ areas: true, edges: true, stations: true, locations: true, vehicles: true, congestion: true, alarms: true, elevators: true, grid: true, paths: true })
const busy = ref(false)
const cmdState = ref(null)
const areaRev = ref(0)
const fps = ref(0)
const focusPoint = ref(null)
const confirm = ref({ open: false, kind: 'warn', title: '', text: '', action: null, confirmText: '确认' })
const controlTarget = ref('')
const reason = ref('')
let snapshotTimer = null
let overviewTimer = null
let lastOverviewAt = 0

const vehicles = computed(() => {
  void rt.revision
  let list = dataset.vehicles.filter(v => v.mapId === app.mapId)
  if (statusFilter.value.length) list = list.filter(v => statusFilter.value.includes(v.status))
  if (typeFilter.value) list = list.filter(v => v.typeCode === typeFilter.value)
  return list
})
const activeAlarms = computed(() => {
  void rt.revision
  return dataset.alarms.filter(a => a.mapId === app.mapId && a.status === 'active')
})
const areas = computed(() => {
  void areaRev.value
  void rt.revision
  return graph.value.areas.filter(a => a.floorId === app.floorId)
})
const elevators = computed(() => {
  void rt.revision
  return (graph.value.elevators || []).filter(e => !e.servedFloors?.length || e.servedFloors.includes(app.floorId))
})
const floorCount = computed(() => vehicles.value.filter(v => v.position?.floorId === app.floorId).length)
const congestion = computed(() => {
  const counts = new Map()
  vehicles.value.forEach(v => { if (v.position?.edgeId && v.status === 'work') counts.set(v.position.edgeId, (counts.get(v.position.edgeId) || 0) + 1) })
  return [...counts.entries()].filter(([, c]) => c >= 10).sort((a, b) => b[1] - a[1]).slice(0, 5)
    .map(([edgeId, count]) => ({ edgeId, count, level: count >= 16 ? 'high' : 'mid' }))
})
const taskActions = computed(() => selectedTaskDetail.value?.actions || [])
const taskCrossLayer = computed(() => {
  const list = taskActions.value
  return list.length > 1 && list.some(a => a.layer !== list[0].layer)
})

async function loadOverview () {
  lastOverviewAt = Date.now()
  const res = await api.overview(app.mapId)
  ov.value = res.data
}

// P-12：区域/电梯/资源运行时状态来自独立查询接口，不用地图静态图代替。
async function loadRuntime () {
  try {
    const [els, ars, res] = await Promise.all([
      api.listElevators(app.mapId),
      api.listAreas(app.mapId),
      api.listResources({ mapId: app.mapId })
    ])
    els.data.forEach(e => {
      const cur = (graph.value.elevators || []).find(x => x.id === e.id || x.code === e.code)
      if (cur) Object.assign(cur, e)
      else graph.value.elevators.push(e)
    })
    ars.data.forEach(a => {
      const cur = (graph.value.areas || []).find(x => x.areaId === a.areaId && x.floorId === a.floorId)
      if (cur) Object.assign(cur, a)
    })
    dataset.resources = res.data
    areaRev.value++
  } catch (e) {
    console.warn('[rcs] 运行时区域/电梯/资源加载失败', e)
  }
}

function scheduleOverview () {
  if (overviewTimer) return
  const wait = Math.max(0, 1000 - (Date.now() - lastOverviewAt))
  overviewTimer = setTimeout(async () => {
    overviewTimer = null
    try { await loadOverview() } catch { /* 实时通道降级时保留旧值 */ }
  }, wait)
}

async function loadTaskDetail (taskId) {
  selectedTaskDetail.value = null
  if (!taskId) return
  try {
    const res = await api.getTask(taskId)
    if (selectedVehicle.value?.taskId === taskId) selectedTaskDetail.value = res.data
  } catch { /* 任务可能已结束 */ }
}

function focusObject (obj) {
  if (!obj?.id && !obj?.objectId) return
  const id = obj.id || obj.objectId
  if (obj.type === 'vehicle' || obj.objectType === 'vehicle') {
    const v = dataset.vehicles.find(x => x.code === id || x.id === id)
    if (v) {
      if (v.mapId !== app.mapId) app.mapId = v.mapId
      onPick({ type: 'vehicle', id: v.id, item: v })
      focusPoint.value = { x: v.position.x, y: v.position.y, nonce: Date.now() }
    }
  } else if (obj.type === 'elevator' || obj.objectType === 'elevator') {
    const e = (graph.value.elevators || []).find(x => x.code === id || x.id === id)
    if (e) selectedElevator.value = e
  }
}

onMounted(async () => {
  await Promise.all([loadOverview().catch(() => {}), loadRuntime()])
  applyFocusFromStore()
  snapshotTimer = setInterval(() => {
    if (selectedVehicle.value) {
      const v = vehiclesById.get(selectedVehicle.value.id)
      if (v) vehicleSnap.value = { ...v, position: { ...v.position } }
    }
  }, 900)
})
onBeforeUnmount(() => {
  clearInterval(snapshotTimer)
  clearTimeout(overviewTimer)
})

watch(() => rt.revision, scheduleOverview)
watch(() => app.mapId, () => { loadOverview().catch(() => {}); loadRuntime(); applyFocusFromStore() })
watch(() => app.focusObject, applyFocusFromStore)

async function openElevator (e) {
  selectedElevator.value = e
  selectedVehicle.value = null
  try {
    const res = await api.getElevator(e.id)
    Object.assign(e, res.data)
    selectedElevator.value = e
  } catch { /* 保留运行时列表数据 */ }
}

function applyFocusFromStore () {
  if (!app.focusObject) return
  focusObject(app.focusObject)
  app.focusObject = null
}


function onPick (hit) {
  if (!hit) return
  if (hit.type === 'vehicle') {
    selectedVehicle.value = hit.item
    vehicleSnap.value = { ...hit.item, position: { ...hit.item.position } }
    cmdState.value = null
    selectedTask.value = hit.item.taskId ? tasksById.get(hit.item.taskId) : null
    selectedTaskDetail.value = null
    if (hit.item.taskId) void loadTaskDetail(hit.item.taskId)
    selectedElevator.value = null
  } else if (hit.type === 'station') {
    const ev = graph.value.elevators.find(e => e.hallStation === hit.id || e.hallStations?.[app.floorId] === hit.id)
    if (ev) openElevator(ev)
  } else if (hit.type === 'area') {
    pushToast({ kind: 'info', title: `区域 ${hit.id}`, message: `状态 ${cn('areaState', hit.item.state)} · 容量 ${hit.item.capacity}`, meta: `areaId=${hit.id} · floor=${hit.item.floorId}` })
  }
}

function toggleLayer (k) { layers.value[k] = !layers.value[k] }
function toggleStatus (s) {
  const i = statusFilter.value.indexOf(s)
  if (i >= 0) statusFilter.value.splice(i, 1)
  else statusFilter.value.push(s)
}
function clearFilters () { statusFilter.value = []; typeFilter.value = '' }

function askControl (command) {
  const labels = { pause: '暂停', resume: '恢复', to_standby: '回待命', to_charge: '去充电', manual: '切换手动', auto: '恢复自动', cancel_task: '取消当前任务' }
  controlTarget.value = command
  reason.value = ''
  confirm.value = {
    open: true,
    kind: command === 'pause' || command === 'manual' ? 'warn' : 'normal',
    title: `下发车辆控制指令 · ${labels[command]}`,
    text: `目标车辆 ${vehicleSnap.value.code}（${cn('agvStatus', vehicleSnap.value.status)}）。指令下发后界面将依次显示 issued → acked / failed，超时 ${5000}ms（VEH-007）。`,
    confirmText: '下发指令',
    action: () => doControl(command)
  }
}

async function doControl (command) {
  busy.value = true
  try {
    const res = await api.controlVehicle(vehicleSnap.value.id, command, { reason: reason.value })
    const commandId = res.data.commandId
    cmdState.value = { state: 'issued', commandId, timeoutMs: res.data.timeoutMs, command }
    confirm.value.open = false
    pushToast({ kind: 'info', title: '指令已下发', message: `${vehicleSnap.value.code} · ${command}`, meta: `commandId=${commandId}` })
    const started = Date.now()
    const timer = setInterval(async () => {
      const event = rt.commands[commandId]
      if (event) {
        clearInterval(timer)
        cmdState.value = { ...cmdState.value, state: event.state }
        const ok = event.state === 'acked'
        if (ok) {
          try {
            const fresh = await api.getVehicle(vehicleSnap.value.id)
            vehicleSnap.value = fresh.data
          } catch { /* 保留当前快照 */ }
        }
        events.value.unshift({ id: String(Date.now()), topic: 'vehicle.command', at: nowIso(), text: `${vehicleSnap.value.code} · ${command} · ${event.state}`, level: ok ? 'info' : 'error' })
      } else if (Date.now() - started > (res.data.timeoutMs || 5000)) {
        clearInterval(timer)
        cmdState.value = { ...cmdState.value, state: 'failed' }
        events.value.unshift({ id: String(Date.now()), topic: 'vehicle.command', at: nowIso(), text: `${vehicleSnap.value.code} · ${command} · failed(timeout)`, level: 'error' })
      }
    }, 400)
  } catch (e) {
    toastError('指令下发失败', e)
  } finally { busy.value = false }
}

async function setAreaState (area, state) {
  controlTarget.value = 'area'
  reason.value = ''
  confirm.value = {
    open: true, kind: 'danger', title: `区域状态变更 · ${area.areaId}`,
    text: `将 ${area.floorId}F ${area.name} 置为「${cn('areaState', state)}」。封锁 ≤3 秒生效，新任务不再进入；变更将记录操作人、原因与时间并写审计（ARE-004 / NFR-018）。`,
    confirmText: '确认变更',
    action: async () => {
      if (!reason.value.trim()) { pushToast({ kind: 'warn', title: '请填写操作原因', message: '区域状态变更要求 reason 1..200 字（C-06）' }); return }
      try {
        const res = await api.setAreaState(area.areaId, state, app.mapId, reason.value.trim())
        Object.assign(area, res.data)
        areaRev.value++
        confirm.value.open = false
        pushToast({ kind: 'ok', title: '区域状态已生效', message: `${area.areaId} → ${cn('areaState', state)}`, meta: 'audit_log 已写入 · WS area.state' })
      } catch (e) {
        toastError('区域状态变更失败', e)
      }
    }
  }
}

function manualElevator (ev, action) {
  controlTarget.value = 'elevator'
  reason.value = ''
  confirm.value = {
    open: true, kind: 'warn', title: `人工介入 · ${ev.code}`,
    text: `执行「${action === 'call' ? '手动呼梯' : action === 'confirm_floor' ? '确认楼层' : '手动放行'}」，操作二次确认并写审计；介入节点将出现在任务时间线与电梯行程七阶段记录中（FLR-007）。`,
    confirmText: '执行',
    action: async () => {
      if (!reason.value.trim()) { pushToast({ kind: 'warn', title: '请填写操作原因', message: '电梯人工介入要求 reason 1..200 字（C-05）' }); return }
      try {
        const res = await api.manualElevator(ev.id, { action, floor: app.floorId, reason: reason.value.trim() })
        Object.assign(ev, res.data)
        confirm.value.open = false
        pushToast({ kind: 'ok', title: '人工介入已下发', message: `${ev.code} · ${action}`, meta: 'audit_log 已写入 · elevator.state' })
      } catch (e) {
        toastError('人工介入失败', e)
      }
    }
  }
}

function openTask () {
  const t = selectedTaskDetail.value || selectedTask.value
  if (!t) return
  if (t.extTaskId) app.taskKeyword = t.extTaskId
  app.taskOpenId = t.id
  router.push('/tasks')
}

function closeVehicle () {
  selectedVehicle.value = null
  vehicleSnap.value = null
  selectedTask.value = null
  selectedTaskDetail.value = null
}

const topicColor = (t) => t === 'task.status' ? 'var(--amber)' : t === 'vehicle.position' ? 'var(--cyan)' : t === 'vehicle.command' ? 'var(--violet)' : 'var(--text-dim)'
const barPct = computed(() => {
  if (!ov.value) return 0
  return Math.round((ov.value.vehicles.online / ov.value.vehicles.total) * 100)
})
</script>

<template>
  <div class="view">
    <header class="view-hd">
      <div class="titles">
        <h1>实时监控 <em>LIVE MONITOR</em></h1>
        <span class="sub">{{ currentMap.name }} · {{ currentMap.code }} · {{ app.floorId }}F · 订阅 vehicle.position / task.status / resource.state / alarm</span>
      </div>
      <div class="spacer" />
      <div v-if="rt.mode !== 'ws'" class="chip" :class="rt.mode === 'polling' ? 'amber' : 'red'">
        <Glyph name="wifi" :size="12" />
        {{ rt.mode === 'polling' ? '降级轮询 · 3s' : '实时通道断开 · 重连中' }}
      </div>
      <button class="btn" :class="{ on: layerOpen }" @click="layerOpen = !layerOpen">
        <Glyph name="layers" :size="13" /> 图层
      </button>
      <button class="btn" :class="{ on: filterOpen }" @click="filterOpen = !filterOpen">
        <Glyph name="filter" :size="13" /> 过滤
        <span v-if="statusFilter.length || typeFilter" class="badge">{{ statusFilter.length + (typeFilter ? 1 : 0) }}</span>
      </button>
      <button class="btn" title="适配窗口" @click="mapRef?.fit()"><Glyph name="maximize" :size="13" /></button>
    </header>

    <div class="view-bd monitor-bd">
      <!-- KPI -->
      <div class="kpi-strip">
        <div class="kpi">
          <span class="micro">在线车辆 ONLINE</span>
          <div class="v"><b class="mono">{{ ov?.vehicles.online ?? '—' }}</b><i class="mono">/ {{ ov?.vehicles.total ?? '—' }}</i></div>
          <div class="bar"><i :style="{ width: barPct + '%' }" /></div>
        </div>
        <div class="kpi">
          <span class="micro">作业中 WORKING</span>
          <div class="v"><b class="mono">{{ ov?.vehicles.work ?? '—' }}</b><i class="mono">台</i></div>
          <span class="delta">充电 {{ ov?.vehicles.charging ?? 0 }} · 故障 {{ ov?.vehicles.error ?? 0 }}</span>
        </div>
        <div class="kpi">
          <span class="micro">活跃任务 ACTIVE TASKS</span>
          <div class="v"><b class="mono">{{ ov?.tasks.active ?? '—' }}</b><i class="mono">条</i></div>
          <span class="delta">等待 {{ ov?.tasks.wait ?? 0 }} · 今日完成 {{ ov?.tasks.finishedToday ?? 0 }}</span>
        </div>
        <div class="kpi">
          <span class="micro">活跃告警 ALARMS</span>
          <div class="v"><b class="mono" :style="{ color: activeAlarms.length ? 'var(--red)' : 'var(--text)' }">{{ activeAlarms.length }}</b><i class="mono">条</i></div>
          <span class="delta">严重 {{ activeAlarms.filter(a => a.level === 'critical').length }}</span>
        </div>
        <div class="kpi">
          <span class="micro">实时通道 REALTIME</span>
          <div class="v"><b class="mono" style="font-size:15px">{{ rt.mode === 'ws' ? 'WS' : rt.mode === 'polling' ? 'POLL' : 'OFF' }}</b><span class="sep">/</span><b class="mono" style="font-size:15px">{{ rt.msgPerSec }}</b><i class="mono">msg/s</i></div>
          <span class="delta">{{ rt.mode === 'polling' ? `降级轮询 ${rt.pollIntervalMs / 1000}s` : rt.mode === 'ws' ? `延迟 ${rt.latencyMs}ms` : '重连中' }} · UI-011</span>
        </div>
        <div class="kpi">
          <span class="micro">本层渲染 RENDER</span>
          <div class="v"><b class="mono">{{ floorCount }}</b><i class="mono">台</i><span class="sep">/</span><b class="mono" style="font-size:15px">{{ fps }}</b><i class="mono">fps</i></div>
          <span class="delta">{{ app.floorId }}F · 目标 60fps（判据 ≥25）</span>
        </div>
      </div>

      <div class="mon-body">
        <!-- 左侧 -->
        <aside class="mon-side left scroll">
          <div v-if="layerOpen" class="panel corner">
            <div class="panel-hd">图层控制<span class="right micro">UI-002</span></div>
            <div class="panel-bd layer-list">
              <label v-for="(v, k) in layers" :key="k" class="layer-row">
                <input type="checkbox" :checked="v" @change="toggleLayer(k)" />
                <span>{{ { areas: '区域边界', edges: '路径边', stations: '站点', locations: '库位', vehicles: '车辆位置', congestion: '拥堵路段', alarms: '告警点', elevators: '电梯', grid: '坐标网格', paths: '任务路径' }[k] }}</span>
                <em v-if="k === 'vehicles'" class="mono">{{ vehicles.length }}</em>
              </label>
              <div class="micro" style="margin-top:6px">关闭图层后不参与渲染（判据 2）</div>
            </div>
          </div>

          <div class="panel corner">
            <div class="panel-hd">区域状态<span class="right mono">{{ areas.length }}</span></div>
            <div class="panel-bd area-list">
              <div v-if="!areas.length" class="empty" style="padding:14px">本层（{{ app.floorId }}F）无区域定义</div>
              <div v-for="a in areas" :key="a.areaId" class="area-row">
                <div class="row1">
                  <b class="mono">{{ a.areaId }}</b>
                  <StatusPill :value="a.state" group="areaState" />
                  <span class="right mono">{{ a.vehiclesInArea ?? vehicles.filter(v => v.position.areaId === a.areaId && v.position.floorId === a.floorId).length }}/{{ a.capacity || '∞' }}</span>
                </div>
                <div class="row2">
                  <span>{{ a.name }}</span>
                  <span v-if="a.stateReason" class="mono" style="color:var(--amber)">{{ a.stateReason }}</span>
                  <span v-if="a.state === 'locking' || a.state === 'clearing'" class="right mono">清场 {{ a.clearingProgress ?? 0 }}%</span>
                </div>
                <div class="area-actions">
                  <button v-if="a.state === 'normal'" class="btn sm" @click="setAreaState(a, 'locking')">封锁</button>
                  <button v-if="a.state === 'locking'" class="btn sm" @click="setAreaState(a, 'locked')">完成封锁</button>
                  <button v-if="a.state !== 'normal'" class="btn sm" @click="setAreaState(a, 'normal')">恢复</button>
                </div>
              </div>
            </div>
          </div>

          <div class="panel corner">
            <div class="panel-hd">电梯<span class="right micro">FLR-006</span></div>
            <div class="panel-bd elev-list">
              <button v-for="e in elevators" :key="e.id" class="elev-row" @click="openElevator(e)">
                <div class="row1">
                  <b class="mono">{{ e.code }}</b>
                  <span class="mono dim">{{ e.servedFloors.join('/') }}F</span>
                  <span class="chip" :class="e.commState === 'fault' ? 'red' : 'green'">{{ e.commState }}</span>
                  <span class="right mono">{{ e.currentFloor }}F {{ e.direction === 'up' ? '↑' : e.direction === 'down' ? '↓' : '·' }}</span>
                </div>
                <div class="row2">
                  <span class="mono">door={{ e.doorState }}</span>
                  <span class="mono">phase={{ e.phase }}</span>
                </div>
              </button>
            </div>
          </div>
        </aside>

        <!-- 地图 -->
        <section class="panel corner map-panel">
          <div class="panel-hd" style="position:absolute;top:0;left:0;right:0;z-index:3;background:rgba(14,18,19,.85);backdrop-filter:blur(3px)">
            <Glyph name="map" :size="12" />
            {{ app.floorId }}F 运行视图
            <span class="right mono">{{ graph.mapCode }} · floor {{ app.floorId }}</span>
          </div>
          <div class="map-host">
            <MapCanvas
              ref="mapRef"
              :graph="graph"
              :floor-id="app.floorId"
              :vehicles="vehicles"
              :layers="layers"
              :alarms="activeAlarms"
              :selected-vehicle-id="selectedVehicle?.id || ''"
              :highlight-vehicles="[]"
              :focus="focusPoint"
              mode="view"
              @pick="onPick"
              @fps="fps = $event"
            />
            <div v-if="!floorCount" class="map-empty">
              <b>{{ app.floorId }}F 当前无车辆</b>
              <span>车辆按楼层独立渲染，不跨层串显（FLR-006）；跨层任务在任务详情中可见当前阶段与下一楼层。</span>
            </div>
            <div class="map-legend">
              <span v-for="s in ENUMS.agvStatus" :key="s"><i :style="{ background: { work:'#6dbf8b', idle:'#56c6d3', charging:'#6f9fe0', offline:'#5c6a6f', error:'#e05a4e', manual:'#a78bc8', transition:'#e5a13a' }[s] }" />{{ cn('agvStatus', s) }}</span>
            </div>
          </div>
        </section>

        <!-- 右侧 -->
        <aside class="mon-side right scroll">
          <div v-if="filterOpen" class="panel corner">
            <div class="panel-hd">车辆过滤<span class="right"><button class="btn sm ghost" @click="clearFilters">清空</button></span></div>
            <div class="panel-bd col" style="gap:7px">
              <div class="flex wrap" style="gap:4px">
                <button v-for="s in ENUMS.agvStatus" :key="s" class="btn sm" :class="{ on: statusFilter.includes(s) }" @click="toggleStatus(s)">
                  {{ cn('agvStatus', s) }}
                </button>
              </div>
              <select v-model="typeFilter" class="select">
                <option value="">全部车型</option>
                <option v-for="t in VEHICLE_TYPES" :key="t.code" :value="t.code">{{ t.code }} · {{ t.name }}</option>
              </select>
            </div>
          </div>

          <div class="panel corner">
            <div class="panel-hd">实时事件<span class="right"><span class="spark" :class="rt.mode" />{{ rt.mode }}</span></div>
            <div class="panel-bd flush">
              <div class="event-list">
                <div v-for="e in events" :key="e.id" class="event">
                  <i class="line" :style="{ background: topicColor(e.topic) }" />
                  <div class="body">
                    <div class="topic mono" :style="{ color: topicColor(e.topic) }">{{ e.topic }}</div>
                    <div class="text ellipsis">{{ e.text }}</div>
                    <div class="mono-xs">{{ fmt(e.at, false) }}</div>
                  </div>
                </div>
              </div>
            </div>
          </div>

          <div class="panel corner">
            <div class="panel-hd">拥堵路段<span class="right mono">{{ congestion.length }}</span></div>
            <div class="panel-bd">
              <div v-if="!congestion.length" class="empty" style="padding:14px"><b>当前无拥堵</b>路段占用率低于阈值</div>
              <div v-for="c in congestion" :key="c.edgeId" class="cong-row">
                <i :class="c.level" />
                <span class="mono">{{ c.edgeId }}</span>
                <span class="right mono" :style="{ color: c.level === 'high' ? '#f0a49a' : '#e9c894' }">{{ c.count }} 车</span>
              </div>
              <div class="micro" style="margin-top:6px">颜色可辨识（SCH-003 占用可视化 / UI-002 判据 4）</div>
            </div>
          </div>
        </aside>
      </div>
    </div>

    <!-- 车辆详情抽屉 -->
    <Drawer v-if="vehicleSnap" :title="vehicleSnap.code" :subtitle="`${vehicleSnap.typeCode} · ${vehicleSnap.mapCode} · VDA5050`" width="540px" @close="closeVehicle">
      <template #title>
        <span class="mono">{{ vehicleSnap.code }}</span>
        <StatusPill :value="vehicleSnap.status" group="agvStatus" />
        <span v-if="vehicleSnap.status === 'offline'" class="chip red">离线不可控制</span>
      </template>
      <div class="sec-title">实时状态 <span class="right mono-xs">{{ ago(vehicleSnap.updatedAt) }}更新</span></div>
      <div class="kv">
        <div><div class="k">电量 battery</div><div class="v mono">{{ vehicleSnap.battery }}%</div></div>
        <div><div class="k">车型 machineType</div><div class="v mono">{{ vehicleSnap.typeCode }}</div></div>
        <div><div class="k">楼层 / 区域</div><div class="v mono">{{ vehicleSnap.position.floorId }}F · {{ vehicleSnap.position.areaId }}</div></div>
        <div><div class="k">坐标 pose</div><div class="v mono">{{ vehicleSnap.position.x.toFixed(2) }}, {{ vehicleSnap.position.y.toFixed(2) }}, {{ vehicleSnap.position.yaw.toFixed(2) }}</div></div>
        <div><div class="k">令牌 token</div><div class="v mono">{{ vehicleSnap.token || '—' }}</div></div>
        <div><div class="k">协议 protocol</div><div class="v mono">{{ vehicleSnap.protocol }}</div></div>
        <div><div class="k">最后心跳</div><div class="v mono">{{ fmt(vehicleSnap.lastHeartbeatAt) }}</div></div>
        <div><div class="k">当前任务</div><div class="v mono">
          <span v-if="selectedTask" class="link" @click="openTask">{{ selectedTask.extTaskId }}</span>
          <span v-else>—</span>
        </div></div>
        <div class="full"><div class="k">内部状态 internalStatus（仅排障）</div><div class="v mono">{{ vehicleSnap.internalStatus || '—' }} · 私有状态统一映射到 7 种对外状态（VEH-006）</div></div>
      </div>

      <div v-if="selectedTask" class="task-mini">
        <div class="flex">
          <StatusPill :value="selectedTask.status" />
          <span class="mono" style="font-size:11px">{{ selectedTask.extTaskId }}</span>
          <span class="right mono-xs">{{ cn('priority', selectedTask.priority) }}优先级</span>
        </div>
        <div class="mono-xs" style="margin-top:5px">
          <template v-if="taskActions.length >= 2">
            {{ taskActions[0].station }}（{{ taskActions[0].layer }}F） → {{ taskActions[1].station }}（{{ taskActions[1].layer }}F）
            · {{ taskCrossLayer ? '跨层任务' : '同层任务' }}
          </template>
          <template v-else>
            {{ selectedTask.currentStation || '—' }} · {{ selectedTask.currentLayer }}F · 任务动作加载中
          </template>
        </div>
        <button class="btn sm" style="margin-top:7px" @click="openTask">打开任务详情 <Glyph name="chevron" :size="10" /></button>
      </div>

      <div class="sec-title">控制指令 <span class="right mono-xs">VEH-007 · 二次确认 + 三态回执</span></div>
      <div class="flex wrap" style="gap:6px">
        <button class="btn sm" :disabled="vehicleSnap.status === 'offline'" @click="askControl('pause')"><Glyph name="pause" :size="11" />暂停</button>
        <button class="btn sm" :disabled="vehicleSnap.status === 'offline'" @click="askControl('resume')"><Glyph name="play" :size="11" />恢复</button>
        <button class="btn sm" :disabled="vehicleSnap.status === 'offline'" @click="askControl('to_standby')">回待命</button>
        <button class="btn sm" :disabled="vehicleSnap.status === 'offline'" @click="askControl('to_charge')"><Glyph name="bolt" :size="11" />去充电</button>
        <button class="btn sm" :disabled="vehicleSnap.status === 'offline'" @click="askControl('manual')">切换手动</button>
        <button class="btn sm" :disabled="vehicleSnap.status === 'offline'" @click="askControl('auto')">恢复自动</button>
      </div>
      <div v-if="cmdState" class="cmd-state">
        <div class="flex">
          <span class="mono-xs">commandId={{ cmdState.commandId }}</span>
          <span class="right mono-xs">timeout={{ cmdState.timeoutMs }}ms</span>
        </div>
        <div class="track">
          <span :class="{ on: true }">issued</span>
          <span :class="{ on: cmdState.state === 'acked' }">acked</span>
          <span :class="{ on: cmdState.state === 'failed', err: cmdState.state === 'failed' }">failed</span>
        </div>
      </div>
      <div v-if="vehicleSnap.status === 'offline'" class="warn-box">
        <Glyph name="alarm" :size="14" /> 车辆离线（最后心跳 {{ fmt(vehicleSnap.lastHeartbeatAt) }}），控制按钮禁用；其占用资源由 RES-007 释放后其他车辆可用。
      </div>

      <template #footer>
        <span class="mono-xs">点击地图其他车辆可切换 · 详情不离开当前视图（UI-002 判据 3）</span>
        <button class="btn right" @click="openTask">任务中心</button>
      </template>
    </Drawer>

    <!-- 电梯抽屉 -->
    <Drawer v-if="selectedElevator" :title="`电梯 ${selectedElevator.code}`" :subtitle="`servedFloors=${selectedElevator.servedFloors.join(',')} · capacity=${selectedElevator.capacity}`" width="500px" @close="selectedElevator = null">
      <div class="sec-title">实时状态</div>
      <div class="kv">
        <div><div class="k">当前楼层</div><div class="v mono">{{ selectedElevator.currentFloor }}F</div></div>
        <div><div class="k">运行方向</div><div class="v mono">{{ selectedElevator.direction }}</div></div>
        <div><div class="k">门状态</div><div class="v mono">{{ selectedElevator.doorState }}</div></div>
        <div><div class="k">通信状态</div><div class="v mono"><span :style="{ color: selectedElevator.commState === 'fault' ? 'var(--red)' : 'var(--green)' }">{{ selectedElevator.commState }}</span></div></div>
        <div><div class="k">电梯状态</div><div class="v mono">{{ selectedElevator.state }}</div></div>
        <div><div class="k">轿厢容量</div><div class="v mono">{{ selectedElevator.capacity }}</div></div>
        <div class="full"><div class="k">超时配置 timeoutConfig（秒）</div><div class="v mono">call {{ selectedElevator.timeoutConfig.call }} · enter {{ selectedElevator.timeoutConfig.enter }} · close {{ selectedElevator.timeoutConfig.close }} · arrive {{ selectedElevator.timeoutConfig.arrive }}</div></div>
      </div>
      <div class="sec-title">七阶段时间线</div>
      <div class="timeline">
        <div v-for="(p, i) in ENUMS.elevatorPhase" :key="p" class="tl-item" :class="{ 'is-current': p === selectedElevator.phase }">
          <span class="seq mono">{{ String(i + 1).padStart(2, '0') }}</span>
          <span class="rail-dot"><i /></span>
          <div class="tl-body">
            <div class="line"><b class="mono" style="font-size:11px">{{ p }}</b><span class="dim fs11">{{ ['呼梯', '门开', '进梯完成', '关门', '到层', '门开（出梯）', '出梯完成'][i] }}</span></div>
            <div class="meta">
              <span>{{ p === selectedElevator.phase ? '进行中' : (ENUMS.elevatorPhase.indexOf(p) < ENUMS.elevatorPhase.indexOf(selectedElevator.phase) ? '已完成' : '待执行') }}</span>
            </div>
          </div>
        </div>
      </div>
      <div class="sec-title">乘梯行程 <span class="right mono-xs">GET /elevators/{id} · 最近 {{ selectedElevator.trips?.length || 0 }} 条</span></div>
      <div v-if="selectedElevator.trips?.length" class="trip-list">
        <div v-for="t in selectedElevator.trips.slice(0, 5)" :key="t.id" class="trip-row">
          <span class="mono">{{ t.vehicleCode || '—' }}</span>
          <span class="mono-xs">{{ t.fromFloor }}F → {{ t.toFloor }}F</span>
          <span class="chip">{{ t.phase }}</span>
          <span class="right mono-xs">{{ fmt(t.createdAt, false) }} · {{ t.status }}</span>
        </div>
      </div>
      <div v-else class="empty" style="padding:10px">暂无乘梯行程记录</div>

      <div class="sec-title">人工介入 <span class="right mono-xs">FLR-007 · 写审计</span></div>
      <div class="flex wrap">
        <button class="btn sm" @click="manualElevator(selectedElevator, 'call')">手动呼梯</button>
        <button class="btn sm" @click="manualElevator(selectedElevator, 'confirm_floor')">确认楼层</button>
        <button class="btn sm" @click="manualElevator(selectedElevator, 'release')">手动放行</button>
      </div>
      <div class="warn-box" v-if="selectedElevator.commState === 'fault'">
        <Glyph name="alarm" :size="14" /> 梯控通信故障：跨层任务已挂起并告警（FLR-004），改派其他电梯后已完成阶段不重复执行。
      </div>
    </Drawer>

    <ConfirmDialog
      :open="confirm.open"
      :title="confirm.title"
      :kind="confirm.kind"
      :confirm-text="confirm.confirmText"
      :busy="busy"
      @close="confirm.open = false"
      @confirm="confirm.action && confirm.action()"
    >
      <div class="danger-box" v-if="confirm.kind === 'danger'">
        <Glyph name="alarm" :size="14" /> 危险操作：将立即生效并写入审计日志（NFR-018），不可撤销。
      </div>
      <div class="fs12 dim" style="line-height:1.6">{{ confirm.text }}</div>
      <div class="field" v-if="controlTarget">
        <label>操作原因（写入审计）</label>
        <input v-model="reason" class="input" placeholder="如：现场人工调度，需临时暂停" />
      </div>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.monitor-bd { gap: 8px; }
.kpi-strip {
  display: grid; grid-template-columns: repeat(6, minmax(0, 1fr));
  border: 1px solid var(--line); background: #0f1314;
}
.kpi { padding: 8px 12px; border-right: 1px solid var(--line-soft); display: flex; flex-direction: column; gap: 3px; min-width: 0; }
.kpi:last-child { border-right: 0; }
.kpi .v { display: flex; align-items: baseline; gap: 4px; }
.kpi .v b { font-size: 22px; font-weight: 500; line-height: 1.1; letter-spacing: -0.01em; }
.kpi .v i { font-style: normal; font-size: 10px; color: var(--text-mute); }
.kpi .v .sep { color: var(--line-bright); margin: 0 2px; }
.kpi .delta { font-size: 10px; color: var(--text-mute); font-family: var(--mono); }
.kpi .bar { height: 2px; background: #232b2e; margin-top: 2px; }
.kpi .bar i { display: block; height: 100%; background: var(--green); }

.mon-body { flex: 1; min-height: 0; display: grid; grid-template-columns: 246px minmax(0, 1fr) 292px; gap: 8px; }
.mon-side { display: flex; flex-direction: column; gap: 8px; min-height: 0; overflow: auto; padding-right: 1px; }
.map-panel { position: relative; min-height: 0; overflow: hidden; }
.map-host { position: absolute; inset: 0; }
.map-empty {
  position: absolute; left: 50%; top: 50%; transform: translate(-50%, -50%);
  width: min(380px, 80%); text-align: center; background: rgba(12, 16, 17, 0.9);
  border: 1px solid var(--line); padding: 14px;
}
.map-empty b { display: block; margin-bottom: 4px; }
.map-empty span { font-size: 11px; color: var(--text-mute); line-height: 1.6; }
.map-legend {
  position: absolute; left: 8px; bottom: 8px; display: flex; flex-wrap: wrap; gap: 4px 10px;
  background: rgba(10, 13, 14, 0.78); border: 1px solid var(--line-soft); padding: 5px 8px; max-width: 76%;
}
.map-legend span { display: inline-flex; align-items: center; gap: 4px; font-size: 9px; color: var(--text-mute); font-family: var(--mono); }
.map-legend i { width: 5px; height: 5px; border-radius: 50%; }

.layer-list { display: flex; flex-direction: column; gap: 2px; }
.layer-row { display: flex; align-items: center; gap: 7px; padding: 3px 2px; font-size: 11px; color: var(--text-dim); cursor: pointer; }
.layer-row:hover { background: rgba(255, 255, 255, 0.03); }
.layer-row input { appearance: none; width: 11px; height: 11px; border: 1px solid var(--line-bright); background: #0a0d0e; position: relative; cursor: pointer; margin: 0; }
.layer-row input:checked { background: var(--amber); border-color: var(--amber); }
.layer-row input:checked::after { content: ''; position: absolute; left: 3px; top: 0; width: 2px; height: 5px; border: solid #16120a; border-width: 0 1.5px 1.5px 0; transform: rotate(42deg); }
.layer-row em { margin-left: auto; font-style: normal; color: var(--text-mute); font-size: 10px; }

.area-list { display: flex; flex-direction: column; gap: 6px; }
.area-row { border: 1px solid var(--line-soft); padding: 5px 7px; }
.area-row .row1 { display: flex; align-items: center; gap: 6px; }
.area-row .row2 { display: flex; gap: 8px; font-size: 10px; color: var(--text-mute); margin-top: 3px; }
.area-actions { display: flex; gap: 4px; margin-top: 5px; }
.area-actions .btn { height: 19px; font-size: 10px; padding: 0 6px; }

.elev-list { display: flex; flex-direction: column; gap: 5px; }
.elev-row { text-align: left; background: transparent; border: 1px solid var(--line-soft); padding: 5px 7px; cursor: pointer; color: var(--text-dim); width: 100%; }
.elev-row:hover { border-color: var(--line-bright); background: rgba(255, 255, 255, 0.02); }
.elev-row .row1 { display: flex; align-items: center; gap: 6px; font-size: 11px; }
.elev-row .row2 { display: flex; gap: 9px; font-size: 9px; color: var(--text-mute); margin-top: 3px; }
.elev-row .chip { font-size: 8px; padding: 0 4px; }

.event-list { display: flex; flex-direction: column; max-height: 268px; overflow: auto; }
.event { display: flex; gap: 8px; padding: 6px 9px; border-bottom: 1px solid var(--line-soft); }
.event .line { width: 2px; flex: 0 0 2px; background: var(--cyan); align-self: stretch; }
.event .body { min-width: 0; flex: 1; }
.event .topic { font-size: 9px; letter-spacing: 0.04em; }
.event .text { font-size: 11px; color: var(--text-dim); margin: 1px 0; }
.spark { display: inline-block; width: 5px; height: 5px; border-radius: 50%; background: var(--green); }
.spark.polling { background: var(--amber); }
.spark.offline { background: var(--red); }

.cong-row { display: flex; align-items: center; gap: 7px; font-size: 11px; padding: 3px 0; }
.cong-row i { width: 14px; height: 3px; background: var(--amber); }
.cong-row i.high { background: var(--red); }

.trip-list { display: flex; flex-direction: column; gap: 4px; }
.trip-row { display: flex; align-items: center; gap: 8px; border: 1px solid var(--line-soft); padding: 5px 8px; font-size: 11px; }

.task-mini { border: 1px solid var(--line); padding: 8px; background: #0d1112; }
.cmd-state { border: 1px solid var(--line-soft); padding: 8px; background: #0d1112; }
.cmd-state .track { display: flex; gap: 4px; margin-top: 7px; }
.cmd-state .track span {
  flex: 1; text-align: center; font-family: var(--mono); font-size: 9px;
  border: 1px solid var(--line); padding: 3px 0; color: var(--text-mute);
}
.cmd-state .track span.on { border-color: var(--cyan); color: var(--cyan); background: var(--cyan-soft); }
.cmd-state .track span.on.err { border-color: var(--red); color: var(--red); background: var(--red-soft); }

@media (max-width: 1500px) {
  .kpi-strip { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .kpi:nth-child(3) { border-right: 0; }
  .kpi:nth-child(-n+3) { border-bottom: 1px solid var(--line-soft); }
}
@media (max-width: 1380px) {
  .mon-body { grid-template-columns: 220px minmax(0, 1fr); }
  .mon-side.right { display: none; }
}
</style>
