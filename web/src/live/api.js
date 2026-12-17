// 与 api-contract.md 对齐的真实 BFF 客户端；视图沿用原型的方法签名。
import { request, download } from './http'
import { dataset, mergeTasks, mergeVehicles, mergeAlarms } from './data'

function listOf (payload) {
  if (Array.isArray(payload)) return payload
  return payload?.items || []
}

function pageOf (res, items) {
  return res.page || { total: items.length, totalExact: true, nextCursor: '', hasMore: false }
}

function assertGraphMap (mapId, graph) {
  if (graph?.mapId && graph.mapId !== mapId) {
    const err = new Error(`草稿 mapId=${graph.mapId} 与目标地图 ${mapId} 不一致，已阻断跨图写入`)
    err.code = 'FE-MAP-MISMATCH'
    throw err
  }
}

// 契约 4.2.5 / I-03：对外指令集；当前 BFF 仍为旧指令集，仅在明确不支持时降级重试并标记 compat。
const LEGACY_COMMANDS = {
  to_standby: 'go_home',
  to_charge: 'charge',
  manual: 'pause',
  auto: 'resume',
  cancel_task: 'cancel_task',
  pause: 'pause',
  resume: 'resume'
}

const LEGACY_ELEVATOR = {
  call: { phase: 'call', state: 'idle' },
  confirm_floor: { phase: 'arrive', state: 'running' },
  release: { phase: 'door_open_exit', doorState: 'open', state: 'door_open' }
}

function unsupported (e) {
  return e && e.code === 'RCS-1001'
}

// FE-002：按接口维度协商降级，避免一个端点的 RCS-1001 影响其它端点。
const legacyCaps = new Set()
const compatLegacy = key => legacyCaps.has(key)
const markCompatLegacy = key => legacyCaps.add(key)

export const api = {
  async profile () {
    return request('/auth/profile')
  },

  async overview (mapId) {
    const res = await request('/overview', { query: { mapId } })
    dataset.overview = res.data
    return res
  },

  async dict () {
    return request('/dict/enums')
  },

  async listTasks (q = {}) {
    const res = await request('/tasks', { query: q })
    const items = listOf(res.data)
    mergeTasks(items)
    return { ...res, data: items, page: pageOf(res, items) }
  },

  async exportTasks (q = {}) {
    return download('/tasks/export', { query: q })
  },

  async getTask (id) {
    const res = await request(`/tasks/${id}`)
    mergeTasks([res.data])
    return res
  },

  async cancelTask (id, reason) {
    return request(`/tasks/${id}/cancel`, { method: 'POST', body: { reason } })
  },

  async setPriority (id, priority) {
    return request(`/tasks/${id}/priority`, { method: 'POST', body: { priority } })
  },

  async manualFinish (id, reason) {
    return request(`/tasks/${id}/manual-finish`, { method: 'POST', body: { reason } })
  },

  async listVehicles (q = {}) {
    const res = await request('/vehicles', { query: q })
    const items = listOf(res.data)
    mergeVehicles(items)
    return { ...res, data: items }
  },

  async getVehicle (id) {
    const res = await request(`/vehicles/${id}`)
    mergeVehicles([res.data])
    return res
  },

  async controlVehicle (id, command, params = {}) {
    const reason = params.reason || ''
    // 契约优先：{command, params, confirm}；仅当本端点确认未实现时才回退旧指令集。
    if (!compatLegacy('vehicle.control')) {
      try {
        const res = await request(`/vehicles/${id}/control`, {
          method: 'POST',
          body: { command, params: { ...params, reason }, confirm: true }
        })
        return { ...res, data: { ...res.data, timeoutMs: res.data?.timeoutMs || 5000 } }
      } catch (e) {
        if (!unsupported(e)) throw e
        markCompatLegacy('vehicle.control')
      }
    }
    const legacy = LEGACY_COMMANDS[command] || command
    const res = await request(`/vehicles/${id}/control`, {
      method: 'POST', body: { command: legacy, reason }
    })
    return { ...res, compat: true, data: { ...res.data, timeoutMs: res.data?.timeoutMs || 5000, legacyCommand: legacy } }
  },

  async listAlarms (q = {}) {
    const res = await request('/alarms', { query: q })
    const items = listOf(res.data)
    mergeAlarms(items)
    return { ...res, data: items, page: pageOf(res, items) }
  },

  async getAlarm (id) {
    const res = await request(`/alarms/${id}`)
    mergeAlarms([res.data])
    return res
  },

  async ackAlarm (id, reason) {
    return request(`/alarms/${id}/ack`, { method: 'POST', body: { reason } })
  },

  async closeAlarm (id, reason) {
    return request(`/alarms/${id}/close`, { method: 'POST', body: { reason } })
  },

  async suppressAlarm (id, durationSec, reason) {
    if (!compatLegacy('alarm.suppress')) {
      try {
        return await request(`/alarms/${id}/suppress`, { method: 'POST', body: { durationSec, reason, confirm: true } })
      } catch (e) {
        if (!unsupported(e)) throw e
        markCompatLegacy('alarm.suppress')
      }
    }
    // C-02：当前 BFF 仍为 {seconds}，契约化后移除。
    return request(`/alarms/${id}/suppress`, { method: 'POST', body: { seconds: durationSec } })
  },

  async notifyAlarm (id, channelIds, reason) {
    if (!compatLegacy('alarm.notify')) {
      try {
        return await request(`/alarms/${id}/notify`, { method: 'POST', body: { channelIds, reason } })
      } catch (e) {
        if (!unsupported(e)) throw e
        markCompatLegacy('alarm.notify')
      }
    }
    // C-02：当前 BFF 仍为 {channel}。
    const channel = (channelIds || [])[0] || ''
    return request(`/alarms/${id}/notify`, { method: 'POST', body: { channel } })
  },

  async exportAlarms (q = {}) {
    return download('/alarms/export', { query: q })
  },

  async listRules () {
    return request('/alarm-rules')
  },

  async updateRule (id, patch) {
    return request(`/alarm-rules/${id}`, { method: 'PATCH', body: patch })
  },

  async listMaps () {
    return request('/maps')
  },

  async getMapGraph (mapId) {
    return request(`/maps/${mapId}/graph`)
  },

  async saveMapDraft (mapId, graph) {
    assertGraphMap(mapId, graph)
    return request(`/maps/${mapId}/graph`, { method: 'PUT', body: graph })
  },

  async validateMap (mapId, graph) {
    assertGraphMap(mapId, graph)
    return request(`/maps/${mapId}/validate`, { method: 'POST', body: graph })
  },

  async publishMap (mapId, { versionNote, force, graph }) {
    assertGraphMap(mapId, graph)
    return request(`/maps/${mapId}/publish`, { method: 'POST', body: { versionNote, force, graph } })
  },

  async rollbackMap (mapId, versionNo) {
    return request(`/maps/${mapId}/rollback`, { method: 'POST', body: { versionNo } })
  },

  async listVersions (mapId) {
    return request(`/maps/${mapId}/versions`)
  },

  async mapStats (mapId) {
    return request(`/maps/${mapId}/stats`)
  },

  async setAreaState (areaId, state, mapId, reason) {
    // 契约 4.2.4：{mapId, state, reason, confirm}；仅本端点不支持时降级。
    if (!compatLegacy('area.state')) {
      try {
        return await request(`/areas/${areaId}/state`, {
          method: 'POST', body: { mapId, state, reason, confirm: true }
        })
      } catch (e) {
        if (!unsupported(e)) throw e
        markCompatLegacy('area.state')
      }
    }
    return request(`/areas/${areaId}/state`, {
      method: 'POST', body: { mapId, state, reason }
    })
  },

  async manualElevator (id, { action, floor, reason }) {
    // 契约 4.2.9：{action, floor?, reason, confirm}；仅本端点不支持时降级 patch。
    if (!compatLegacy('elevator.manual')) {
      try {
        return await request(`/elevators/${id}/manual`, {
          method: 'POST', body: { action, floor, reason, confirm: true }
        })
      } catch (e) {
        if (!unsupported(e)) throw e
        markCompatLegacy('elevator.manual')
      }
    }
    const patch = LEGACY_ELEVATOR[action] || {}
    return request(`/elevators/${id}/manual`, { method: 'POST', body: { ...patch, reason } })
  },

  async listResources (q = {}) {
    const res = await request('/resources', { query: q })
    return { ...res, data: listOf(res.data) }
  },

  async releaseResource (id, reason) {
    return request(`/resources/${id}/release`, { method: 'POST', body: { reason } })
  },

  async disableResource (id, reason) {
    return request(`/resources/${id}/disable`, { method: 'POST', body: { reason } })
  },

  async resetResource (id) {
    return request(`/resources/${id}/reset`, { method: 'POST', body: {} })
  },

  async listElevators (mapId) {
    const res = await request('/elevators', { query: { mapId } })
    return { ...res, data: listOf(res.data) }
  },

  async getElevator (id) {
    return request(`/elevators/${id}`)
  },

  async listAreas (mapId) {
    const res = await request('/areas', { query: { mapId } })
    return { ...res, data: listOf(res.data) }
  }
}

// 保留原型导出（本地快速校验已由后端 POST /maps/{id}/validate 承担）。
export function validateGraph (graph) {
  return api.validateMap(graph.mapId, graph).then(res => res.data)
}

export function writeAudit () { /* 审计由后端统一落库，前端不再本地写 */ }
export const auditLog = []
