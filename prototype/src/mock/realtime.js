// 实时通道模拟（对齐 api-contract.md 第 6 章：topics / 降级 / 断线续传）
// 说明：原型不依赖真实 WebSocket，用定时器模拟 2Hz 位置、任务状态与告警事件。
import { reactive } from 'vue'
import { dataset, vehiclesById, tasksById, iso, nowIso, uid, CLIENT_IDS, ALARM_RULES } from './data'
import { getGraph } from './maps'

export const rt = reactive({
  mode: 'ws',            // ws | polling | offline
  reason: '',
  latencyMs: 38,
  msgPerSec: 0,
  eventSeq: 0,
  revision: 0,
  lastEventId: '01HG7Z9K3T2Q4W8N5R',
  pollIntervalMs: 3000,
  dropped: 0,
  catchup: 0,
  reconnecting: false,
  selectedTopics: ['vehicle.position', 'vehicle.status', 'task.status', 'resource.state', 'elevator.state', 'alarm']
})

rt.onToast = null
const adjacencyCache = new Map()

function adjacency (mapId) {
  if (adjacencyCache.has(mapId)) return adjacencyCache.get(mapId)
  const graph = getGraph(mapId)
  const map = new Map()
  graph.stations.forEach(s => map.set(s.stationId, []))
  graph.edges.forEach(e => {
    if (map.has(e.fromStation)) map.get(e.fromStation).push({ edge: e, to: e.toStation })
    if (e.direction === 'bidirectional' && map.has(e.toStation)) map.get(e.toStation).push({ edge: e, to: e.fromStation })
  })
  adjacencyCache.set(mapId, map)
  return map
}

function edgeLength (graph, edge) {
  return edge.lengthM || 10
}

let lastTs = Date.now()
function moveVehicles (dtSec) {
  let moving = 0
  dataset.vehicles.forEach(v => {
    if (!['work', 'transition'].includes(v.status)) return
    if (v.status === 'transition' && v._t % 1 > 0.5) return
    const graph = getGraph(v.mapId)
    const edge = graph.edges.find(e => e.edgeId === v._edgeId)
    if (!edge) return
    const speed = 1.6 * (v.status === 'transition' ? 0.5 : 1)
    const step = (speed * dtSec * 1.6) / edgeLength(graph, edge)
    v._t += step * v._dir
    if (v._t > 1 || v._t < 0) {
      const adj = adjacency(v.mapId)
      const atStation = v._dir > 0 ? edge.toStation : edge.fromStation
      const options = (adj.get(atStation) || []).filter(o => o.edge.edgeId !== edge.edgeId)
      if (options.length) {
        const next = options[Math.floor(Math.random() * options.length)]
        v._edgeId = next.edge.edgeId
        v._dir = next.edge.fromStation === atStation ? 1 : -1
        v._t = next.edge.fromStation === atStation ? 0.02 : 0.98
      } else {
        v._t = Math.min(0.99, Math.max(0.01, v._t))
        v._dir *= -1
      }
    }
    const a = graph.stations.find(s => s.stationId === edge.fromStation)
    const b = graph.stations.find(s => s.stationId === edge.toStation)
    if (!a || !b) return
    v.position.x = +(a.x + (b.x - a.x) * v._t).toFixed(2)
    v.position.y = +(a.y + (b.y - a.y) * v._t).toFixed(2)
    v.position.yaw = +(Math.atan2(b.y - a.y, b.x - a.x)).toFixed(3)
    v.position.floorId = a.floorId
    v.position.at = nowIso()
    v._yaw = v.position.yaw
    v.updatedAt = v.position.at
    moving++
  })
  rt.msgPerSec = moving * 2 + 24
  if (moving) rt.eventSeq += moving
}

let taskTimer = null
function advanceTask () {
  const active = dataset.tasks.filter(t => ['wait', 'dispatch', 'load', 'unload'].includes(t.status) && t.mapId === 'm1')
  if (!active.length) return
  const t = active[Math.floor(Math.random() * active.length)]
  const next = { wait: 'dispatch', dispatch: 'load', load: 'unload', unload: 'finished' }[t.status]
  if (!next) return
  if (t.status === 'wait' && (t.priority === 'none' || t.waitReason?.includes('无满足'))) return
  const from = t.status
  t.status = next
  t.statusSeq += 1
  t.version += 1
  const source = ['dispatch'].includes(next) ? 'system' : 'vehicle'
  const at = nowIso()
  t.timeline.push({
    seq: t.statusSeq, from, to: next, source,
    operator: next === 'dispatch' ? 'dispatch-default/v1' : (t.vehicleCode || 'AGV-018'),
    at, reason: null
  })
  if (next === 'dispatch') {
    t.dispatchedAt = at
    const idle = dataset.vehicles.find(v => v.mapId === 'm1' && v.status === 'idle')
    if (idle) { idle.status = 'work'; idle.taskId = t.id; t.vehicleId = idle.id; t.vehicleCode = idle.code; t.waitReason = null }
  }
  if (next === 'finished') {
    t.finishedAt = at
    const v = t.vehicleId ? vehiclesById.get(t.vehicleId) : null
    if (v) { v.status = 'idle'; v.taskId = null }
  }
  rt.revision++
}

let alarmTimer = null
function raiseDemoAlarm () {
  const pool = [
    { level: 'critical', objectType: 'elevator', title: '电梯 E1 门锁异常', detail: '门开阶段 15s 未确认，跨层任务已挂起', ruleId: 'rule-007' },
    { level: 'error', objectType: 'vehicle', title: '车辆定位丢失', detail: '连续 5 帧无反光板匹配，已切换过渡态', ruleId: 'rule-001' },
    { level: 'warn', objectType: 'charger', title: '充电桩通信超时', detail: '充电桩 CH-4 心跳 8s 未达', ruleId: 'rule-002' }
  ]
  const tpl = pool[Math.floor(Math.random() * pool.length)]
  const v = dataset.vehicles[Math.floor(Math.random() * dataset.vehicles.length)]
  const at = nowIso()
  const alarm = {
    id: uid('alm-'), ruleId: tpl.ruleId, level: tpl.level, objectType: tpl.objectType,
    objectId: tpl.objectType === 'vehicle' ? v.code : `${tpl.objectType.toUpperCase()}-09`,
    objectLabel: tpl.objectType === 'vehicle' ? `车辆 ${v.code}` : tpl.title,
    taskId: null, title: tpl.title, detail: tpl.detail, status: 'active',
    firstAt: at, lastAt: at, count: 1, ackedBy: null, ackedAt: null,
    closedBy: null, closedAt: null, closeReason: null, mapId: 'm1',
    logs: [{ action: 'raise', operator: 'system', at }, { action: 'notify', operator: 'system', at, detail: { channel: 'webhook-ops', state: 'sent' } }],
    notify: [{ channel: 'webhook-ops', type: 'webhook', state: 'sent', attempts: 1, lastError: null, sentAt: at }]
  }
  dataset.alarms.unshift(alarm)
  rt.revision++
  if (rt.onToast) {
    rt.onToast({
      kind: tpl.level === 'critical' ? 'err' : 'warn',
      title: `新告警 · ${tpl.title}`,
      message: tpl.detail,
      meta: `${tpl.level.toUpperCase()} · ${alarm.objectId} · ${at}`
    })
  }
}

let tickTimer = null
let started = false

export function startRealtime () {
  if (started) return
  started = true
  tickTimer = setInterval(() => {
    const now = Date.now()
    const dt = Math.min(2, (now - lastTs) / 1000)
    lastTs = now
    if (rt.mode === 'offline') {
      rt.dropped += Math.round(rt.msgPerSec * dt)
      return
    }
    rt.eventSeq += 1
    rt.lastEventId = uid('')
    moveVehicles(dt)
    rt.latencyMs = rd(rt.mode === 'polling' ? 120 : 26, rt.mode === 'polling' ? 260 : 64)
    if (rt.mode === 'polling') rt.revision++
  }, 500)

  taskTimer = setInterval(() => {
    if (rt.mode === 'offline') return
    advanceTask()
  }, 2600)

  alarmTimer = setInterval(() => {
    if (rt.mode === 'offline') return
    if (Math.random() > 0.55) raiseDemoAlarm()
  }, 22000)
}

export function stopRealtime () {
  clearInterval(tickTimer); clearInterval(taskTimer); clearInterval(alarmTimer)
  started = false
}

function rd (a, b) { return Math.round(a + Math.random() * (b - a)) }

export function setMode (mode, reason = '') {
  const prev = rt.mode
  rt.mode = mode
  rt.reason = reason
  if (mode === 'polling') {
    rt.onToast?.({ kind: 'warn', title: '实时通道降级', message: 'WebSocket 不可用，已切换为 3s 轮询（GET /api/v1/realtime/snapshot?since=）', meta: `lastEventId=${rt.lastEventId}` })
  }
  if (mode === 'ws' && prev !== 'ws') {
    rt.reconnecting = false
    rt.catchup = rt.dropped
    rt.onToast?.({ kind: 'ok', title: '实时通道已恢复', message: `已从 lastEventId 续传，追平 ${rt.dropped} 条增量事件`, meta: `mode=ws · ${nowIso()}` })
    rt.dropped = 0
  }
  if (mode === 'offline') {
    rt.onToast?.({ kind: 'err', title: '实时通道断开', message: '页面已停止接收增量，正在自动重连（≤5s 追平）', meta: 'close code 4500' })
    setTimeout(() => {
      if (rt.mode === 'offline') {
        rt.reconnecting = true
        setMode('ws')
      }
    }, 4500)
  }
}

export function simulateDrop () {
  if (rt.mode === 'offline') return
  const wasPolling = rt.mode === 'polling'
  rt.previousMode = wasPolling ? 'polling' : 'ws'
  setMode('offline')
}

export function reconnect () {
  const target = rt.previousMode || 'ws'
  setMode(target === 'ws' ? 'ws' : 'polling')
}

// 供页面首次挂载时构造一次历史事件流
export function recentEvents (n = 6) {
  const out = []
  const activeTasks = dataset.tasks.filter(t => t.status !== 'wait').slice(0, n)
  activeTasks.forEach((t, i) => {
    out.push({
      id: uid(''),
      topic: 'task.status',
      at: iso(Date.now() - i * 4200),
      text: `${t.vehicleCode || 'AGV'} · ${t.extTaskId} → ${t.status}`,
      level: t.status === 'failed' ? 'error' : 'info'
    })
  })
  out.push({ id: uid(''), topic: 'map.published', at: iso(Date.now() - 6 * 60_000), text: 'WH-MAIN v7 发布，受影响车辆 12 台', level: 'info' })
  out.push({ id: uid(''), topic: 'alarm', at: iso(Date.now() - 9 * 60_000), text: '电梯 E2 通信中断 · critical', level: 'critical' })
  return out
}
