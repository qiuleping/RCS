// Mock BFF：统一响应信封 { code, message, traceId, data, page }
// 接口路径与 api-contract.md 第 4 章一致（原型以函数模拟）。
import {
  dataset, vehiclesById, tasksById, alarmsById, ALARM_RULES,
  tasksOf, vehiclesOf, alarmsOf, overview, iso, nowIso, uid, OPERATOR
} from './data'
import { MAPS, SCENES, ENUMS, CN, DICT, VEHICLE_TYPES, getGraph } from './maps'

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
    return ok(clone(DICT))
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

  // GET /alarms/{id}（契约 4.2.7）：顶层 + rule + logs[] + notify[]
  async getAlarm (id) {
    await wait(60)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    const d = clone(a)
    const rule = ALARM_RULES.find(r => r.id === a.ruleId)
    d.rule = rule ? clone(rule) : null
    d.suppressedUntil = a.suppressedUntil || null
    d.logs = (a.logs || []).slice(-200).map((l, i) => ({
      id: 10000 + i, action: l.action, operator: l.operator || null, at: l.at, detail: l.detail || null
    })).reverse()
    d.notify = (a.notify || []).slice(0, 100).map((n, i) => ({
      id: 8800 + i,
      channelId: n.channelId || n.channel,
      channelName: n.channelName || n.channel,
      state: n.state,
      attempts: n.attempts,
      lastError: n.lastError || null,
      createdAt: n.createdAt || a.firstAt,
      sentAt: n.sentAt || null
    }))
    return ok(d)
  },

  // POST /alarms/{id}/ack：仅 active；重复 ack 返回首次结果；已关闭 → RCS-3002
  async ackAlarm (id, reason = '') {
    await wait(160)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    if (a.status === 'closed') return fail('RCS-3002', '告警已关闭')
    if (a.status === 'acked') return ok({ id: a.id, status: a.status, ackedBy: a.ackedBy, ackedAt: a.ackedAt })
    if (a.status !== 'active') return fail('RCS-3002', `告警当前状态为 ${a.status}，仅 active 可确认`)
    a.status = 'acked'
    a.ackedBy = OPERATOR
    a.ackedAt = nowIso()
    a.logs.push({ action: 'ack', operator: OPERATOR, at: a.ackedAt, detail: reason ? { reason } : null })
    writeAudit('alarm.ack', 'alarm', a.id, { status: 'active' }, { status: 'acked' }, reason || null)
    notify('alarm', { id: a.id, status: 'acked' })
    return ok({ id: a.id, status: a.status, ackedBy: a.ackedBy, ackedAt: a.ackedAt })
  },

  // POST /alarms/{id}/close：active/acked/suppressed；原因必填（1..200）
  async closeAlarm (id, reason) {
    await wait(180)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    if (a.status === 'closed') return fail('RCS-3002', '告警已关闭')
    if (!reason || !reason.trim()) return fail('RCS-1001', '关闭告警必须填写原因')
    a.status = 'closed'
    a.closedBy = OPERATOR
    a.closedAt = nowIso()
    a.closeReason = reason
    a.logs.push({ action: 'close', operator: OPERATOR, at: a.closedAt, detail: { reason } })
    writeAudit('alarm.close', 'alarm', a.id, { status: 'acked' }, { status: 'closed' }, reason)
    notify('alarm', { id: a.id, status: 'closed' })
    return ok({ id: a.id, status: a.status, closedBy: a.closedBy, closedAt: a.closedAt, closeReason: a.closeReason })
  },

  // POST /alarms/{id}/suppress {durationSec, reason, confirm:true}（契约 4.2.8）
  async suppressAlarm (id, durationSec, reason, confirm) {
    await wait(160)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    if (confirm !== true) return fail('RCS-1001', '危险操作必须二次确认（confirm=true）')
    if (!['active', 'acked'].includes(a.status)) return fail('RCS-3002', `告警当前状态为 ${a.status}，不可屏蔽`)
    const rule = ALARM_RULES.find(r => r.id === a.ruleId)
    const sec = durationSec == null ? (rule?.suppressSec || 300) : Number(durationSec)
    if (!Number.isFinite(sec) || sec < 60 || sec > 86400) return fail('RCS-1001', '屏蔽时长需在 60~86400 秒之间')
    if (!reason || !reason.trim()) return fail('RCS-1001', '屏蔽告警必须填写原因')
    a.status = 'suppressed'
    a.suppressedUntil = iso(Date.now() + sec * 1000)
    a.logs.push({ action: 'suppress', operator: OPERATOR, at: nowIso(), detail: { durationSec: sec, reason } })
    writeAudit('alarm.suppress', 'alarm', a.id, { status: 'acked' }, { status: 'suppressed' }, reason)
    notify('alarm', { id: a.id, status: 'suppressed' })
    return ok({ id: a.id, status: a.status, suppressedUntil: a.suppressedUntil })
  },

  // POST /alarms/{id}/notify {channelIds, reason}（契约 4.2.8）
  async retryNotify (id, channelIds, reason) {
    await wait(220)
    const a = alarmsById.get(id)
    if (!a) return fail('RCS-3001', '告警不存在')
    if (!['active', 'acked', 'suppressed'].includes(a.status)) return fail('RCS-3002', `告警当前状态为 ${a.status}，不可重发通知`)
    const wanted = Array.isArray(channelIds) && channelIds.length ? channelIds : a.notify.map(n => n.channelId || n.channel)
    if (!wanted.length) return fail('RCS-4001', '无可用通知渠道')
    const ids = []
    wanted.forEach(ch => {
      let n = a.notify.find(x => (x.channelId || x.channel) === ch)
      if (!n) {
        n = { channelId: ch, channelName: ch, type: 'webhook', state: 'pending', attempts: 0, lastError: null, sentAt: null, createdAt: nowIso() }
        a.notify.push(n)
      }
      n.state = 'pending'
      ids.push(String(8800 + a.notify.indexOf(n)))
    })
    a.logs.push({ action: 'notify', operator: OPERATOR, at: nowIso(), detail: { channelIds: wanted, reason } })
    writeAudit('alarm.notify', 'alarm', a.id, null, { channels: wanted }, reason || null)
    notify('alarm', { id: a.id, status: a.status })
    setTimeout(() => {
      wanted.forEach(ch => {
        const n = a.notify.find(x => (x.channelId || x.channel) === ch)
        if (n) { n.state = 'sent'; n.attempts += 1; n.lastError = null; n.sentAt = nowIso() }
      })
    }, 600)
    return ok({ notifyIds: ids, state: 'pending' })
  },

  // GET /alarms/export（契约 4.2.8 / C-13）：from/to 必填、≤90 天、≤5 万行
  async exportAlarms (q = {}) {
    await wait(200)
    if (!q.from || !q.to) return fail('RCS-1001', '导出必须提供 from/to')
    const span = new Date(q.to).getTime() - new Date(q.from).getTime()
    if (!Number.isFinite(span) || span > 90 * 86400e3) return fail('RCS-4002', '导出时间范围最大 90 天')
    let rows = alarmsOf(q.mapId || 'm1')
    if (q.level?.length) rows = rows.filter(a => q.level.includes(a.level))
    if (q.status?.length) rows = rows.filter(a => q.status.includes(a.status))
    if (q.objectType) rows = rows.filter(a => a.objectType === q.objectType)
    if (q.keyword) {
      const k = q.keyword.toLowerCase()
      rows = rows.filter(a => a.title.toLowerCase().includes(k) || a.objectId.toLowerCase().includes(k))
    }
    rows = rows.filter(a => a.lastAt >= q.from && a.lastAt <= q.to).sort((a, b) => b.lastAt.localeCompare(a.lastAt))
    if (rows.length > 50000) return fail('RCS-4002', '导出行数超过 5 万，请缩小筛选范围')
    const header = ['alarmId', 'level', 'status', 'objectType', 'objectId', 'title', 'firstAt', 'lastAt', 'count', 'ackedBy', 'ackedAt', 'closedBy', 'closedAt', 'closeReason']
    const csv = [header, ...rows.map(a => [a.id, a.level, a.status, a.objectType, a.objectId, a.title, a.firstAt, a.lastAt, a.count,
      a.ackedBy || '', a.ackedAt || '', a.closedBy || '', a.closedAt || '', a.closeReason || ''])]
      .map(r => r.map(cell => {
        const s = cell == null ? '' : String(cell)
        return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s
      }).join(',')).join('\r\n')
    return ok({ filename: `alarms-${q.from.slice(0, 10)}-${q.to.slice(0, 10)}.csv`, csv, rows: rows.length })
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
    if (result.warnings.length && !force) return fail('RCS-3005', `存在 ${result.warnings.length} 条警告，确认后以 force=true 重新提交`)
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

  // POST /areas/{id}/state（契约 4.2.4）：mapId 必填、confirm=true、reason 1..200；locking 清场完成后自动转 locked
  async setAreaState (mapId, areaId, state, reason, confirm) {
    await wait(160)
    if (!mapId) return fail('RCS-1001', 'mapId 必填')
    if (confirm !== true) return fail('RCS-1001', '危险操作必须二次确认（confirm=true）')
    if (!ENUMS.areaState.includes(state)) return fail('RCS-1001', `state 取值非法: ${state}`)
    if (!reason || !reason.trim() || reason.length > 200) return fail('RCS-1001', 'reason 必填且不超过 200 字')
    const g = drafts.get(mapId) || getGraph(mapId)
    const area = g.areas.find(a => a.areaId === areaId)
    if (!area) return fail('RCS-3001', '区域不存在或不属于该地图')
    const vehiclesInArea = dataset.vehicles.filter(v => v.mapId === mapId && v.position.floorId === area.floorId && v.position.areaId === areaId).length
    const before = area.state
    area.state = state
    area.stateReason = reason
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
    return ok({ state, vehiclesInArea, clearingProgress: 0 })
  },

  // POST /elevators/{id}/manual（契约 4.2.9）：action + floor/reason/confirm
  async manualElevator (id, action, mapId, { floor, reason, confirm } = {}) {
    await wait(180)
    if (confirm !== true) return fail('RCS-1001', '危险操作必须二次确认（confirm=true）')
    if (!['call', 'confirm_floor', 'release'].includes(action)) return fail('RCS-1001', `不支持的电梯人工动作: ${action}`)
    if (!reason || !reason.trim() || reason.length > 200) return fail('RCS-1001', 'reason 必填且不超过 200 字')
    const g = drafts.get(mapId) || getGraph(mapId)
    const ev = g.elevators.find(e => e.id === id)
    if (!ev) return fail('RCS-3001', '电梯不存在')
    if (['offline', 'disabled', 'fault'].includes(ev.state)) return fail('RCS-3002', `电梯当前状态为 ${ev.state}，不可人工介入`)
    const needFloor = action !== 'release'
    if (needFloor) {
      if (floor == null || floor === '') return fail('RCS-1001', `${action} 必须提供 floor`)
      if (!(ev.servedFloors || []).includes(Number(floor))) return fail('RCS-4001', `楼层 ${floor} 不在服务范围内（${(ev.servedFloors || []).join(',')}）`)
    }
    if (action === 'call') { ev.phase = 'call'; ev.state = 'running'; ev.direction = 'up'; ev.currentFloor = Number(floor) }
    if (action === 'confirm_floor') { ev.phase = 'arrive'; ev.state = 'door_open'; ev.doorState = 'open'; ev.currentFloor = Number(floor) }
    if (action === 'release') { ev.phase = 'door_open_exit'; ev.state = 'door_open'; ev.doorState = 'open' }
    writeAudit('elevator.manual', 'elevator', ev.code, null, { action, floor: needFloor ? Number(floor) : null, phase: ev.phase }, reason)
    notify('elevator.state', { elevatorId: ev.id, state: ev.state, doorState: ev.doorState, direction: ev.direction, currentFloor: ev.currentFloor, phase: ev.phase })
    return ok({ elevatorId: ev.id, action, accepted: true, phase: ev.phase, state: ev.state, timeoutMs: 60000 })
  }
}

/* ---------------- 静态校验（契约 4.2.10：MAP-E01..E08 / MAP-W01..W08） ---------------- */
export function validateGraph (graph) {
  const t0 = performance.now()
  const blocking = []
  const warnings = []
  const stations = graph.stations || []
  const edges = graph.edges || []
  const areas = graph.areas || []
  const locations = graph.locations || []
  const byId = new Map(stations.map(s => [s.stationId, s]))
  const deg = new Map(stations.map(s => [s.stationId, 0]))
  edges.forEach(e => {
    deg.set(e.fromStation, (deg.get(e.fromStation) || 0) + 1)
    deg.set(e.toStation, (deg.get(e.toStation) || 0) + 1)
  })
  const pushBlock = (code, targetType, targetId, floorId, message) =>
    blocking.push({ code, kind: 'blocking', targetType, targetId, floorId, message })
  const pushWarn = (code, targetType, targetId, floorId, message) =>
    warnings.push({ code, kind: 'warning', targetType, targetId, floorId, message })

  // E01 孤立站点
  stations.forEach(s => {
    if ((deg.get(s.stationId) || 0) === 0) pushBlock('MAP-E01', 'station', s.stationId, s.floorId, `孤立站点：${s.stationId} 无任何边连接`)
  })
  // E02 不可达站点（逐层 BFS，从本层任一站点起步）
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
        pushBlock('MAP-E02', 'station', s.stationId, s.floorId, `${f.floorId}F 站点 ${s.stationId} 从本层主网不可达`)
      }
    })
  })
  // E03 重复坐标
  const coordMap = new Map()
  stations.forEach(s => {
    const key = `${s.floorId}:${Number(s.x).toFixed(2)}:${Number(s.y).toFixed(2)}`
    if (coordMap.has(key)) pushBlock('MAP-E03', 'station', s.stationId, s.floorId, `站点坐标重复：${s.stationId} 与 ${coordMap.get(key)} 重合`)
    else coordMap.set(key, s.stationId)
  })
  // E04 边重合或重复（同起终点同向）
  const edgeKey = new Set()
  edges.forEach(e => {
    const pair = [e.fromStation, e.toStation].sort().join('|')
    const k = `${pair}|${e.direction}`
    if (edgeKey.has(k)) pushBlock('MAP-E04', 'edge', e.edgeId, null, `边重合或重复：${e.edgeId}`)
    else edgeKey.add(k)
  })
  // E05 库位未绑站点 / 一站点多库位
  const locByStation = new Map()
  locations.forEach(l => {
    if (!l.stationId || !byId.has(l.stationId)) pushBlock('MAP-E05', 'location', l.locationId, l.floorId, `库位未绑定有效站点：${l.locationId}`)
    locByStation.set(l.stationId, (locByStation.get(l.stationId) || 0) + 1)
  })
  locByStation.forEach((n, sid) => {
    if (n > 1) pushBlock('MAP-E05', 'station', sid, byId.get(sid)?.floorId, `一站点多库位：${sid} 绑定了 ${n} 个库位`)
  })
  // E06 电梯厅位/梯内位未绑定电梯
  stations.filter(s => ['elevator_hall', 'elevator_inside'].includes(s.type) && !s.elevatorId).forEach(s => {
    pushBlock('MAP-E06', 'station', s.stationId, s.floorId, `电梯厅/梯内位未绑定电梯：${s.stationId}`)
  })
  // E07 区域边界自相交或越界
  const segIntersect = (p1, p2, p3, p4) => {
    const d = (a, b, c) => (b[0] - a[0]) * (c[1] - a[1]) - (b[1] - a[1]) * (c[0] - a[0])
    const d1 = d(p3, p4, p1); const d2 = d(p3, p4, p2); const d3 = d(p1, p2, p3); const d4 = d(p1, p2, p4)
    return ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0))
  }
  areas.forEach(a => {
    const b = a.boundary || []
    const out = b.some(p => p[0] < 0 || p[0] > 120 || p[1] < 0 || p[1] > 80)
    if (out) pushBlock('MAP-E07', 'area', a.areaId, a.floorId, `区域边界越界：${a.areaId}`)
    let cross = false
    for (let i = 0; i < b.length && !cross; i++) {
      for (let j = i + 2; j < b.length; j++) {
        if (i === 0 && j === b.length - 1) continue
        if (segIntersect(b[i], b[(i + 1) % b.length], b[j], b[(j + 1) % b.length])) { cross = true; break }
      }
    }
    if (cross) pushBlock('MAP-E07', 'area', a.areaId, a.floorId, `区域边界自相交：${a.areaId}`)
  })
  // E08 单向边导致站点不可达
  edges.filter(e => e.direction === 'oneway').forEach(e => {
    const rev = edges.some(x => x.fromStation === e.toStation && x.toStation === e.fromStation)
    if (!rev) pushBlock('MAP-E08', 'edge', e.edgeId, null, `单向边无反向路径，末端站点不可达：${e.edgeId}`)
  })

  // W01 站点间距小于最小值 0.8m
  for (let i = 0; i < stations.length; i++) {
    for (let j = i + 1; j < stations.length; j++) {
      const a = stations[i]; const b = stations[j]
      if (a.floorId !== b.floorId) continue
      const d = Math.hypot(a.x - b.x, a.y - b.y)
      if (d > 0.01 && d < 0.8) pushWarn('MAP-W01', 'station', a.stationId, a.floorId, `站点间距 ${d.toFixed(2)}m 小于最小值 0.8m（与 ${b.stationId}）`)
    }
  }
  // W02 分支过长且无错车点
  edges.filter(e => e.roadClass === 'branch' && e.lengthM > 40).forEach(e => {
    const a = byId.get(e.fromStation); const b = byId.get(e.toStation)
    const mid = a && b ? { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 } : null
    const hasMid = mid && stations.some(s => s.floorId === a.floorId && Math.hypot(s.x - mid.x, s.y - mid.y) < 2)
    if (!hasMid) pushWarn('MAP-W02', 'edge', e.edgeId, a?.floorId, `分支过长且无错车点：${e.edgeId}（${e.lengthM}m）`)
  })
  // W03 区域容量小于区内站点数
  areas.forEach(a => {
    if (!a.capacity) return
    const n = stations.filter(s => s.areaId === a.areaId && s.floorId === a.floorId).length
    if (n > a.capacity) pushWarn('MAP-W03', 'area', a.areaId, a.floorId, `区域容量 ${a.capacity} 小于区内站点数 ${n}`)
  })
  // W04 边缺少限速
  edges.filter(e => e.maxSpeed == null).forEach(e => pushWarn('MAP-W04', 'edge', e.edgeId, null, `边缺少限速：${e.edgeId}`))
  // W05 某楼层仅单梯服务
  if ((graph.floors || []).length > 1) {
    graph.floors.forEach(f => {
      const n = (graph.elevators || []).filter(e => (e.servedFloors || []).includes(f.floorId)).length
      if (n === 1) pushWarn('MAP-W05', 'floor', String(f.floorId), f.floorId, `${f.floorId}F 仅单梯服务，存在可用性风险`)
    })
  }
  // W06 库位编码不符合规范（{区域}-{列:3}-{深度:2}）
  locations.forEach(l => {
    if (!/^[A-Za-z0-9]+-\d{3}-\d{2}$/.test(l.locationId || '')) pushWarn('MAP-W06', 'location', l.locationId, l.floorId, `库位编码不符合规范：${l.locationId}`)
  })
  // W07 主干道断头（端点度为 1）
  edges.filter(e => e.roadClass === 'main').forEach(e => {
    if ((deg.get(e.fromStation) || 0) === 1 || (deg.get(e.toStation) || 0) === 1) {
      pushWarn('MAP-W07', 'edge', e.edgeId, byId.get(e.fromStation)?.floorId, `主干道断头：${e.edgeId}`)
    }
  })

  const costMs = Math.max(6, Math.round(performance.now() - t0 + 120 + stations.length * 0.18))
  return {
    valid: blocking.length === 0,
    draftVersion: graph.draftVersion || 0,
    blocking,
    warnings,
    stats: {
      floors: (graph.floors || []).length,
      areas: areas.length,
      stations: stations.length,
      edges: edges.length,
      locations: locations.length,
      isolatedStations: blocking.filter(b => b.code === 'MAP-E01').length
    },
    costMs,
    checkedAt: nowIso()
  }
}

function buildAffected (mapId) {
  const vs = vehiclesOf(mapId).filter(v => ['work', 'transition'].includes(v.status)).slice(0, 12)
  const ts = tasksOf(mapId).filter(t => ['dispatch', 'load', 'unload'].includes(t.status)).slice(0, 3)
  return {
    vehicles: vs.map((v, i) => ({
      vehicleId: v.id,
      code: v.code,
      reason: i % 4 === 3 ? '所在路段被新版本删除，已按新版本重规划' : '所在楼层图数据变更，就地待命等待调度指令'
    })),
    tasks: ts.map((t, i) => ({
      taskId: t.id,
      extTaskId: t.extTaskId,
      action: i === 2 ? 'fail' : 'replan',
      reason: i === 2 ? '引用的站点 S2-105 在新版本中被删除' : '已重新绑定新版本站点'
    }))
  }
}
