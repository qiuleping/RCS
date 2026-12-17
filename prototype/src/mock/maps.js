// 地图与空间数据（对齐 data-model.md 3.1：map / map_floor / map_area / map_station / map_edge / map_location）
// 原型使用确定性伪随机，保证每次刷新同一张地图数据一致。

export const SITE = { id: 'site-sh-01', name: '华东一号仓（一部署一现场）', tz: 'Asia/Shanghai' }

export const MAPS = [
  { id: 'm1', code: 'WH-MAIN', name: '主仓 · 立体库', sceneIds: ['s1', 's3'], floors: 3, base: 0, vehicleCount: 500 },
  { id: 'm2', code: 'LINE-A', name: '线边配送 A 区', sceneIds: ['s2'], floors: 2, base: 1, vehicleCount: 34 },
  { id: 'm3', code: 'LINE-B', name: '线边配送 B 区', sceneIds: ['s2'], floors: 2, base: 2, vehicleCount: 22 },
  { id: 'm4', code: 'CROSS-1', name: '跨层转运通道', sceneIds: ['s3'], floors: 3, base: 3, vehicleCount: 16 },
  { id: 'm5', code: 'WH-COLD', name: '冷链库', sceneIds: ['s1'], floors: 1, base: 4, vehicleCount: 12 }
]

export const SCENES = [
  { id: 's1', code: 'inbound', name: '仓储出入库搬运', status: 'active', extClients: ['WMS-SH-01'] },
  { id: 's2', code: 'linefeed', name: '线边配送', status: 'active', extClients: ['MES-LINE-A'] },
  { id: 's3', code: 'transfer', name: '跨层转运', status: 'active', extClients: ['WMS-SH-01'] }
]

export const VEHICLE_TYPES = [
  { code: 'LIFT-1500', name: '顶升搬运车 1.5T', actions: ['load', 'unload', 'wait', 'standby', 'charge', 'scan'], maxSpeedMps: 1.8, payloadKg: 1500 },
  { code: 'TUG-800', name: '牵引车 800kg', actions: ['load', 'unload', 'wait', 'standby', 'charge', 'modify_token'], maxSpeedMps: 2.0, payloadKg: 800 },
  { code: 'TOW-3000', name: '重载车 3T', actions: ['load', 'unload', 'wait', 'standby', 'charge', 'weight'], maxSpeedMps: 1.4, payloadKg: 3000 }
]

// 状态枚举（唯一出处：GET /api/v1/dict/enums）
export const ENUMS = {
  taskStatus: ['wait', 'dispatch', 'load', 'unload', 'finished', 'finished_manual', 'failed', 'cancel'],
  taskType: ['wait', 'standby', 'load', 'unload', 'charge', 'scan', 'weight', 'modify_token', 'wait_count_down'],
  priority: ['high', 'normal', 'low', 'none'],
  agvStatus: ['manual', 'idle', 'work', 'charging', 'offline', 'error', 'transition'],
  locationStatus: ['free', 'occupied'],
  areaState: ['normal', 'locking', 'locked', 'clearing', 'disabled'],
  alarmLevel: ['info', 'warn', 'error', 'critical'],
  alarmStatus: ['active', 'acked', 'closed', 'suppressed'],
  elevatorPhase: ['call', 'door_open', 'enter_done', 'door_close', 'arrive', 'door_open_exit', 'exit_done'],
  elevatorCommState: ['online', 'offline', 'fault'],
  roadClass: ['main', 'branch'],
  stationType: ['normal', 'location', 'charger', 'standby', 'handover', 'elevator_hall', 'elevator_inside', 'buffer', 'safe_park'],
  resourceType: ['robot', 'door', 'charger', 'conveyor', 'elevator', 'location', 'station'],
  resourceAction: ['free', 'occupied', 'lock', 'release']
}

export const CN = {
  taskStatus: { wait: '等待', dispatch: '分派', load: '取货中', unload: '放货中', finished: '已完成', finished_manual: '人工完成', failed: '失败', cancel: '已取消' },
  taskType: { wait: '等待', standby: '待命', load: '取货', unload: '放货', charge: '充电', scan: '扫码', weight: '称重', modify_token: '改令牌', wait_count_down: '倒计时' },
  priority: { high: '高', normal: '普通', low: '低', none: '不分派' },
  agvStatus: { manual: '手动', idle: '空闲', work: '作业中', charging: '充电中', offline: '离线', error: '故障', transition: '过渡态' },
  areaState: { normal: '正常', locking: '封锁中', locked: '已封锁', clearing: '清场中', disabled: '停用' },
  alarmLevel: { info: '提示', warn: '警告', error: '错误', critical: '严重' },
  alarmStatus: { active: '未确认', acked: '已确认', closed: '已关闭', suppressed: '已屏蔽' },
  elevatorCommState: { online: '在线', offline: '离线', fault: '故障' },
  roadClass: { main: '主干道', branch: '分支线' },
  stationType: { normal: '普通站点', location: '库位站点', charger: '充电位', standby: '待命位', handover: '交接位', elevator_hall: '电梯厅', elevator_inside: '梯内停靠位', buffer: '缓存位', safe_park: '安全停靠' },
  resourceType: { robot: '机器人', door: '自动门', charger: '充电桩', conveyor: '滚筒线', elevator: '电梯', location: '库位', station: '站点' }
}

// 契约 v1.1 4.2.11：GET /dict/enums 的 data 为对象，键为字典名，值为 {value,label,order}[]
export const DICT = Object.fromEntries(Object.entries(ENUMS).map(([name, values]) => [
  name,
  values.map((value, i) => ({ value, label: CN[name]?.[value] || value, order: i + 1 }))
]))

/* ---------------- 确定性随机 ---------------- */
function rng(seed) {
  let s = seed * 9301 + 49297
  return () => {
    s = (s * 9301 + 49297) % 233280
    return s / 233280
  }
}

const AREA_DEFS = [
  { areaId: 'A1', name: 'A1 存取区', x1: 8, x2: 44, capacity: 24, capLarge: 180 },
  { areaId: 'A2', name: 'A2 缓存区', x1: 44, x2: 80, capacity: 30, capLarge: 200 },
  { areaId: 'A3', name: 'A3 出库区', x1: 80, x2: 116, capacity: 20, capLarge: 170 }
]
const AREA_STATE_BY_FLOOR = {
  1: { A1: 'normal', A2: 'normal', A3: 'disabled' },
  2: { A1: 'normal', A2: 'locking', A3: 'normal' },
  3: { A1: 'normal', A2: 'normal', A3: 'normal' }
}

const graphCache = new Map()

export function getGraph (mapId) {
  if (!graphCache.has(mapId)) graphCache.set(mapId, buildGraph(MAPS.find(m => m.id === mapId) || MAPS[0]))
  return graphCache.get(mapId)
}

function buildGraph (mapMeta) {
  const seed = 17 + mapMeta.base * 13
  const rand = rng(seed)
  const floors = []
  const areas = []
  const stations = []
  const edges = []
  const locations = []
  const elevators = [
    { id: `${mapMeta.code}-E1`, code: 'E1', servedFloors: [1, 2, 3].slice(0, mapMeta.floors), capacity: 1, currentFloor: 2, doorState: 'closed', direction: 'idle', state: 'idle', commState: 'online', phase: 'call', timeoutConfig: { call: 30, enter: 45, close: 15, arrive: 60 } },
    { id: `${mapMeta.code}-E2`, code: 'E2', servedFloors: [1, 3].slice(0, mapMeta.floors), capacity: 1, currentFloor: 1, doorState: 'open', direction: 'up', state: 'door_open', commState: 'fault', phase: 'door_open', timeoutConfig: { call: 30, enter: 45, close: 15, arrive: 60 } }
  ]

  for (let f = 1; f <= mapMeta.floors; f++) {
    floors.push({ floorId: f, name: `${f}F`, zIndex: f, originX: 0, originY: 0 })
    const jitter = (mapMeta.base * 3 + f) * 0.35
    AREA_DEFS.forEach(def => {
      areas.push({
        areaId: def.areaId,
        floorId: f,
        name: def.name,
        parentAreaId: null,
        capacity: mapMeta.vehicleCount > 100 ? def.capLarge : def.capacity,
        state: (AREA_STATE_BY_FLOOR[f] || {})[def.areaId] || 'normal',
        stateReason: (AREA_STATE_BY_FLOOR[f] || {})[def.areaId] === 'locking' ? '消防联动演练' : null,
        stateChangedBy: 'ops.wang',
        stateChangedAt: '2026-12-17T09:12:00.000+08:00',
        boundary: [
          [def.x1 + jitter, 10 + jitter],
          [def.x2 + jitter, 10 + jitter],
          [def.x2 + jitter, 72 + jitter],
          [def.x1 + jitter, 72 + jitter]
        ],
        allowedVehicleTypes: null
      })
    })

    // 主干道 3 条横向走廊，9 个站点
    const rows = [22, 40, 58]
    const xs = [12, 24, 36, 48, 60, 72, 84, 96, 108]
    rows.forEach((y, ri) => {
      xs.forEach((x, xi) => {
        stations.push({
          stationId: `S${f}-${ri + 1}${String(xi + 1).padStart(2, '0')}`,
          floorId: f,
          areaId: x < 44 ? 'A1' : x < 80 ? 'A2' : 'A3',
          type: 'normal',
          x: x + jitter,
          y: y + jitter,
          yaw: 0,
          elevatorId: null,
          attrs: {}
        })
      })
    })

    // 主干道边（横向）
    rows.forEach((_, ri) => {
      for (let i = 0; i < xs.length - 1; i++) {
        const from = `S${f}-${ri + 1}${String(i + 1).padStart(2, '0')}`
        const to = `S${f}-${ri + 1}${String(i + 2).padStart(2, '0')}`
        edges.push(makeEdge(`E${f}-M${ri + 1}${String(i + 1).padStart(2, '0')}`, from, to, 'bidirectional', 'main', 12, 1.6))
      }
    })

    // 分支竖线（x=24/60/96）连接三层走廊
    const branchXs = [24, 60, 96]
    branchXs.forEach((x, bi) => {
      const xi = xs.indexOf(x)
      for (let ri = 0; ri < rows.length - 1; ri++) {
        const from = `S${f}-${ri + 1}${String(xi + 1).padStart(2, '0')}`
        const to = `S${f}-${ri + 2}${String(xi + 1).padStart(2, '0')}`
        edges.push(makeEdge(`E${f}-B${bi + 1}${ri + 1}`, from, to, 'bidirectional', 'branch', 18, 1.0))
      }
    })

    // 库位支线：从走廊向内侧伸出 6m
    let locSeq = 0
    ;[0, 2].forEach((ri) => {
      ;[36, 48, 72, 84].forEach((x) => {
        if (x === 60) return
        const xi = xs.indexOf(x)
        const parentId = `S${f}-${ri + 1}${String(xi + 1).padStart(2, '0')}`
        const parent = stations.find(s => s.stationId === parentId)
        locSeq++
        const areaId = x < 44 ? 'A1' : x < 80 ? 'A2' : 'A3'
        const sid = `L${f}-${String(locSeq).padStart(3, '0')}`
        stations.push({
          stationId: sid, floorId: f, areaId, type: 'location',
          x: parent.x, y: parent.y + 6, yaw: Math.PI / 2, elevatorId: null, attrs: {}
        })
        edges.push(makeEdge(`E${f}-L${String(locSeq).padStart(3, '0')}`, parentId, sid, 'bidirectional', 'branch', 6, 1.0))
        const locId = `${areaId}-${String(locSeq).padStart(3, '0')}-01`
        locations.push({
          locationId: locId,
          stationId: sid,
          areaId,
          floorId: f,
          status: locSeq % 7 === 0 ? 'occupied' : 'free',
          lockReason: null,
          version: 3,
          updatedAt: '2026-12-17T10:12:00.000+08:00'
        })
        const locStation = stations.find(s => s.stationId === sid)
        locStation.locationId = locId
      })
    })

    // 电梯厅 + 梯内停靠位（E1 在 2F 走廊，E2 在 1F 走廊）
    const e1Station = stations.find(s => s.stationId === `S${f}-2${String(xs.indexOf(60) + 1).padStart(2, '0')}`)
    const e2Station = stations.find(s => s.stationId === `S${f}-1${String(xs.indexOf(96) + 1).padStart(2, '0')}`)
    ;[{ st: e1Station, ev: elevators[0] }, { st: e2Station, ev: elevators[1] }].forEach(({ st, ev }) => {
      if (!st) return
      st.type = 'elevator_hall'
      st.elevatorId = ev.id
      const insideId = `${st.stationId}-IN`
      stations.push({
        stationId: insideId, floorId: f, areaId: st.areaId, type: 'elevator_inside',
        x: st.x + 1.6, y: st.y + 1.6, yaw: 0, elevatorId: ev.id, attrs: {}
      })
      edges.push(makeEdge(`E${f}-${ev.code}-IN`, st.stationId, insideId, 'bidirectional', 'branch', 2.2, 0.6))
      ev.hallStation = st.stationId
      ev.insideStation = insideId
      ev.hallStations = ev.hallStations || {}
      ev.insideStations = ev.insideStations || {}
      ev.hallStations[f] = st.stationId
      ev.insideStations[f] = insideId
    })

    // 充电位 / 待命位 / 交接位
    const chargerStations = xs.filter((_, i) => i === 0).map(x => `S${f}-3${String(xs.indexOf(x) + 1).padStart(2, '0')}`)
    chargerStations.forEach((sid, i) => {
      const st = stations.find(s => s.stationId === sid)
      if (st) { st.type = 'charger'; st.attrs = { chargerCode: `CH-${f}${i + 1}` } }
    })
    const standby = stations.find(s => s.stationId === `S${f}-1${String(xs.indexOf(12) + 1).padStart(2, '0')}`)
    if (standby) standby.type = 'standby'
    const handover = stations.find(s => s.stationId === `S${f}-3${String(xs.indexOf(108) + 1).padStart(2, '0')}`)
    if (handover) handover.type = 'handover'
  }

  const mainEdges = edges.filter(e => e.roadClass === 'main')
  const branchEdges = edges.filter(e => e.roadClass === 'branch')
  const sum = list => list.reduce((a, e) => a + e.lengthM, 0)

  return {
    mapId: mapMeta.id,
    mapCode: mapMeta.code,
    version: 7,
    draftVersion: 0,
    floors,
    areas,
    stations,
    edges,
    locations,
    elevators,
    stats: {
      floorCount: floors.length,
      stationCount: stations.length,
      edgeCount: edges.length,
      areaCount: areas.length,
      locationCount: locations.length,
      mainLengthM: Math.round(sum(mainEdges)),
      branchLengthM: Math.round(sum(branchEdges)),
      mainStationCount: new Set(mainEdges.flatMap(e => [e.fromStation, e.toStation])).size
    }
  }
}

function makeEdge (edgeId, fromStation, toStation, direction, roadClass, lengthM, maxSpeed) {
  return {
    edgeId, fromStation, toStation, direction, lengthM,
    maxSpeed,
    roadClass,
    costWeight: roadClass === 'main' ? 1 : 1.25,
    allowedVehicleTypes: null,
    speedByType: { 'LIFT-1500': maxSpeed, 'TUG-800': maxSpeed + 0.2, 'TOW-3000': maxSpeed - 0.35 },
    attrs: {}
  }
}

export function areaOfPoint (graph, floorId, x, y) {
  return graph.areas.find(a => a.floorId === floorId && x >= a.boundary[0][0] && x <= a.boundary[1][0] && y >= a.boundary[0][1] && y <= a.boundary[2][1])
}
