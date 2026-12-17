import { reactive } from 'vue'
import { request } from './http'
import { loadDict, MAPS } from './maps'

export const OPERATOR = 'ops.wang'
export const CLIENT_IDS = ['WMS-SH-01', 'MES-LINE-A']

export const dataset = reactive({
  vehicles: [],
  tasks: [],
  alarms: [],
  resources: [],
  elevators: [],
  overview: null,
  ready: false
})

export const vehiclesById = reactive(new Map())
export const tasksById = reactive(new Map())
export const alarmsById = reactive(new Map())

function indexBy (map, list) {
  list.forEach(item => { if (item && item.id) map.set(item.id, item) })
}

export function mergeVehicles (list) {
  const byId = new Map(dataset.vehicles.map(v => [v.id, v]))
  list.forEach(v => {
    if (!v?.id) return
    const cur = byId.get(v.id)
    if (cur) Object.assign(cur, v)
    else { dataset.vehicles.push(v); byId.set(v.id, v) }
  })
  indexBy(vehiclesById, list)
}

export function mergeTasks (list) {
  const byId = new Map(dataset.tasks.map(t => [t.id, t]))
  list.forEach(t => {
    if (!t?.id) return
    const cur = byId.get(t.id)
    if (cur) Object.assign(cur, t)
    else { dataset.tasks.push(t); byId.set(t.id, t) }
  })
  indexBy(tasksById, list)
}

export function mergeAlarms (list) {
  const byId = new Map(dataset.alarms.map(a => [a.id, a]))
  list.forEach(a => {
    if (!a?.id) return
    const cur = byId.get(a.id)
    if (cur) Object.assign(cur, a)
    else { dataset.alarms.unshift(a); byId.set(a.id, a) }
  })
  indexBy(alarmsById, list)
}

export function mergeResources (list) {
  const byId = new Map(dataset.resources.map(r => [r.id, r]))
  list.forEach(r => {
    if (!r?.id) return
    const cur = byId.get(r.id)
    if (cur) Object.assign(cur, r)
    else { dataset.resources.push(r); byId.set(r.id, r) }
  })
}

export function mergeElevators (list) {
  const byId = new Map(dataset.elevators.map(e => [e.id, e]))
  list.forEach(e => {
    if (!e?.id) return
    const cur = byId.get(e.id)
    if (cur) Object.assign(cur, e)
    else { dataset.elevators.push(e); byId.set(e.id, e) }
  })
}

export function tasksOf (mapId) { return dataset.tasks.filter(t => t.mapId === mapId) }
export function vehiclesOf (mapId) { return dataset.vehicles.filter(v => v.mapId === mapId) }
export function alarmsOf (mapId) { return dataset.alarms.filter(a => a.mapId === mapId) }

export function overview (mapId) {
  if (dataset.overview && !mapId) return dataset.overview
  const vs = vehiclesOf(mapId)
  const ts = tasksOf(mapId)
  const as = alarmsOf(mapId)
  return {
    vehicles: {
      total: vs.length,
      online: vs.filter(v => v.status !== 'offline').length,
      work: vs.filter(v => v.status === 'work').length,
      charging: vs.filter(v => v.status === 'charging').length,
      error: vs.filter(v => v.status === 'error').length,
      offline: vs.filter(v => v.status === 'offline').length,
      avgBattery: Math.round(vs.reduce((a, v) => a + v.battery, 0) / (vs.length || 1))
    },
    tasks: {
      active: ts.filter(t => ['wait', 'dispatch', 'load', 'unload'].includes(t.status)).length,
      wait: ts.filter(t => t.status === 'wait').length,
      finishedToday: ts.filter(t => t.status === 'finished' && t.finishedAt && t.finishedAt.slice(0, 10) === nowIso().slice(0, 10)).length,
      failed: ts.filter(t => t.status === 'failed').length
    },
    alarms: {
      active: as.filter(a => a.status === 'active').length,
      critical: as.filter(a => a.status === 'active' && a.level === 'critical').length
    }
  }
}

export function iso (ms) {
  const d = new Date(ms)
  if (Number.isNaN(d.getTime())) return ''
  return d.toISOString().replace('Z', '+00:00')
}
export function nowIso () { return iso(Date.now()) }
export function uid (prefix = '') {
  return prefix + Math.random().toString(36).slice(2, 10) + Date.now().toString(36).slice(-4)
}

async function refreshMap (mapId) {
  if (!mapId) return
  const [vehicles, tasks, alarms, ov] = await Promise.all([
    request('/vehicles', { query: { mapId } }),
    request('/tasks', { query: { mapId, limit: 200 } }),
    request('/alarms', { query: { mapId } }),
    request('/overview', { query: { mapId } })
  ])
  mergeVehicles(vehicles.data || [])
  mergeTasks(tasks.data || [])
  mergeAlarms(alarms.data || [])
  dataset.overview = ov.data
}

export async function bootstrap () {
  const dict = await loadDict()
  const first = MAPS[0]?.id
  if (first) await refreshMap(first)
  dataset.ready = true
  return dict
}

export async function loadMapData (mapId) {
  if (!mapId) return
  await refreshMap(mapId)
}

export { refreshMap }
