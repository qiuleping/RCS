// Mock BFF：统一响应信封 { code, message, traceId, data, page }
// 接口路径与 api-contract.md 第 4 章一致（原型以函数模拟）。
import {
  dataset, vehiclesById, tasksById, alarmsById, ALARM_RULES,
  tasksOf, vehiclesOf, alarmsOf, overview, iso, nowIso, uid, OPERATOR
} from './data'
import { MAPS, SCENES, ENUMS, CN, VEHICLE_TYPES, getGraph } from './maps'

const listeners = new Set()
export const auditLog = []
export const drafts = new Map()

export function onMutation (fn) { listeners.add(fn) }
function notify (entity, payload) { listeners.forEach(fn => fn(entity, payload)) }

export function traceId () { return uid('tr-') }

export function ok (data, page) {
  const res = { code: 'OK', message: '', traceId: traceId(), data }
  if (page) res.page = page
  return res
}
export function fail (code, message) {
  const res = { code, message, traceId: traceId(), data: null }
  const err = new Error(message)
  err.code = code
  err.traceId = res.traceId
  throw err
}
const wait = (ms) => new Promise(r => setTimeout(r, ms))
const clone = (v) => JSON.parse(JSON.stringify(v))

export function writeAudit (action, objectType, objectId, before, after, reason) {
  const row = {
    id: uid('aud-'), actor: OPERATOR, action, objectType, objectId,
    before, after, reason, sourceIp: '10.20.8.31', occurredAt: nowIso()
  }
  auditLog.unshift(row)
  return row
}

// 终态任务释放站点/路段/电梯/库位占用（EXT-003 判据 4）
function releaseResources (t, at) {
  ;(t.resources || []).forEach(r => { if (!r.to) r.to = at })
}

/* ---------------- 全局 ---------------- */
export const api = {
  async profile () {
    await wait(60)
    return ok({
      username: 'ops.wang', displayName: '王操作', roles: ['ops'],
      permissions: ['monitor.view', 'task.cancel', 'task.priority', 'task.manual_finish', 'map.edit', 'map.publish', 'alarm.ack', 'alarm.close', 'vehicle.control', 'area.lock'],
      areaIds: ['A1', 'A2', 'A3']
    })
  },

  async overview (mapId) {
    await wait(80)
    return ok(overview(mapId))
  },

  async dict () {
    return ok({
      enums: ENUMS, cn: CN, vehicleTypes: VEHICLE_TYPES, maps: MAPS, scenes: SCENES
    })
  },

  /* ---------------- 任务 ---------------- */
  async listTasks (q = {}) {
    await wait(120)
    const limit = Math.min(q.limit || 50, 200)
    let rows = tasksOf(q.mapId || 'm1')
    if (q.status?.length) rows = rows.filter(t => q.status.includes(t.status))
    if (q.priority?.length) rows = rows.filter(t => q.priority.includes(t.priority))
    if (q.clientId) rows = rows.filter(t => t.clientId === q.clientId)
    if (q.vehicleId) rows = rows.filter(t => t.vehicleId === q.vehicleId || t.vehicleCode === q.vehicleId)
    if (q.areaId) rows = rows.filter(t => (t.currentStation || '').startsWith(q.areaId))
    if (q.sceneId) rows = rows.filter(t => t.sceneId === q.sceneId)
    if (q.from) rows = rows.filter(t => t.createdAt >= q.from)
    if (q.to) rows = rows.filter(t => t.createdAt <= q.to)
    if (q.keyword) {
      const k = q.keyword.trim().toLowerCase()
      rows = rows.filter(t => t.id.toLowerCase().includes(k) || t.extTaskId.toLowerCase().includes(k) || (t.carrierNos || []).join(',').toLowerCase().includes(k))
    }
    rows = rows.slice().sort((a, b) => b.createdAt.localeCompare(a.createdAt))
    const start = q.cursor ? Number(q.cursor) : 0
    const slice = rows.slice(start, start + limit)
    return ok(slice.map(t => ({
      id: t.id, extTaskId: t.extTaskId, clientId: t.clientId, status: t.status,
      priority: t.priority, vehicleId: t.vehicleId, vehicleCode: t.vehicleCode,
      mapId: t.mapId, sceneId: t.sceneId, currentStation: t.currentStation,
      currentLayer: t.currentLayer, waitReason: t.waitReason, failReason: t.failReason, type: t.type,
      createdAt: t.createdAt, dispatchedAt: t.dispatchedAt, finishedAt: t.finishedAt,
      version: t.version
    })), {
      total: rows.length, totalExact: false,
      nextCursor: start + limit < rows.length ? String(start + limit) : null,
      hasMore: start + limit < rows.length
    })
  },

  async getTask (id) {
    await wait(70)
    const t = tasksById.get(id)
    if (!t) return fail('RCS-3001', '任务不存在')
    return ok(clone(t))
  },

  // GET /tasks/export：返回当前筛选结果（CSV，UTF-8 BOM），字段与契约一致且脱敏
  async exportTasks (q = {}) {
    await wait(160)
    const limit = 2000
    let rows = tasksOf(q.mapId || 'm1')
    if (q.status?.length) rows = rows.filter(t => q.status.includes(t.status))
    if (q.priority?.length) rows = rows.filter(t => q.priority.includes(t.priority))
    if (q.clientId) rows = rows.filter(t => t.clientId === q.clientId)
    if (q.vehicleId) rows = rows.filter(t => t.vehicleId === q.vehicleId || t.vehicleCode === q.vehicleId)
    if (q.keyword) {
      const k = q.keyword.trim().toLowerCase()
      rows = rows.filter(t => t.id.toLowerCase().includes(k) || t.extTaskId.toLowerCase().includes(k))
    }
    if (q.from) rows = rows.filter(t => t.createdAt >= q.from)
    if (q.to) rows = rows.filter(t => t.createdAt <= q.to)
    rows = rows.slice().sort((a, b) => b.createdAt.localeCompare(a.createdAt)).slice(0, limit)
    const header = ['taskId', 'extTaskId', 'clientId', 'status', 'priority', 'vehicleId', 'vehicleCode',
      'mapId', 'type', 'currentStation', 'createdAt', 'dispatchedAt', 'finishedAt']
    const csv = [header, ...rows.map(t => [t.id, t.extTaskId, t.clientId, t.status, t.priority, t.vehicleId || '',
      t.vehicleCode || '', t.mapId, t.type, t.currentStation || '', t.createdAt, t.dispatchedAt || '', t.finishedAt || ''])]
      .map(r => r.map(cell => {
        const s = cell == null ? '' : String(cell)
        return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s
      }).join(',')).join('\r\n')
    return ok({ filename: `rcs-tasks-${q.mapId || 'm1'}.csv`, csv, rows: rows.length })
  },

  async cancelTask (id, reason) {
    await wait(180)
    const t = tasksById.get(id)
    if (!t) return fail('RCS-3001', '任务不存在')
    if (t.status !== 'wait') return fail('RCS-3002', `任务当前状态为 ${t.status}，仅 wait 状态可取消`)
    const before = t.status
    t.status = 'cancel'
    t.statusSeq += 1
    t.finishedAt = nowIso()
    releaseResources(t, t.finishedAt)
    t.timeline.push({ seq: t.statusSeq, from: before, to: 'cancel', source: 'manual', operator: OPERATOR, at: t.finishedAt, reason })
    writeAudit('task.cancel', 'task', t.extTaskId, { status: before }, { status: 'cancel' }, reason)
    notify('task', { id: t.id, status: t.status })
    return ok({ id: t.id, status: t.status, statusSeq: t.statusSeq, finishedAt: t.finishedAt })
  },

  async setPriority (id, priority) {
    await wait(140)
    const t = tasksById.get(id)
    if (!t) return fail('RCS-3001', '任务不存在')
    if (t.status !== 'wait') return fail('RCS-3002', `任务当前状态为 ${t.status}，仅 wait 状态可调整优先级`)
    const before = t.priority
    t.priority = priority
    t.waitReason = priority === 'none' ? '优先级 none, 暂不分派' : t.waitReason
    t.timeline.push({ seq: ++t.statusSeq, from: 'wait', to: 'wait', source: 'manual', operator: OPERATOR, at: nowIso(), reason: `优先级 ${before} → ${priority}` })
    writeAudit('task.priority', 'task', t.extTaskId, { priority: before }, { priority }, null)
    notify('task', { id: t.id, status: t.status })
    return ok({ id: t.id, priority, status: 'wait' })
  },

  async manualFinish (id, reason) {
    await wait(200)
    const t = tasksById.get(id)
    if (!t) return fail('RCS-3001', '任务不存在')
    if (!['load', 'unload', 'dispatch'].includes(t.status)) return fail('RCS-3002', `任务当前状态为 ${t.status}，不可人工强制完成`)
    const before = t.status
    t.status = 'finished_manual'
    t.finishedAt = nowIso()
    releaseResources(t, t.finishedAt)
    t.timeline.push({ seq: ++t.statusSeq, from: before, to: 'finished_manual', source: 'manual', operator: OPERATOR, at: t.finishedAt, reason })
    writeAudit('task.manual_finish', 'task', t.extTaskId, { status: before }, { status: 'finished_manual' }, reason)
    notify('task', { id: t.id, status: t.status })
    return ok({ id: t.id, status: t.status, finishedAt: t.finishedAt })
  },

  /* ---------------- 车辆 ---------------- */
  async listVehicles (q = {}) {
    await wait(90)
    let rows = vehiclesOf(q.mapId || 'm1')
    if (q.status?.length) rows = rows.filter(v => q.status.includes(v.status))
    if (q.type) rows = rows.filter(v => v.typeCode === q.type)
    if (q.areaId) rows = rows.filter(v => v.position.areaId === q.areaId)
    if (q.floorId) rows = rows.filter(v => v.position.floorId === q.floorId)
    return ok(rows)
  },

  async getVehicle (id) {
    await wait(50)
    const v = vehiclesById.get(id)
    if (!v) return fail('RCS-3001', '车辆不存在')
    return ok(clone(v))
  },

  async controlVehicle (id, command, params = {}) {
    await wait(260)
    const v = vehiclesById.get(id)
    if (!v) return fail('RCS-3001', '车辆不存在')
    if (v.status === 'offline') return fail('RCS-4001', '车辆离线，不可下发控制指令（最后心跳 ' + v.lastHeartbeatAt + '）')
    const commandId = uid('cmd-')
    writeAudit(`vehicle.${command}`, 'vehicle', v.code, { status: v.status }, { command }, params.reason || null)
    notify('vehicle.command', { vehicleId: v.code, commandId, state: 'issued' })
    return ok({ commandId, state: 'issued', timeoutMs: 5000 })
  },

  /* ---------------- 告警 ---------------- */
  async listAlarms (q = {}) {
    await wait(100)
    let rows = alarmsOf(q.mapId || 'm1')
    if (q.level?.length) rows = rows.filter(a => q.level.includes(a.level))
    if (q.status?.length) rows = rows.filter(a => q.status.includes(a.status))
    if (q.objectType) rows = rows.filter(a => a.objectType === q.objectType)
    if (q.from) rows = rows.filter(a => a.lastAt >= q.from)
    if (q.keyword) {
      const k = q.keyword.toLowerCase()
      rows = rows.filter(a => a.title.toLowerCase().includes(k) || a.objectId.toLowerCase().includes(k) || a.id.toLowerCase().includes(k))
    }
    rows = rows.slice().sort((a, b) => b.lastAt.localeCompare(a.lastAt))
    return ok(rows, { total: rows.length, totalExact: true })
  },

  async getAlarm (id) {
    await wait(60)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    return ok(clone(a))
  },

  async ackAlarm (id) {
    await wait(160)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    if (a.status === 'closed') return fail('RCS-3002', '告警已关闭')
    a.status = 'acked'
    a.ackedBy = OPERATOR
    a.ackedAt = nowIso()
    a.logs.push({ action: 'ack', operator: OPERATOR, at: a.ackedAt })
    writeAudit('alarm.ack', 'alarm', a.id, { status: 'active' }, { status: 'acked' }, null)
    notify('alarm', { id: a.id, status: 'acked' })
    return ok({ id: a.id, status: a.status, ackedBy: a.ackedBy, ackedAt: a.ackedAt })
  },

  async closeAlarm (id, reason) {
    await wait(180)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    if (a.status === 'closed') return fail('RCS-3002', '告警已关闭')
    a.status = 'closed'
    a.closedBy = OPERATOR
    a.closedAt = nowIso()
    a.closeReason = reason
    a.logs.push({ action: 'close', operator: OPERATOR, at: a.closedAt, detail: { reason } })
    writeAudit('alarm.close', 'alarm', a.id, { status: 'acked' }, { status: 'closed' }, reason)
    notify('alarm', { id: a.id, status: 'closed' })
    return ok({ id: a.id, status: a.status, closedBy: a.closedBy, closedAt: a.closedAt })
  },

  async suppressAlarm (id, seconds) {
    await wait(160)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    a.status = 'suppressed'
    a.logs.push({ action: 'suppress', operator: OPERATOR, at: nowIso(), detail: { seconds } })
    writeAudit('alarm.suppress', 'alarm', a.id, { status: 'active' }, { status: 'suppressed' }, `${seconds}s`)
    notify('alarm', { id: a.id, status: 'suppressed' })
    return ok({ id: a.id, status: a.status, suppressSec: seconds })
  },

  async retryNotify (id, channel) {
    await wait(220)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    a.logs.push({ action: 'notify', operator: OPERATOR, at: nowIso(), detail: { channel, manual: true } })
    const n = a.notify.find(x => x.channel === channel)
    if (n) { n.state = 'sent'; n.attempts += 1; n.lastError = null; n.sentAt = nowIso() }
    return ok({ id: a.id, channel, state: 'sent' })
  },

  async listRules () {
    await wait(60)
    return ok(clone(ALARM_RULES))
  },

  async updateRule (id, patch) {
    await wait(180)
    const r = ALARM_RULES.find(x => x.id === id)
    if (!r) return fail('RCS-3001', '规则不存在')
    if (patch.threshold !== undefined && (Number.isNaN(Number(patch.threshold)) || Number(patch.threshold) < 0)) {
      return fail('RCS-7001', '阈值必须为非负数')
    }
    if (patch.suppressSec !== undefined && Number(patch.suppressSec) < 0) {
      return fail('RCS-7001', '抑制窗口必须 ≥ 0 秒')
    }
    const before = { ...r }
    Object.assign(r, patch)
    writeAudit('alarm.rule.update', 'alarm_rule', r.code, before, { ...r }, null)
    return ok(clone(r))
  },

  /* ---------------- 地图 ---------------- */
  async listMaps () {
    await wait(60)
    return ok(MAPS.map(m => {
      const g = getGraph(m.id)
      return {
        id: m.id, code: m.code, name: m.name, status: 'published',
        currentVersionNo: 7, floors: g.floors.length,
        stationCount: g.stats.stationCount, edgeCount: g.stats.edgeCount,
        areaCount: g.stats.areaCount, locationCount: g.stats.locationCount,
        vehicleCount: dataset.vehicles.filter(v => v.mapId === m.id).length,
        updatedAt: iso(Date.now() - 6 * 24 * 3600 * 1000)
      }
    }))
  },

  async getMapGraph (mapId) {
    await wait(90)
    const g = drafts.get(mapId) || getGraph(mapId)
    return ok(clone(g))
  },

  async saveMapDraft (mapId, graph) {
    await wait(240)
    const prev = drafts.get(mapId) || getGraph(mapId)
    const nextVersion = (prev.draftVersion || 0) + 1
    const next = clone(graph)
    next.version = prev.version || 7
    next.draftVersion = nextVersion
    drafts.set(mapId, next)
    return ok({ mapId, draftVersion: nextVersion, savedAt: nowIso(), savedBy: OPERATOR })
  },

  async validateMap (mapId, graph) {
    await wait(420)
    return ok(validateGraph(graph))
  },

  async publishMap (mapId, { versionNote, force, graph }) {
    await wait(700)
    const result = validateGraph(graph)
    if (result.blocking.length) return fail('RCS-3003', `存在 ${result.blocking.length} 个阻断问题，禁止发布`)
    if (result.warnings.length && !force) return fail('RCS-3003', `存在 ${result.warnings.length} 个警告，需确认后发布`)
    drafts.set(mapId, clone(graph))
    const versions = dataset.versions[mapId]
    const versionNo = Math.max(...versions.filter(v => v.versionNo).map(v => v.versionNo)) + 1
    const affected = buildAffected(mapId)
    const row = {
      versionNo, publishedBy: OPERATOR, publishedAt: nowIso(),
      changeSummary: versionNote || '未填写变更摘要',
      validation: { blocking: 0, warnings: result.warnings.length },
      stationCount: graph.stations.length, snapshotSha256: 'a1e9…7b2', current: true
    }
    versions.forEach(v => { v.current = false })
    versions.unshift(row)
    const draft = versions.find(v => v.draft)
    if (draft) draft.versionNo = null
    writeAudit('map.publish', 'map', mapId, null, { versionNo, stationCount: graph.stations.length }, versionNote)
    notify('map.published', { mapId, versionNo, affectedVehicles: affected.vehicles.length })
    return ok({
      versionNo, publishedAt: row.publishedAt,
      affectedVehicles: affected.vehicles.length, affectedTasks: affected.tasks.length,
      validation: { blocking: 0, warnings: result.warnings.length },
      affected
    })
  },

  async rollbackMap (mapId, versionNo) {
    await wait(500)
    const versions = dataset.versions[mapId]
    versions.forEach(v => { v.current = false })
    const target = versions.find(v => v.versionNo === versionNo)
    if (target) target.current = true
    writeAudit('map.rollback', 'map', mapId, { versionNo: 8 }, { versionNo }, '回滚到历史版本')
    notify('map.published', { mapId, versionNo, affectedVehicles: 9 })
    return ok({ mapId, versionNo, rolledBackAt: nowIso(), affectedVehicles: 9 })
  },

  async listVersions (mapId) {
    await wait(60)
    return ok(clone(dataset.versions[mapId]))
  },

  async mapStats (mapId) {
    const g = getGraph(mapId)
    return ok(g.stats)
  },

  /* ---------------- 区域 / 电梯 / 资源 ---------------- */
  async listAreas (mapId) {
    await wait(60)
    const g = drafts.get(mapId) || getGraph(mapId)
    const rows = g.areas.map(a => ({
      ...clone(a),
      vehiclesInArea: dataset.vehicles.filter(v => v.mapId === mapId && v.position.floorId === a.floorId && v.position.areaId === a.areaId).length,
      clearingProgress: a.state === 'clearing' ? 60 : 0
    }))
    return ok(rows)
  },

  async listElevators (mapId) {
    await wait(50)
    const g = drafts.get(mapId) || getGraph(mapId)
    return ok(clone(g.elevators))
  },

  async listResources (mapId) {
    await wait(60)
    return ok(dataset.resources.filter(r => r.mapId === mapId))
  },

  // POST /areas/{id}/state：5 状态机 + 二次确认 + 审计；locking 清场完成后自动转 locked
  async setAreaState (mapId, areaId, state, reason) {
    await wait(160)
    if (!ENUMS.areaState.includes(state)) return fail('RCS-1001', `state 取值非法: ${state}`)
    const g = drafts.get(mapId) || getGraph(mapId)
    const area = g.areas.find(a => a.areaId === areaId)
    if (!area) return fail('RCS-3001', '区域不存在')
    const vehiclesInArea = dataset.vehicles.filter(v => v.mapId === mapId && v.position.floorId === area.floorId && v.position.areaId === areaId).length
    const before = area.state
    area.state = state
    area.stateReason = reason || null
    area.stateChangedBy = OPERATOR
    area.stateChangedAt = nowIso()
    writeAudit('area.state', 'area', areaId, { state: before }, { state }, reason)
    notify('area.state', { areaId, state, vehiclesInArea })
    if (state === 'locking') {
      setTimeout(() => {
        if (area.state !== 'locking') return
        area.state = 'locked'
        area.stateChangedAt = nowIso()
        notify('area.state', { areaId, state: 'locked', vehiclesInArea: 0 })
      }, 3000)
    }
    return ok({ areaId, state, vehiclesInArea, clearingProgress: 0 })
  },

  // POST /elevators/{id}/manual：手动呼梯 / 确认楼层 / 手动放行（审计 + 七阶段推进）
  async manualElevator (id, action, mapId) {
    await wait(180)
    if (!['call', 'confirm_floor', 'release'].includes(action)) return fail('RCS-1001', `不支持的电梯人工动作: ${action}`)
    const g = drafts.get(mapId) || getGraph(mapId)
    const ev = g.elevators.find(e => e.id === id)
    if (!ev) return fail('RCS-3001', '电梯不存在')
    if (action === 'call') { ev.phase = 'call'; ev.state = 'running' }
    if (action === 'confirm_floor') { ev.phase = 'arrive'; ev.state = 'door_open'; ev.doorState = 'open' }
    if (action === 'release') { ev.phase = 'door_open_exit'; ev.state = 'door_open'; ev.doorState = 'open' }
    writeAudit('elevator.manual', 'elevator', ev.code, null, { action, phase: ev.phase }, '监控视图人工介入')
    notify('elevator.state', { elevatorId: ev.id, state: ev.state, doorState: ev.doorState, direction: ev.direction, currentFloor: ev.currentFloor, phase: ev.phase })
    return ok(clone(ev))
  }
}

/* ---------------- 静态校验（REQ-MAP-006 八类阻断） ---------------- */
export function validateGraph (graph) {
  const t0 = performance.now()
  const blocking = []
  const warnings = []
  const stations = graph.stations || []
  const edges = graph.edges || []
  const byId = new Map(stations.map(s => [s.stationId, s]))
  const deg = new Map(stations.map(s => [s.stationId, 0]))
  edges.forEach(e => {
    deg.set(e.fromStation, (deg.get(e.fromStation) || 0) + 1)
    deg.set(e.toStation, (deg.get(e.toStation) || 0) + 1)
  })

  // 1 孤立站点
  stations.forEach(s => {
    if ((deg.get(s.stationId) || 0) === 0) {
      blocking.push({ code: 'MAP-001', kind: '孤立站点', message: `站点 ${s.stationId} 无任何连接边`, target: { type: 'station', id: s.stationId }, floorId: s.floorId })
    }
  })
  // 2 不可达站点（逐层 BFS）
  graph.floors.forEach(f => {
    const floorStations = stations.filter(s => s.floorId === f.floorId)
    if (!floorStations.length) return
    const adj = new Map(floorStations.map(s => [s.stationId, []]))
    edges.forEach(e => {
      if (adj.has(e.fromStation) && adj.has(e.toStation)) {
        adj.get(e.fromStation).push(e.toStation)
        if (e.direction === 'bidirectional') adj.get(e.toStation).push(e.fromStation)
      }
    })
    const seen = new Set([floorStations[0].stationId])
    const queue = [floorStations[0].stationId]
    while (queue.length) {
      const cur = queue.shift()
      for (const next of adj.get(cur) || []) if (!seen.has(next)) { seen.add(next); queue.push(next) }
    }
    floorStations.forEach(s => {
      if (!seen.has(s.stationId) && (deg.get(s.stationId) || 0) > 0) {
        blocking.push({ code: 'MAP-002', kind: '不可达站点', message: `${f.floorId}F 站点 ${s.stationId} 从本层主网不可达`, target: { type: 'station', id: s.stationId }, floorId: s.floorId })
      }
    })
  })
  // 3 重复坐标
  const coordMap = new Map()
  stations.forEach(s => {
    const key = `${s.floorId}:${Number(s.x).toFixed(2)}:${Number(s.y).toFixed(2)}`
    if (coordMap.has(key)) {
      blocking.push({ code: 'MAP-003', kind: '重复坐标', message: `站点 ${s.stationId} 与 ${coordMap.get(key)} 坐标重合`, target: { type: 'station', id: s.stationId }, floorId: s.floorId })
    } else coordMap.set(key, s.stationId)
  })
  // 4 重合边
  const edgeKey = new Set()
  edges.forEach(e => {
    const k = [e.fromStation, e.toStation].sort().join('|')
    if (edgeKey.has(k)) {
      blocking.push({ code: 'MAP-004', kind: '重合边', message: `边 ${e.edgeId} 与既有边端点重合`, target: { type: 'edge', id: e.edgeId } })
    } else edgeKey.add(k)
  })
  // 5 库位未绑站点
  ;(graph.locations || []).forEach(l => {
    if (!l.stationId || !byId.has(l.stationId)) {
      blocking.push({ code: 'MAP-005', kind: '库位未绑站点', message: `库位 ${l.locationId} 未绑定有效站点`, target: { type: 'location', id: l.locationId }, floorId: l.floorId })
    }
  })
  // 6 电梯厅未绑电梯
  stations.filter(s => s.type === 'elevator_hall' && !s.elevatorId).forEach(s => {
    blocking.push({ code: 'MAP-006', kind: '电梯厅未绑电梯', message: `电梯厅 ${s.stationId} 未绑定电梯编号`, target: { type: 'station', id: s.stationId }, floorId: s.floorId })
  })
  // 7 区域边界交叉
  const areas = graph.areas || []
  for (let i = 0; i < areas.length; i++) {
    for (let j = i + 1; j < areas.length; j++) {
      const a = areas[i]; const b = areas[j]
      if (a.floorId !== b.floorId) continue
      const ax1 = Math.min(...a.boundary.map(p => p[0])); const ax2 = Math.max(...a.boundary.map(p => p[0]))
      const ay1 = Math.min(...a.boundary.map(p => p[1])); const ay2 = Math.max(...a.boundary.map(p => p[1]))
      const bx1 = Math.min(...b.boundary.map(p => p[0])); const bx2 = Math.max(...b.boundary.map(p => p[0]))
      const by1 = Math.min(...b.boundary.map(p => p[1])); const by2 = Math.max(...b.boundary.map(p => p[1]))
      if (ax1 < bx2 - 0.01 && bx1 < ax2 - 0.01 && ay1 < by2 - 0.01 && by1 < ay2 - 0.01) {
        blocking.push({ code: 'MAP-007', kind: '区域边界交叉', message: `${a.areaId} 与 ${b.areaId} 边界重叠（${a.floorId}F）`, target: { type: 'area', id: a.areaId }, floorId: a.floorId })
      }
    }
  }
  // 8 单向边不连通
  edges.filter(e => e.direction === 'oneway').forEach(e => {
    const rev = edges.some(x => x.fromStation === e.toStation && x.toStation === e.fromStation)
    if (!rev) {
      blocking.push({ code: 'MAP-008', kind: '单向边不连通', message: `单向边 ${e.edgeId} 无反向路径，末端站点无法返回`, target: { type: 'edge', id: e.edgeId } })
    }
  })

  // 警告级
  stations.filter(s => s.type === 'location' && !s.locationId).forEach(s => {
    warnings.push({ code: 'MAP-W01', kind: '库位站点未编号', message: `库位站点 ${s.stationId} 尚未生成库位编码`, target: { type: 'station', id: s.stationId }, floorId: s.floorId })
  })
  edges.filter(e => e.lengthM > 40).forEach(e => {
    warnings.push({ code: 'MAP-W02', kind: '长边缺少中间站点', message: `边 ${e.edgeId} 长度 ${e.lengthM}m，建议拆分`, target: { type: 'edge', id: e.edgeId } })
  })
  areas.filter(a => a.capacity === 0).forEach(a => {
    warnings.push({ code: 'MAP-W03', kind: '区域未设容量', message: `区域 ${a.areaId} 容量为 0（不限），无法触发准入排队`, target: { type: 'area', id: a.areaId }, floorId: a.floorId })
  })
  const costMs = Math.max(6, Math.round(performance.now() - t0 + 120 + stations.length * 0.18))
  return {
    blocking, warnings, costMs,
    scanned: { stations: stations.length, edges: edges.length, areas: areas.length, locations: (graph.locations || []).length },
    checkedAt: nowIso()
  }
}

function buildAffected (mapId) {
  const vs = vehiclesOf(mapId).filter(v => ['work', 'transition'].includes(v.status)).slice(0, 12)
  const ts = tasksOf(mapId).filter(t => ['dispatch', 'load', 'unload'].includes(t.status)).slice(0, 3)
  return {
    vehicles: vs.map((v, i) => ({
      code: v.code, status: v.status, floorId: v.position.floorId, areaId: v.position.areaId,
      result: i % 4 === 3 ? 'replanned' : 'standby',
      detail: i % 4 === 3 ? '已按新版本重规划，继续执行原任务' : '就地停车待命，等待调度指令',
      handledAt: iso(Date.now() + i * 120)
    })),
    tasks: ts.map((t, i) => ({
      id: t.id, extTaskId: t.extTaskId, status: t.status,
      result: i === 2 ? 'failed' : 'rebound',
      reason: i === 2 ? '引用的站点 S2-105 在新版本中被删除' : '已重新绑定新版本站点'
    }))
  }
}
