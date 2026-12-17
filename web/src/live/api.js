// 与 api-contract.md 对齐的真实 BFF 客户端；视图沿用原型的方法签名。
import { request } from './http'
import { dataset, mergeTasks, mergeVehicles, mergeAlarms } from './data'

const COMMAND_MAP = {
  to_standby: 'go_home',
  to_charge: 'charge',
  manual: 'pause',
  auto: 'resume',
  pause: 'pause',
  resume: 'resume',
  stop: 'stop',
  cancel_task: 'cancel_task',
  go_home: 'go_home',
  charge: 'charge',
  clear_fault: 'clear_fault'
}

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
    mergeTasks(res.data || [])
    return res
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
    mergeVehicles(res.data || [])
    return res
  },

  async getVehicle (id) {
    const res = await request(`/vehicles/${id}`)
    mergeVehicles([res.data])
    return res
  },

  async controlVehicle (id, command, params = {}) {
    const mapped = COMMAND_MAP[command] || command
    const res = await request(`/vehicles/${id}/control`, {
      method: 'POST', body: { command: mapped, reason: params.reason || '' }
    })
    return { ...res, data: { ...res.data, timeoutMs: 5000 } }
  },

  async listAlarms (q = {}) {
    const res = await request('/alarms', { query: q })
    mergeAlarms(res.data || [])
    return res
  },

  async getAlarm (id) {
    const res = await request(`/alarms/${id}`)
    mergeAlarms([res.data])
    return res
  },

  async ackAlarm (id) {
    return request(`/alarms/${id}/ack`, { method: 'POST', body: {} })
  },

  async closeAlarm (id, reason) {
    return request(`/alarms/${id}/close`, { method: 'POST', body: { reason } })
  },

  async suppressAlarm (id, seconds) {
    return request(`/alarms/${id}/suppress`, { method: 'POST', body: { seconds } })
  },

  async retryNotify (id, channel) {
    return request(`/alarms/${id}/notify`, { method: 'POST', body: { channel } })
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
    return request(`/maps/${mapId}/graph`, { method: 'PUT', body: graph })
  },

  async validateMap (mapId, graph) {
    return request(`/maps/${mapId}/validate`, { method: 'POST', body: graph })
  },

  async publishMap (mapId, { versionNote, force, graph }) {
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
    return request(`/areas/${areaId}/state`, { method: 'POST', body: { mapId, state, reason } })
  },

  async manualElevator (id, patch) {
    return request(`/elevators/${id}/manual`, { method: 'POST', body: patch })
  },

  async listResources (q = {}) {
    return request('/resources', { query: q })
  },

  async listElevators (mapId) {
    return request('/elevators', { query: { mapId } })
  },

  async listAreas (mapId) {
    return request('/areas', { query: { mapId } })
  }
}

// 保留原型导出（本地快速校验已由后端 POST /maps/{id}/validate 承担）。
export function validateGraph (graph) {
  return api.validateMap(graph.mapId, graph).then(res => res.data)
}

export function writeAudit () { /* 审计由后端统一落库，前端不再本地写 */ }
export const auditLog = []
