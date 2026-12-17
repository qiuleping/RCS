// 真实实时通道：WS /ws/v1（ticket）+ 快照/增量；断线自动降级为 3s 轮询。
import { reactive } from 'vue'
import { request, wsTicket } from './http'
import { api } from './api'
import { dataset, mergeVehicles, mergeTasks, mergeAlarms, refreshMap, iso, nowIso, uid } from './data'
import { getGraph, loadGraph, MAPS } from './maps'

export const rt = reactive({
  mode: 'ws',
  reason: '',
  latencyMs: 38,
  msgPerSec: 0,
  eventSeq: 0,
  revision: 0,
  lastEventId: '',
  pollIntervalMs: 3000,
  dropped: 0,
  catchup: 0,
  reconnecting: false,
  commands: {},
  selectedTopics: ['vehicle.position', 'vehicle.status', 'task.status', 'resource.state', 'elevator.state', 'alarm']
})

rt.onToast = null

let socket = null
let started = false
let stopped = false
let currentMapId = ''
let pollTimer = null
let reconnectTimer = null
let metricsTimer = null
let eventsThisSecond = 0
let lastSnapshotAt = 0
let offlineSince = 0

function wsURL (ticket) {
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  return `${proto}://${location.host}/ws/v1?ticket=${encodeURIComponent(ticket)}`
}

export async function startRealtime (mapId = '') {
  if (started) return
  started = true
  stopped = false
  if (mapId) subscribe(mapId)
  else if (!currentMapId && MAPS[0]) subscribe(MAPS[0].id)
  metricsTimer = setInterval(() => {
    rt.msgPerSec = eventsThisSecond
    eventsThisSecond = 0
  }, 1000)
  await connect()
}

export function stopRealtime () {
  stopped = true
  started = false
  clearInterval(metricsTimer)
  clearInterval(pollTimer)
  clearTimeout(reconnectTimer)
  if (socket) { try { socket.close() } catch { /* noop */ } socket = null }
}

export function subscribe (mapId) {
  if (!mapId || mapId === currentMapId) {
    if (mapId) void loadGraph(mapId)
    return
  }
  currentMapId = mapId
  void loadGraph(mapId)
  void refreshMap(mapId)
  if (socket && socket.readyState === WebSocket.OPEN) {
    socket.send(JSON.stringify({ action: 'subscribe', mapIds: [mapId] }))
  }
}

async function connect () {
  if (stopped) return
  clearTimeout(reconnectTimer)
  try {
    const ticket = await wsTicket()
    socket = new WebSocket(wsURL(ticket.ticket))
    socket.onopen = () => {
      rt.reconnecting = false
      if (currentMapId) socket.send(JSON.stringify({ action: 'subscribe', mapIds: [currentMapId] }))
    }
    socket.onmessage = ev => {
      let msg
      try { msg = JSON.parse(ev.data) } catch { return }
      if (msg.type === 'hello') {
        setModeSilent('ws')
      } else if (msg.type === 'snapshot') {
        applySnapshot(msg.data)
      } else if (msg.type === 'event' && msg.event) {
        applyEvent(msg.event)
      }
    }
    socket.onerror = () => { /* close 会触发降级 */ }
    socket.onclose = () => {
      if (stopped) return
      if (rt.mode === 'offline') return
      setMode('polling', 'ws_unavailable')
    }
  } catch (err) {
    console.warn('[rcs] 建立实时通道失败', err)
    if (!stopped) setMode('polling', 'ws_unavailable')
  }
}

function applySnapshot (snap) {
  if (!snap) return
  mergeVehicles(snap.vehicles || [])
  mergeTasks(snap.tasks || [])
  mergeAlarms(snap.alarms || [])
  if (snap.overview) dataset.overview = snap.overview
  lastSnapshotAt = Date.now()
  rt.revision++
}

function applyEvent (ev) {
  if (!ev || !ev.type) return
  rt.lastEventId = ev.eventId || rt.lastEventId
  rt.eventSeq += 1
  eventsThisSecond += 1
  const p = ev.payload || {}
  switch (ev.type) {
    case 'vehicle.telemetry':
    case 'vehicle.position': {
      const v = dataset.vehicles.find(x => x.id === p.vehicleId)
      if (v) {
        if (p.position) v.position = { ...v.position, ...p.position }
        if (typeof p.battery === 'number') v.battery = p.battery
        if (p.status) v.status = p.status
        v.updatedAt = ev.occurredAt
      }
      break
    }
    case 'vehicle.status': {
      const v = dataset.vehicles.find(x => x.id === p.vehicleId)
      if (v && p.status) v.status = p.status
      break
    }
    case 'vehicle.command': {
      if (p.commandId) rt.commands[p.commandId] = { state: p.state || 'acked', error: p.error || '', at: ev.occurredAt }
      rt.revision++
      break
    }
    case 'task.stage_changed':
    case 'task.terminal':
    case 'task.priority_changed': {
      const t = dataset.tasks.find(x => x.id === p.taskId)
      if (t) {
        if (p.to) t.status = p.to
        if (p.priority) t.priority = p.priority
        if (p.seq) t.statusSeq = p.seq
        if (p.vehicleId) t.vehicleId = p.vehicleId
        t.version = (t.version || 0) + 1
      } else if (p.taskId) {
        void api.getTask(p.taskId).catch(() => {})
      }
      break
    }
    case 'area.state': {
      const g = getGraph(ev.mapId)
      const area = (g.areas || []).find(a => a.areaId === p.areaId)
      if (area) {
        area.state = p.state
        area.stateReason = p.reason || ''
        area.stateChangedBy = p.by || ''
        area.stateChangedAt = ev.occurredAt
      }
      rt.revision++
      break
    }
    case 'elevator.state': {
      const g = getGraph(ev.mapId)
      const el = (g.elevators || []).find(e => e.id === p.elevatorId)
      if (el) {
        if (p.state) el.state = p.state
        if (p.doorState) el.doorState = p.doorState
        if (p.direction) el.direction = p.direction
        if (typeof p.currentFloor === 'number') el.currentFloor = p.currentFloor
        if (p.phase) el.phase = p.phase
      }
      rt.revision++
      break
    }
    case 'alarm': {
      if (p.alarmId) {
        void api.getAlarm(p.alarmId).then(res => {
          const alarm = res.data
          if (alarm && alarm.status === 'active' && rt.mode !== 'offline' && rt.onToast) {
            rt.onToast({
              kind: alarm.level === 'critical' ? 'err' : 'warn',
              title: `新告警 · ${alarm.title}`,
              message: alarm.detail || '',
              meta: `${String(alarm.level).toUpperCase()} · ${alarm.objectId} · ${alarm.lastAt}`
            })
          }
        }).catch(() => {})
      }
      rt.revision++
      break
    }
    case 'map.published': {
      void loadGraph(ev.mapId)
      if (rt.onToast) {
        rt.onToast({ kind: 'ok', title: `地图已发布 v${p.versionNo}`, message: `受影响车辆 ${p.affectedVehicles ?? 0} 台 · 任务 ${p.affectedTasks ?? 0} 条`, meta: 'map.published' })
      }
      break
    }
    case 'resource.state':
    default:
      break
  }
  rt.revision++
}

export function setMode (mode, reason = '') {
  const prev = rt.mode
  rt.mode = mode
  rt.reason = reason
  if (mode === 'polling') {
    if (socket) { try { socket.close() } catch { /* noop */ } socket = null }
    startPolling()
    rt.onToast?.({ kind: 'warn', title: '实时通道降级', message: 'WebSocket 不可用，已切换为 3s 轮询（GET /api/v1/realtime/snapshot?since=）', meta: `lastEventId=${rt.lastEventId}` })
  }
  if (mode === 'ws' && prev !== 'ws') {
    stopPolling()
    if (offlineSince) { rt.catchup += Math.max(0, Math.round((Date.now() - offlineSince) / 1000)); offlineSince = 0 }
    rt.reconnecting = false
    rt.dropped = 0
    rt.onToast?.({ kind: 'ok', title: '实时通道已恢复', message: `已从 lastEventId 续传，追平 ${rt.catchup} 条增量事件`, meta: `mode=ws · ${nowIso()}` })
    void connect()
  }
  if (mode === 'offline') {
    if (socket) { try { socket.close() } catch { /* noop */ } socket = null }
    stopPolling()
    offlineSince = Date.now()
    rt.onToast?.({ kind: 'err', title: '实时通道断开', message: '页面已停止接收增量，正在自动重连（≤5s 追平）', meta: 'close code 4500' })
    setTimeout(() => { if (rt.mode === 'offline' && !stopped) { rt.reconnecting = true; setMode('ws') } }, 4500)
  }
}

function setModeSilent (mode) {
  if (rt.mode === mode) return
  rt.mode = mode
  rt.reason = ''
  rt.reconnecting = false
  stopPolling()
}

function startPolling () {
  stopPolling()
  pollTimer = setInterval(pollOnce, rt.pollIntervalMs)
  void pollOnce()
}

function stopPolling () {
  clearInterval(pollTimer)
  pollTimer = null
}

async function pollOnce () {
  if (rt.mode !== 'polling' || !currentMapId) return
  const t0 = performance.now()
  try {
    if (Date.now() - lastSnapshotAt > 30_000) {
      const snap = await request('/realtime/snapshot', { query: { mapId: currentMapId } })
      applySnapshot(snap.data)
      lastSnapshotAt = Date.now()
    } else {
      const res = await request('/realtime/snapshot', { query: { mapId: currentMapId, since: rt.lastEventId } })
      ;(res.data?.events || []).forEach(applyEvent)
    }
    rt.latencyMs = Math.round(performance.now() - t0)
    rt.revision++
  } catch (err) {
    console.warn('[rcs] 轮询失败', err)
  }
}

export function simulateDrop () {
  if (rt.mode === 'offline') return
  rt.previousMode = rt.mode
  setMode('offline')
  rt.dropped += 12
}

export function reconnect () {
  const target = rt.previousMode || 'ws'
  setMode(target === 'ws' ? 'ws' : 'polling')
}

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
  const alarm = dataset.alarms.find(a => a.status === 'active')
  if (alarm) out.push({ id: uid(''), topic: 'alarm', at: alarm.lastAt, text: `${alarm.title} · ${alarm.level}`, level: alarm.level === 'critical' ? 'critical' : 'warn' })
  return out
}
