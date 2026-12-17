// 真实实时通道：WS /ws/v1（ticket）+ 快照/增量；断线自动降级轮询并按 lastEventId 续传。
// 同时兼容契约 6.x 的 {topic,data,ts} 与当前 BFF 的 {type,payload,occurredAt} 两种事件信封。
import { reactive } from 'vue'
import { request, wsTicket } from './http'
import { api } from './api'
import { dataset, vehiclesById, tasksById, mergeVehicles, mergeTasks, mergeAlarms, mergeResources, mergeElevators, refreshMap, nowIso } from './data'
import { getGraph, loadGraph, MAPS } from './maps'

export const rt = reactive({
  mode: 'ws',
  reason: '',
  latencyMs: 0,
  msgPerSec: 0,
  eventSeq: 0,
  revision: 0,
  lastEventId: '',
  connectionId: '',
  heartbeatSec: 25,
  pollIntervalMs: 3000,
  dropped: 0,
  catchup: 0,
  catchupMode: '',
  reconnecting: false,
  commands: {},
  feed: [],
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
let pingTimer = null
let eventsThisSecond = 0
let lastSnapshotAt = 0
let offlineSince = 0
let reconnectAttempts = 0
let eventQueue = []
let flushTimer = null
let expectedClose = false

const seen = new Map()
const SEEN_MAX = 4000

function seenBefore (id) {
  if (!id) return false
  if (seen.has(id)) return true
  seen.set(id, Date.now())
  if (seen.size > SEEN_MAX) seen.delete(seen.keys().next().value)
  return false
}

function wsURL (ticket) {
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  return `${proto}://${location.host}/ws/v1?ticket=${encodeURIComponent(ticket)}`
}

function send (payload) {
  if (socket && socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify(payload))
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
  clearInterval(pingTimer)
  clearTimeout(reconnectTimer)
  if (socket) { try { socket.close() } catch { /* noop */ } socket = null }
}

export function subscribe (mapId) {
  if (!mapId) return
  if (mapId === currentMapId) { void loadGraph(mapId); return }
  const prev = currentMapId
  currentMapId = mapId
  if (prev) send({ type: 'unsubscribe', action: 'unsubscribe', mapId: prev, mapIds: [prev] })
  void loadGraph(mapId)
  void refreshMap(mapId)
  send({
    type: 'subscribe',
    action: 'subscribe',
    mapId,
    mapIds: [mapId],
    topics: rt.selectedTopics,
    lastEventId: rt.lastEventId
  })
}

async function connect () {
  if (stopped) return
  if (socket && (socket.readyState === WebSocket.OPEN || socket.readyState === WebSocket.CONNECTING)) return
  clearTimeout(reconnectTimer)
  try {
    const ticket = await wsTicket()
    socket = new WebSocket(wsURL(ticket.ticket))
    socket.onopen = async () => {
      rt.reconnecting = false
      reconnectAttempts = 0
      startPing()
      const prev = rt.mode
      const hadCursor = !!rt.lastEventId
      // 先按 lastEventId 续传，再订阅，避免“快照后又被旧增量回退”的位置抖动。
      if (hadCursor) await catchUp()
      send({ type: 'subscribe', action: 'subscribe', mapId: currentMapId, mapIds: [currentMapId], topics: rt.selectedTopics, lastEventId: rt.lastEventId })
      // 契约 6.2/6.4：resume 帧；当前 BFF 忽略未知 type，不影响订阅。
      if (rt.lastEventId) send({ type: 'resume', mapId: currentMapId, lastEventId: rt.lastEventId, topics: rt.selectedTopics })
      setModeSilent('ws')
      if (prev !== 'ws') {
        let message
        if (!hadCursor) message = '无可用续传游标，已通过订阅全量快照对齐'
        else if (rt.catchup > 0) message = `已从 lastEventId 续传，追平 ${rt.catchup} 条增量事件`
        else if (rt.catchupMode === 'snapshot') message = '增量游标不可用，已改用全量快照对齐（追平 0 条增量）'
        else message = '游标有效，无缺失增量（0 条）'
        rt.onToast?.({
          kind: 'ok',
          title: '实时通道已恢复',
          message,
          meta: `mode=ws · ${hadCursor ? `lastEventId=${String(rt.lastEventId).slice(0, 12)}…` : 'cursor=none'}`
        })
      }
    }
    socket.onmessage = ev => {
      let msg
      try { msg = JSON.parse(ev.data) } catch { return }
      handleMessage(msg)
    }
    socket.onerror = () => { /* close 会触发降级 */ }
    socket.onclose = ev => {
      stopPing()
      socket = null
      if (expectedClose) { expectedClose = false; return }
      if (stopped || rt.mode === 'offline') return
      setMode('polling', closeReason(ev.code))
    }
  } catch (err) {
    console.warn('[rcs] 建立实时通道失败', err)
    if (!stopped) setMode('polling', 'ws_unavailable')
  }
}

function closeReason (code) {
  return { 4401: 'auth_failed', 4403: 'forbidden', 4408: 'ticket_expired', 4429: 'rate_limited', 4500: 'server_error' }[code] || 'ws_unavailable'
}

function handleMessage (msg) {
  if (!msg) return
  switch (msg.type) {
    case 'hello':
      rt.connectionId = msg.connectionId || ''
      rt.heartbeatSec = Number(msg.heartbeatSec) || 25
      startPing()
      setModeSilent('ws')
      break
    case 'snapshot':
      applySnapshot(msg.data || msg, { replace: true })
      if (msg.snapshotEventId) rt.lastEventId = msg.snapshotEventId
      break
    case 'event':
      if (msg.event) enqueue(msg.event)
      else if (msg.topic) enqueue(msg)
      break
    case 'batch':
      (msg.events || []).forEach(enqueue)
      break
    case 'degraded':
      setMode('polling', msg.reason || 'ws_unavailable', Number(msg.pollIntervalMs) || rt.pollIntervalMs, false)
      break
    case 'error':
      rt.onToast?.({ kind: 'err', title: '实时通道错误', message: msg.message || msg.code, meta: msg.code })
      break
    case 'pong':
      if (msg.serverTime) rt.latencyMs = Math.max(0, Date.now() - new Date(msg.serverTime).getTime())
      break
    default:
      if (msg.topic) applyEvent(msg)
  }
}

// 50～100ms 合并窗口：500 车 2Hz 位置流下避免每条消息触发一次 Vue 重渲染。
function enqueue (raw) {
  if (!raw) return
  eventQueue.push(raw)
  if (eventQueue.length > 5000) eventQueue = eventQueue.slice(-2000)
  if (!flushTimer) flushTimer = setTimeout(flushEvents, 100)
}

function flushEvents () {
  flushTimer = null
  const q = eventQueue
  eventQueue = []
  let changed = false
  q.forEach(e => { if (applyEvent(e)) changed = true })
  if (changed) rt.revision++
}

function applySnapshot (snap, { replace = true } = {}) {
  if (!snap) return
  if (snap.mapId && snap.mapId !== currentMapId) return
  const mid = snap.mapId || currentMapId
  if (replace && mid) {
    // 契约 6.4：游标早于 Stream 起点时整体替换，避免残留已消失对象。
    if (Array.isArray(snap.vehicles)) {
      const ids = new Set(snap.vehicles.map(v => v.id))
      dataset.vehicles = dataset.vehicles.filter(v => v.mapId !== mid || ids.has(v.id))
    }
    if (Array.isArray(snap.tasks)) {
      const ids = new Set(snap.tasks.map(t => t.id))
      dataset.tasks = dataset.tasks.filter(t => t.mapId !== mid || ids.has(t.id))
    }
    if (Array.isArray(snap.alarms)) {
      const ids = new Set(snap.alarms.map(a => a.id))
      dataset.alarms = dataset.alarms.filter(a => a.mapId !== mid || ids.has(a.id))
    }
    if (Array.isArray(snap.resources)) dataset.resources = snap.resources
    if (Array.isArray(snap.elevators)) dataset.elevators = snap.elevators
  }
  if (Array.isArray(snap.vehicles)) mergeVehicles(snap.vehicles)
  if (Array.isArray(snap.tasks)) mergeTasks(snap.tasks)
  if (Array.isArray(snap.alarms)) mergeAlarms(snap.alarms)
  if (Array.isArray(snap.resources)) mergeResources(snap.resources)
  if (Array.isArray(snap.elevators)) {
    mergeElevators(snap.elevators)
    const g = getGraph(snap.mapId || currentMapId)
    snap.elevators.forEach(e => {
      const cur = (g.elevators || []).find(x => x.id === e.id)
      if (cur) Object.assign(cur, e)
    })
  }
  if (snap.overview) dataset.overview = snap.overview
  lastSnapshotAt = Date.now()
  rt.revision++
}

function normalizeEvent (raw) {
  if (!raw) return null
  const topic = raw.topic || raw.type
  if (!topic || topic === 'event' || topic === 'batch') return null
  return {
    eventId: raw.eventId || '',
    topic,
    mapId: raw.mapId || '',
    ts: raw.ts || raw.occurredAt || raw.opTime || nowIso(),
    data: raw.data || raw.payload || {}
  }
}

function applyEvent (raw, { silent = false } = {}) {
  const ev = normalizeEvent(raw)
  if (!ev) return false
  if (ev.mapId && currentMapId && ev.mapId !== currentMapId) return false
  if (seenBefore(ev.eventId)) return false
  if (ev.eventId) rt.lastEventId = ev.eventId
  rt.eventSeq += 1
  eventsThisSecond += 1
  const p = ev.data
  switch (ev.topic) {
    case 'vehicle.telemetry':
    case 'vehicle.position': {
      const v = vehiclesById.get(p.vehicleId) || dataset.vehicles.find(x => x.code === p.vehicleCode)
      if (v) {
        // 原地更新，避免 2Hz×500 车产生大量新对象引发 GC 掉帧。
        if (p.position) Object.assign(v.position, p.position)
        else if (typeof p.x === 'number') {
          v.position.x = p.x
          v.position.y = p.y
          v.position.yaw = p.yaw
          if (p.floorId != null) v.position.floorId = p.floorId
          if (p.areaId) v.position.areaId = p.areaId
        }
        if (typeof p.battery === 'number') v.battery = p.battery
        if (p.status) v.status = p.status
        v.updatedAt = ev.ts
      }
      break
    }
    case 'vehicle.status': {
      const v = vehiclesById.get(p.vehicleId) || dataset.vehicles.find(x => x.code === p.vehicleCode)
      if (v) {
        if (p.status) v.status = p.status
        if (typeof p.battery === 'number') v.battery = p.battery
        if (p.taskId !== undefined) v.taskId = p.taskId || null
        v.updatedAt = ev.ts
      }
      break
    }
    case 'vehicle.command':
    case 'vehicle.control': {
      if (p.commandId) {
        rt.commands[p.commandId] = { vehicleId: p.vehicleId, vehicleCode: p.vehicleCode, state: p.state || 'issued', error: p.error || '', command: p.command || '', at: ev.ts }
      }
      break
    }
    case 'task.status':
    case 'task.stage_changed':
    case 'task.terminal':
    case 'task.priority_changed': {
      const t = tasksById.get(p.taskId)
      if (t) {
        const next = p.status || p.to
        if (next) t.status = next
        if (p.priority) t.priority = p.priority
        if (p.seq) t.statusSeq = p.seq
        if (p.vehicleId) t.vehicleId = p.vehicleId
        if (p.station) t.currentStation = p.station
        if (p.layer) t.currentLayer = p.layer
        t.version = (t.version || 0) + 1
      } else if (p.taskId) {
        void api.getTask(p.taskId).catch(() => {})
      }
      break
    }
    case 'area.state': {
      const g = getGraph(ev.mapId || currentMapId)
      const area = (g.areas || []).find(a => a.areaId === p.areaId)
      if (area) {
        area.state = p.state
        area.stateReason = p.reason || ''
        area.stateChangedBy = p.by || p.operator || ''
        area.stateChangedAt = ev.ts
        if (typeof p.vehiclesInArea === 'number') area.vehiclesInArea = p.vehiclesInArea
      }
      break
    }
    case 'elevator.state': {
      const g = getGraph(ev.mapId || currentMapId)
      const el = (g.elevators || []).find(e => e.id === p.elevatorId || e.code === p.elevatorCode)
      if (el) {
        if (p.state) el.state = p.state
        if (p.doorState) el.doorState = p.doorState
        if (p.direction) el.direction = p.direction
        if (p.commState) el.commState = p.commState
        if (typeof p.currentFloor === 'number') el.currentFloor = p.currentFloor
        if (p.phase) el.phase = p.phase
      }
      const de = dataset.elevators.find(e => e.id === p.elevatorId || e.code === p.elevatorCode)
      if (de) Object.assign(de, p)
      break
    }
    case 'resource.state': {
      const r = dataset.resources.find(x => x.id === p.resourceId || x.id === p.id)
      if (r) Object.assign(r, p, { id: r.id })
      break
    }
    case 'alarm': {
      if (p.alarmId) {
        void api.getAlarm(p.alarmId).then(res => {
          const alarm = res.data
          if (alarm && alarm.status === 'active' && rt.onToast) {
            rt.onToast({
              kind: alarm.level === 'critical' ? 'err' : 'warn',
              title: `新告警 · ${alarm.title}`,
              message: alarm.detail || '',
              meta: `${String(alarm.level).toUpperCase()} · ${alarm.objectId} · ${alarm.lastAt}`
            })
          }
        }).catch(() => {})
      }
      break
    }
    case 'map.published': {
      void loadGraph(ev.mapId || currentMapId)
      if (!silent) {
        rt.onToast?.({
          kind: 'ok',
          title: `地图已发布 v${p.versionNo}`,
          message: `受影响车辆 ${p.affectedVehicles ?? 0} 台 · 任务 ${p.affectedTasks ?? 0} 条`,
          meta: 'map.published'
        })
      }
      break
    }
    default:
      break
  }
  if (!silent) pushFeed(ev)
  return true
}

function pushFeed (ev) {
  const p = ev.data
  let text = ''
  switch (ev.topic) {
    case 'vehicle.position':
    case 'vehicle.telemetry':
      text = `${p.vehicleCode || p.vehicleId} · (${Number(p.x ?? p.position?.x ?? 0).toFixed(1)}, ${Number(p.y ?? p.position?.y ?? 0).toFixed(1)}) · ${p.floorId ?? p.position?.floorId ?? '—'}F · ${p.status || ''}`
      break
    case 'vehicle.status':
      text = `${p.vehicleCode || p.vehicleId} · status=${p.status}`
      break
    case 'vehicle.command':
    case 'vehicle.control':
      text = `${p.vehicleCode || p.vehicleId || ''} · ${p.command || ''} → ${p.state || 'issued'}`
      break
    case 'task.status':
    case 'task.stage_changed':
    case 'task.terminal':
    case 'task.priority_changed':
      text = `task ${String(p.taskId || '').slice(0, 8)}… · ${p.from || ''}${p.from ? '→' : ''}${p.to || p.status || ''}${p.priority ? ' · ' + p.priority : ''}`
      break
    case 'area.state':
      text = `area ${p.areaId} → ${p.state}`
      break
    case 'elevator.state':
      text = `${p.elevatorCode || p.elevatorId} · phase=${p.phase || '—'} · door=${p.doorState || '—'}`
      break
    case 'resource.state':
      text = `${p.type || 'resource'} ${p.code || p.resourceId || p.id} → ${p.state}`
      break
    case 'alarm':
      text = `${p.level} · ${p.title || p.alarmId}`
      break
    case 'map.published':
      text = `map ${p.mapId || ''} 发布 v${p.versionNo}`
      break
    default:
      text = JSON.stringify(p).slice(0, 120)
  }
  rt.feed.unshift({
    id: ev.eventId || `f-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
    topic: ev.topic,
    at: ev.ts,
    text,
    level: p.level === 'critical' ? 'critical' : p.level === 'error' ? 'error' : ev.topic === 'alarm' ? 'warn' : 'info'
  })
  if (rt.feed.length > 60) rt.feed.length = 60
}

// 重连续传：当前 BFF 不支持 subscribe.lastEventId，改用 REST 增量补齐（契约 6.4）。
async function catchUp () {
  if (!currentMapId || !rt.lastEventId) return 0
  let since = rt.lastEventId
  let applied = 0
  let ok = true
  for (let page = 0; page < 5; page++) {
    let res
    try {
      res = await request('/realtime/snapshot', { query: { mapId: currentMapId, since, limit: 200 } })
    } catch {
      ok = false
      break
    }
    const events = res.data?.events || []
    events.forEach(e => { if (applyEvent(e, { silent: true })) applied++ })
    if (!res.data?.hasMore || !events.length) break
    since = events[events.length - 1].eventId || since
  }
  rt.catchup = applied
  rt.catchupMode = ok ? 'incremental' : 'snapshot'
  if (applied) rt.revision++
  return applied
}

export function setMode (mode, reason = '', pollInterval, autoReconnect = true) {
  const prev = rt.mode
  if (pollInterval) rt.pollIntervalMs = Math.max(3000, Number(pollInterval) || 3000)
  rt.mode = mode
  rt.reason = reason
  if (mode === 'polling') {
    if (socket) { expectedClose = true; try { socket.close() } catch { /* noop */ } socket = null }
    stopPing()
    offlineSince = offlineSince || Date.now()
    startPolling()
    if (autoReconnect) scheduleReconnect()
    if (prev !== 'polling') {
      rt.onToast?.({
        kind: 'warn',
        title: '实时通道降级',
        message: `WebSocket 不可用（${reason || 'ws_unavailable'}），已切换为 ${rt.pollIntervalMs / 1000}s 轮询（GET /realtime/snapshot?since=）`,
        meta: `lastEventId=${rt.lastEventId.slice(0, 12)}…`
      })
    }
  }
  if (mode === 'ws') {
    if (prev !== 'ws') {
      stopPolling()
      rt.reconnecting = false
      rt.dropped = 0
    }
    void connect()
  }
  if (mode === 'offline') {
    if (socket) { try { socket.close() } catch { /* noop */ } socket = null }
    stopPolling()
    stopPing()
    offlineSince = Date.now()
    rt.catchup = 0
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

function scheduleReconnect () {
  clearTimeout(reconnectTimer)
  if (stopped) return
  reconnectAttempts++
  if (reconnectAttempts > 20) return
  const delay = Math.min(15000, 2000 * Math.min(reconnectAttempts, 5))
  reconnectTimer = setTimeout(() => {
    if (stopped || rt.mode === 'ws') return
    void connect()
  }, delay)
}

function startPolling () {
  stopPolling()
  pollTimer = setInterval(pollOnce, Math.max(3000, rt.pollIntervalMs))
  void pollOnce()
}

function stopPolling () {
  clearInterval(pollTimer)
  pollTimer = null
}

function startPing () {
  stopPing()
  pingTimer = setInterval(() => send({ type: 'ping', action: 'ping' }), Math.max(5000, (rt.heartbeatSec || 25) * 1000))
}

function stopPing () {
  clearInterval(pingTimer)
  pingTimer = null
}

async function pollOnce () {
  if (rt.mode !== 'polling' || !currentMapId) return
  const t0 = performance.now()
  try {
    if (!rt.lastEventId || Date.now() - lastSnapshotAt > 30000) {
      const snap = await request('/realtime/snapshot', { query: { mapId: currentMapId } })
      applySnapshot(snap.data, { replace: true })
      lastSnapshotAt = Date.now()
    } else {
      try {
        const res = await request('/realtime/snapshot', { query: { mapId: currentMapId, since: rt.lastEventId, limit: 200 } })
        ;(res.data?.events || []).forEach(e => applyEvent(e))
      } catch (err) {
        // 增量游标不可用（如 Stream 被裁剪）时退回全量快照，保证降级模式仍可用。
        console.warn('[rcs] 增量轮询失败，回退全量快照', err)
        rt.lastEventId = ''
        const snap = await request('/realtime/snapshot', { query: { mapId: currentMapId } })
        applySnapshot(snap.data, { replace: true })
        lastSnapshotAt = Date.now()
      }
    }
    rt.latencyMs = Math.round(performance.now() - t0)
    rt.revision++
  } catch (err) {
    console.warn('[rcs] 轮询失败', err)
  }
}

export function setPollInterval (ms) {
  rt.pollIntervalMs = Math.max(3000, Number(ms) || 3000)
  if (rt.mode === 'polling') startPolling()
}

export function simulateDrop () {
  if (rt.mode === 'offline') return
  rt.previousMode = rt.mode
  setMode('offline')
  rt.dropped += 12
}

export function reconnect () {
  setMode('ws')
}

export function recentEvents (n = 8) {
  return rt.feed.slice(0, n)
}
