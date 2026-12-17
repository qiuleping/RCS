// 字典与地图空间数据：启动时从 GET /api/v1/dict/enums 与 GET /maps/{id}/graph 拉取。
import { reactive } from 'vue'
import { request } from './http'

export const SITE = { id: 'site-sh-01', name: '华东一号仓（一部署一现场）', tz: 'Asia/Shanghai' }

export const MAPS = reactive([])
export const SCENES = reactive([])
export const VEHICLE_TYPES = reactive([])

export const ENUMS = reactive({
  taskStatus: [],
  taskType: [],
  priority: [],
  agvStatus: [],
  locationStatus: ['free', 'occupied'],
  areaState: [],
  alarmLevel: [],
  alarmStatus: [],
  elevatorPhase: [],
  elevatorCommState: ['online', 'offline', 'fault'],
  roadClass: ['main', 'branch'],
  stationType: [],
  resourceType: [],
  resourceAction: ['free', 'occupied', 'lock', 'release']
})

export const CN = reactive({
  taskStatus: {}, taskType: {}, priority: {}, agvStatus: {}, areaState: {},
  alarmLevel: {}, alarmStatus: {}, roadClass: {}, stationType: {}, resourceType: {}
})

const graphCache = new Map()
const loading = new Map()

export function getGraph (mapId) {
  if (!mapId) return emptyGraph('')
  if (!graphCache.has(mapId)) {
    const g = reactive(emptyGraph(mapId))
    graphCache.set(mapId, g)
    void loadGraph(mapId, g)
  }
  return graphCache.get(mapId)
}

export async function loadGraph (mapId, target = graphCache.get(mapId) || getGraph(mapId)) {
  if (loading.has(mapId)) return loading.get(mapId)
  const p = request(`/maps/${mapId}/graph`).then(res => {
    if (res?.data) {
      Object.assign(target, res.data)
      if (!target.stats || typeof target.stats !== 'object') target.stats = { stationCount: target.stations?.length || 0 }
    }
    return target
  }).catch(err => {
    console.warn('[rcs] 地图加载失败', mapId, err)
    return target
  }).finally(() => loading.delete(mapId))
  loading.set(mapId, p)
  return p
}

export async function loadDict () {
  const res = await request('/dict/enums')
  const d = res.data || {}
  replaceArray(MAPS, (d.maps || []).map(m => ({
    ...m,
    floors: m.floors || 1,
    sceneIds: (d.scenes || []).filter(s => (s.mapIds || []).includes(m.id)).map(s => s.id),
    vehicleCount: m.vehicleCount || 0
  })))
  replaceArray(SCENES, (d.scenes || []).map(s => ({ ...s, extClients: s.extClients || [] })))
  replaceArray(VEHICLE_TYPES, d.vehicleTypes || [])
  const enums = d.enums || {}
  // 契约 4.2.11 / C-09：对象键为字典名，值为 [{value,label,order}]；同时兼容旧后端的字符串数组。
  Object.keys(enums).forEach(key => {
    const raw = Array.isArray(enums[key]) ? enums[key] : []
    if (raw.length && typeof raw[0] === 'object') {
      if (!CN[key] || typeof CN[key] !== 'object') CN[key] = {}
      raw.sort((a, b) => (a.order || 0) - (b.order || 0))
      raw.forEach(item => { if (item?.value !== undefined) CN[key][item.value] = item.label || item.value })
      enums[key] = raw.map(item => item.value)
    }
  })
  // 契约 8.2：locked 为内部状态不对外，字典不接受该值（I-05）。
  if (Array.isArray(enums.locationStatus)) {
    enums.locationStatus = enums.locationStatus.filter(v => v !== 'locked')
  }
  Object.assign(ENUMS, enums)
  Object.assign(CN, d.cn || {})
  return d
}

function replaceArray (target, list) {
  target.splice(0, target.length, ...list)
}

function emptyGraph (mapId) {
  return {
    mapId, mapCode: '', version: 0, draftVersion: 0,
    floors: [], areas: [], stations: [], edges: [], locations: [], elevators: [],
    stats: { stationCount: 0, edgeCount: 0, areaCount: 0, locationCount: 0, mainLengthM: 0, branchLengthM: 0 }
  }
}

// 用于地图编辑拖拽时判断点所属区域（原型同源实现）。
export function areaOfPoint (graph, floorId, x, y) {
  const areas = (graph?.areas || []).filter(a => a.floorId === floorId && Array.isArray(a.boundary) && a.boundary.length >= 3)
  for (const a of areas) {
    if (pointInPolygon(x, y, a.boundary)) return a
  }
  return null
}

function pointInPolygon (x, y, poly) {
  let inside = false
  for (let i = 0, j = poly.length - 1; i < poly.length; j = i++) {
    const xi = poly[i][0]; const yi = poly[i][1]
    const xj = poly[j][0]; const yj = poly[j][1]
    const intersect = ((yi > y) !== (yj > y)) && (x < ((xj - xi) * (y - yi)) / ((yj - yi) || 1e-9) + xi)
    if (intersect) inside = !inside
  }
  return inside
}
