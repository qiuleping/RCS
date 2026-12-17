// 原型数据层：车辆 / 任务 / 告警 / 资源 / 地图版本
// 字段口径对齐 api-contract.md（BFF 4.2 各接口）与 data-model.md 表结构。
import { MAPS, SCENES, VEHICLE_TYPES, getGraph, areaOfPoint, CN } from './maps'

const HOUR = 3600 * 1000
const DAY = 24 * HOUR
export const CLIENT_IDS = ['WMS-SH-01', 'MES-LINE-A']
export const OPERATOR = 'ops.wang'

export function iso (ms) {
  const d = new Date(ms + 8 * HOUR)
  return d.toISOString().replace('Z', '+08:00')
}
export function nowIso () { return iso(Date.now()) }
export function uid (prefix = '') {
  const t = Date.now().toString(36).toUpperCase()
  const r = Math.random().toString(36).slice(2, 8).toUpperCase()
  return `${prefix}01H${t}${r}`
}

function rng (seed) {
  let s = seed
  return () => {
    s = (s * 16807) % 2147483647
    return (s - 1) / 2147483646
  }
}
const pick = (rand, arr) => arr[Math.floor(rand() * arr.length)]

/* ---------------- 车辆 ---------------- */
const STATUS_PLAN = [
  ['work', 0.61], ['idle', 0.19], ['charging', 0.06], ['transition', 0.04],
  ['manual', 0.03], ['error', 0.02], ['offline', 0.05]
]
function pickStatus (rand) {
  let r = rand()
  for (const [k, w] of STATUS_PLAN) { if ((r -= w) <= 0) return k }
  return 'idle'
}

function edgePoint (graph, edge, t) {
  const a = graph.stations.find(s => s.stationId === edge.fromStation)
  const b = graph.stations.find(s => s.stationId === edge.toStation)
  return {
    x: +(a.x + (b.x - a.x) * t).toFixed(2),
    y: +(a.y + (b.y - a.y) * t).toFixed(2),
    yaw: +(Math.atan2(b.y - a.y, b.x - a.x)).toFixed(3)
  }
}

function buildVehicles (mapMeta, rand) {
  const graph = getGraph(mapMeta.id)
  const list = []
  const floorSplit = mapMeta.id === 'm1' ? { 2: 480, 1: 12, 3: 8 } : null
  for (let i = 0; i < mapMeta.vehicleCount; i++) {
    const type = VEHICLE_TYPES[i % 3]
    let floorId
    if (floorSplit) {
      floorId = i < floorSplit[2] ? 2 : i < floorSplit[2] + floorSplit[1] ? 1 : 3
    } else {
      floorId = 1 + (i % mapMeta.floors)
    }
    const edges = graph.edges.filter(e => {
      const f = graph.stations.find(s => s.stationId === e.fromStation)
      return f && f.floorId === floorId
    })
    const edge = pick(rand, edges.length ? edges : graph.edges)
    const t = 0.1 + rand() * 0.8
    const p = edgePoint(graph, edge, t)
    const area = areaOfPoint(graph, floorId, p.x, p.y)
    const status = pickStatus(rand)
    const battery = status === 'charging' ? 30 + Math.floor(rand() * 45) : 18 + Math.floor(rand() * 80)
    const code = `AGV-${String(i + 1).padStart(3, '0')}`
    list.push({
      id: `veh-${mapMeta.code}-${String(i + 1).padStart(3, '0')}`,
      code,
      typeCode: type.code,
      typeName: type.name,
      mapId: mapMeta.id,
      mapCode: mapMeta.code,
      sceneId: mapMeta.sceneIds[i % mapMeta.sceneIds.length],
      homeAreaId: area ? area.areaId : 'A1',
      token: i % 5 === 0 ? 'TK-B' : 'TK-A',
      status,
      internalStatus: status === 'transition' ? 'WAIT_NAV' : status === 'error' ? 'ERR_BUMPER' : null,
      battery,
      position: {
        x: p.x, y: p.y, yaw: p.yaw, floorId,
        stationId: null, areaId: area ? area.areaId : 'A1', at: nowIso()
      },
      lastHeartbeatAt: status === 'offline' ? iso(Date.now() - 42 * 1000) : iso(Date.now() - Math.floor(rand() * 1200)),
      lifecycle: 'active',
      protocol: i % 7 === 0 ? 'private-http' : 'vda5050',
      protocolMeta: { vendor: i % 2 ? 'Zhongli' : 'Geek+', firmware: '3.2.1', serial: `SN${100000 + i}` },
      version: 12 + (i % 7),
      taskId: null,
      updatedAt: nowIso(),
      // 运行时字段（非契约字段，仅渲染/动画用）
      _edgeId: edge.edgeId,
      _t: t,
      _dir: rand() > 0.5 ? 1 : -1,
      _rx: p.x,
      _ry: p.y,
      _yaw: p.yaw,
      _lane: (rand() > 0.5 ? 1 : -1) * (0.35 + rand() * 0.55)
    })
  }
  return list
}

/* ---------------- 任务 ---------------- */
const WAIT_REASONS = [
  '无满足条件的车辆: MachineType=LIFT-1500',
  '等待区域容量: A2 已达 30/30',
  '等待电梯: E2 通信故障',
  '优先级 none, 暂不分派'
]

function stationPool (graph, floorId, wantLocation) {
  return graph.stations.filter(s => s.floorId === floorId && (wantLocation ? s.type === 'location' : s.type === 'normal'))
}

function buildTaskTimeline (task, rand) {
  const base = task._createdMs
  const path = []
  if (task.status === 'cancel') path.push('wait', 'cancel')
  else if (task.status === 'failed') path.push('wait', 'dispatch', task.type === 'unload' ? 'unload' : 'load', 'failed')
  else if (task.status === 'finished_manual') path.push('wait', 'dispatch', 'load', 'unload', 'finished_manual')
  else {
    const full = ['wait', 'dispatch', 'load', 'unload', 'finished']
    const idx = full.indexOf(task.status)
    path.push(...full.slice(0, idx < 0 ? 1 : idx + 1))
  }
  const sources = { wait: 'external', dispatch: 'system', load: 'vehicle', unload: 'vehicle', finished: 'vehicle', finished_manual: 'manual', failed: 'system', cancel: 'manual' }
  let at = base
  const timeline = []
  path.forEach((st, i) => {
    at += i === 0 ? 0 : (i === 1 ? 900 : 8_000 + Math.floor(rand() * 22_000))
    timeline.push({
      seq: i + 1,
      from: i === 0 ? null : path[i - 1],
      to: st,
      source: st === 'failed' ? 'system' : st === 'cancel' ? 'manual' : st === 'finished_manual' ? 'manual' : sources[st],
      operator: st === 'wait' ? task.clientId : st === 'finished_manual' ? OPERATOR : st === 'cancel' ? OPERATOR : st === 'dispatch' ? 'dispatch-default/v1' : task.vehicleCode || 'AGV',
      at: iso(at),
      reason: st === 'failed' ? (task.failReason || '车端上报取货失败: 货位空') : st === 'dispatch' ? 'vehicle assigned' : null
    })
  })
  return timeline
}

function buildTasks (mapMeta, vehicles, rand) {
  const graph = getGraph(mapMeta.id)
  const total = mapMeta.id === 'm1' ? 720 : mapMeta.vehicleCount * 3
  const list = []
  const statuses = [
    ['wait', 0.13], ['dispatch', 0.05], ['load', 0.1], ['unload', 0.09],
    ['finished', 0.51], ['finished_manual', 0.03], ['failed', 0.06], ['cancel', 0.03]
  ]
  const pickStatus = () => {
    let r = rand()
    for (const [k, w] of statuses) { if ((r -= w) <= 0) return k }
    return 'finished'
  }
  const workVehicles = vehicles.filter(v => v.status === 'work' || v.status === 'charging')
  for (let i = 0; i < total; i++) {
    const status = pickStatus()
    const type = rand() > 0.9 ? pick(rand, ['wait', 'standby', 'charge', 'scan', 'weight', 'modify_token', 'wait_count_down']) : (rand() > 0.5 ? 'load' : 'unload')
    const floor = 1 + Math.floor(rand() * mapMeta.floors)
    const poolA = stationPool(graph, floor, rand() > 0.6)
    const floorB = rand() > 0.86 ? 1 + ((floor) % mapMeta.floors) : floor
    const poolB = stationPool(graph, floorB, rand() > 0.6)
    const fromStation = pick(rand, poolA.length ? poolA : graph.stations.filter(s => s.floorId === floor))
    const toStation = pick(rand, poolB.length ? poolB : graph.stations.filter(s => s.floorId === floorB))
    const isActive = ['dispatch', 'load', 'unload'].includes(status)
    const vehicle = isActive ? pick(rand, workVehicles.length ? workVehicles : vehicles) : null
    const clientId = mapMeta.sceneIds.includes('s2') ? 'MES-LINE-A' : pick(rand, CLIENT_IDS)
    const createdAt = status === 'wait'
      ? Date.now() - Math.floor(rand() * 40 * 60 * 1000)
      : Date.now() - Math.floor(rand() * 7 * DAY)
    const task = {
      id: `018f${mapMeta.code.toLowerCase()}${String(i + 1).padStart(6, '0')}`,
      clientId,
      extTaskId: `${clientId.startsWith('WMS') ? 'WMS' : 'MES'}-T-${new Date(createdAt + 8 * HOUR).toISOString().slice(0, 10).replace(/-/g, '')}-${String(i + 1).padStart(4, '0')}`,
      sceneId: mapMeta.sceneIds[i % mapMeta.sceneIds.length],
      mapId: mapMeta.id,
      mapCode: mapMeta.code,
      type,
      priority: pick(rand, ['high', 'normal', 'normal', 'normal', 'low', 'none'].slice(0, status === 'wait' ? 6 : 5)),
      status,
      statusSeq: 1,
      vehicleId: vehicle ? vehicle.id : null,
      vehicleCode: vehicle ? vehicle.code : null,
      requestedVehicleCode: rand() > 0.92 ? 'AGV-014' : null,
      machineType: rand() > 0.7 ? pick(rand, VEHICLE_TYPES).code : null,
      token: rand() > 0.85 ? 'TK-B' : null,
      carrierNos: rand() > 0.6 ? [`TTV7-${String(i + 1).padStart(4, '0')}`] : [],
      origin: clientId.startsWith('WMS') ? 'external' : 'external',
      waitReason: status === 'wait' ? pick(rand, WAIT_REASONS) : null,
      failReason: status === 'failed' ? pick(rand, ['取货失败: 库位无货', '电梯 E2 通信故障超时', '车辆 AGV-014 离线']) : null,
      currentStation: status === 'wait' ? fromStation.stationId : status === 'load' ? fromStation.stationId : toStation.stationId,
      currentLayer: status === 'load' ? fromStation.floorId : toStation.floorId,
      createdAt: iso(createdAt),
      dispatchedAt: ['wait', 'cancel'].includes(status) ? null : iso(createdAt + 900),
      startedAt: ['wait', 'dispatch', 'cancel'].includes(status) ? null : iso(createdAt + 12_000),
      finishedAt: ['finished', 'finished_manual', 'failed', 'cancel'].includes(status) ? iso(createdAt + 4 * 60_000) : null,
      version: 1 + (i % 9),
      _createdMs: createdAt,
      actions: [
        {
          seq: 1, type, station: fromStation.stationId, layer: fromStation.floorId,
          status: ['wait', 'dispatch', 'cancel'].includes(status) ? 'pending' : ['load'].includes(status) ? 'running' : status === 'failed' ? 'failed' : 'done',
          params: { IsSave: true, StationInfos: { Approach: 'front' } },
          startedAt: ['wait', 'dispatch', 'cancel'].includes(status) ? null : iso(createdAt + 12_000),
          finishedAt: ['load', 'wait', 'dispatch', 'cancel', 'failed'].includes(status) ? null : iso(createdAt + 40_000)
        },
        {
          seq: 2, type: 'unload', station: toStation.stationId, layer: toStation.floorId,
          status: status === 'unload' ? 'running' : ['finished', 'finished_manual'].includes(status) ? 'done' : 'pending',
          params: {},
          startedAt: status === 'unload' ? iso(Date.now() - 16_000) : null,
          finishedAt: ['finished', 'finished_manual'].includes(status) ? iso(createdAt + 4 * 60_000) : null
        }
      ],
      resources: [],
      extPayload: {
        ReqId: `20261217-${String(i + 1).padStart(6, '0')}`,
        ClientId: clientId,
        Data: {
          Id: null,
          Priority: 'normal',
          MachineType: 'LIFT-1500',
          CarrierNo: `TTV7-${String(i + 1).padStart(4, '0')}`,
          Tasks: [
            { Type: 'load', Station: fromStation.stationId, Layer: fromStation.floorId, IsSave: true },
            { Type: 'unload', Station: toStation.stationId, Layer: toStation.floorId }
          ]
        }
      }
    }
    task.extPayload.Data.Id = task.extTaskId
    task.extPayload.Data.Priority = task.priority
    task.statusSeq = Math.max(1, task.actions.filter(a => a.startedAt).length + 1)
    task.timeline = buildTaskTimeline(task, rand)
    task.statusSeq = task.timeline.length
    if (['dispatch', 'load', 'unload'].includes(status)) {
      task.resources = [
        { type: 'station', id: task.currentStation, from: task.dispatchedAt, to: null },
        { type: 'edge', id: `E${task.currentLayer}-M101`, from: task.startedAt, to: null }
      ]
    } else if (['finished', 'finished_manual'].includes(status)) {
      task.resources = [
        { type: 'station', id: task.actions[1].station, from: task.dispatchedAt, to: task.finishedAt }
      ]
    }
    list.push(task)
    if (vehicle && !vehicle.taskId) {
      vehicle.taskId = task.id
      vehicle.status = 'work'
    }
  }
  return list
}

/* ---------------- 告警 ---------------- */
function buildAlarms (maps, vehicles, tasks, rand) {
  const templates = [
    { level: 'critical', objectType: 'elevator', title: '电梯 E2 通信中断', detail: '梯控心跳连续 3 次超时, 跨层任务已挂起' },
    { level: 'critical', objectType: 'vehicle', title: '车辆碰撞急停', detail: '前向避障触发急停, 任务已挂起' },
    { level: 'error', objectType: 'charger', title: '充电桩故障', detail: '充电桩 CH-21 上报故障码 E-104' },
    { level: 'error', objectType: 'task', title: '任务执行失败', detail: '取货失败: 库位无货' },
    { level: 'error', objectType: 'door', title: '自动门超时未开', detail: '开门指令 8s 未确认, 车辆已停车等待' },
    { level: 'warn', objectType: 'vehicle', title: '车辆电量低', detail: '电量低于强制充电阈值 20%' },
    { level: 'warn', objectType: 'conveyor', title: '资源长时间占用', detail: '滚筒线 CV-03 占用超过 600s 未释放' },
    { level: 'warn', objectType: 'conveyor', title: '线体响应超时', detail: '允许放货信号 5s 未返回' },
    { level: 'warn', objectType: 'task', title: '区域容量排队', detail: 'A2 区域已达容量上限, 3 个任务等待准入' },
    { level: 'info', objectType: 'vehicle', title: '车辆重连成功', detail: 'AGV-127 断连 12s 后恢复' },
    { level: 'info', objectType: 'ext_client', title: '地图发布回调完成', detail: 'WH-MAIN v7 热切换后外部系统状态回传成功' },
    { level: 'info', objectType: 'ext_client', title: '外部系统回调重试', detail: 'WMS-SH-01 回调第 2 次重试成功' }
  ]
  const channels = ['webhook-ops', 'webhook-wms']
  const list = []
  const activePlan = [
    ['critical', 'elevator', '地图 E2', 0],
    ['critical', 'vehicle', '车辆 AGV-014', 0],
    ['error', 'conveyor', '滚筒线 CV-03', 0],
    ['error', 'task', '任务', 0],
    ['warn', 'vehicle', '车辆 AGV-221', 0],
    ['warn', 'charger', '充电桩 CH-12', 0],
    ['warn', 'task', '区域 A2', 0],
    ['info', 'ext_client', 'WMS-SH-01', 0]
  ]
  activePlan.forEach(([level, objectType, objLabel, _], i) => {
    const tpl = templates.find(t => t.level === level && t.objectType === objectType) || templates.find(t => t.level === level)
    const v = vehicles[i * 37 % vehicles.length]
    const task = tasks[i * 11 % tasks.length]
    const objectId = objectType === 'vehicle' ? v.code : objectType === 'task' ? task.extTaskId : objectType === 'ext_client' ? 'WMS-SH-01' : `${objectType.toUpperCase()}-0${i + 1}`
    list.push({
      id: uid('alm-'),
      ruleId: `rule-${String((i % 8) + 1).padStart(3, '0')}`,
      level,
      objectType,
      objectId,
      objectLabel: objLabel,
      taskId: objectType === 'task' ? task.id : (i === 1 ? task.id : null),
      title: tpl.title,
      detail: tpl.detail,
      status: 'active',
      firstAt: iso(Date.now() - Math.floor(rand() * 26 * 60 * 1000) - 60_000),
      lastAt: iso(Date.now() - Math.floor(rand() * 90 * 1000)),
      count: 1 + Math.floor(rand() * 5),
      ackedBy: null,
      ackedAt: null,
      closedBy: null,
      closedAt: null,
      closeReason: null,
      mapId: 'm1',
      logs: [
        { action: 'raise', operator: 'system', at: iso(Date.now() - 5 * 60_000) },
        { action: 'notify', operator: 'system', at: iso(Date.now() - 5 * 60_000 + 800), detail: { channel: 'webhook-ops', state: 'sent' } }
      ],
      notify: [
        { channel: 'webhook-ops', type: 'webhook', state: i === 1 ? 'failed' : 'sent', attempts: i === 1 ? 3 : 1, lastError: i === 1 ? 'connect timeout 3000ms' : null, sentAt: iso(Date.now() - 4 * 60_000) }
      ]
    })
  })
  // 历史告警
  for (let i = 0; i < 46; i++) {
    const tpl = pick(rand, templates)
    const v = pick(rand, vehicles)
    const status = rand() > 0.22 ? 'closed' : rand() > 0.4 ? 'acked' : 'suppressed'
    const first = Date.now() - Math.floor(rand() * 13 * DAY)
    list.push({
      id: uid('alm-'),
      ruleId: `rule-${String((i % 8) + 1).padStart(3, '0')}`,
      level: tpl.level,
      objectType: tpl.objectType,
      objectId: tpl.objectType === 'vehicle' ? v.code : `${tpl.objectType.toUpperCase()}-${String(i + 3).padStart(2, '0')}`,
      objectLabel: tpl.objectType === 'vehicle' ? `车辆 ${v.code}` : tpl.objectType === 'task' ? '任务' : `${CN.resourceType[tpl.objectType] || tpl.objectType}`,
      taskId: tpl.objectType === 'task' ? pick(rand, tasks).id : null,
      title: tpl.title,
      detail: tpl.detail,
      status,
      firstAt: iso(first),
      lastAt: iso(first + Math.floor(rand() * 20 * 60_000)),
      count: 1 + Math.floor(rand() * 8),
      ackedBy: status === 'closed' ? 'ops.li' : status === 'acked' ? 'ops.wang' : null,
      ackedAt: status === 'closed' || status === 'acked' ? iso(first + 4 * 60_000) : null,
      closedBy: status === 'closed' ? 'ops.li' : null,
      closedAt: status === 'closed' ? iso(first + 26 * 60_000) : null,
      closeReason: status === 'closed' ? pick(rand, ['现场处理完成', '设备已恢复', '误报, 已确认']) : null,
      mapId: rand() > 0.4 ? 'm1' : pick(rand, maps).id,
      logs: [
        { action: 'raise', operator: 'system', at: iso(first) },
        ...(status !== 'active' ? [{ action: 'ack', operator: 'ops.wang', at: iso(first + 4 * 60_000) }] : []),
        ...(status === 'closed' ? [{ action: 'close', operator: 'ops.li', at: iso(first + 26 * 60_000), detail: { reason: '现场处理完成' } }] : []),
        ...(status === 'suppressed' ? [{ action: 'suppress', operator: 'ops.wang', at: iso(first + 60_000), detail: { seconds: 1800 } }] : [])
      ],
      notify: [{ channel: 'webhook-ops', type: 'webhook', state: 'sent', attempts: 1, lastError: null, sentAt: iso(first + 900) }]
    })
  }
  return list.sort((a, b) => b.lastAt.localeCompare(a.lastAt))
}

export const ALARM_RULES = [
  { id: 'rule-001', code: 'device_offline', name: '设备离线', metric: 'device_offline', operator: 'eq', threshold: 1, durationSec: 10, level: 'error', suppressSec: 300, escalateSec: 900, channels: ['webhook-ops'], isEnabled: true, scope: '全部设备' },
  { id: 'rule-002', code: 'heartbeat_latency', name: '心跳延迟升高', metric: 'heartbeat_latency', operator: 'gt', threshold: 800, durationSec: 30, level: 'warn', suppressSec: 600, escalateSec: null, channels: ['webhook-ops'], isEnabled: true, scope: '全部设备' },
  { id: 'rule-003', code: 'battery_force', name: '电量低于强制阈值', metric: 'battery', operator: 'lt', threshold: 20, durationSec: 0, level: 'warn', suppressSec: 1800, escalateSec: null, channels: ['webhook-ops'], isEnabled: true, scope: '车型 LIFT-1500' },
  { id: 'rule-004', code: 'resource_occupied_long', name: '资源超时占用', metric: 'resource_occupied', operator: 'gt', threshold: 600, durationSec: 0, level: 'warn', suppressSec: 900, escalateSec: null, channels: ['webhook-ops'], isEnabled: true, scope: '全部资源' },
  { id: 'rule-005', code: 'task_failed', name: '任务失败', metric: 'task_failed', operator: 'eq', threshold: 1, durationSec: 0, level: 'error', suppressSec: 60, escalateSec: 600, channels: ['webhook-ops', 'webhook-wms'], isEnabled: true, scope: '全部任务' },
  { id: 'rule-006', code: 'area_capacity_full', name: '区域容量满', metric: 'area_capacity', operator: 'eq', threshold: 100, durationSec: 15, level: 'warn', suppressSec: 600, escalateSec: null, channels: ['webhook-ops'], isEnabled: true, scope: '区域' },
  { id: 'rule-007', code: 'elevator_fault', name: '电梯故障', metric: 'elevator_fault', operator: 'eq', threshold: 1, durationSec: 0, level: 'critical', suppressSec: 120, escalateSec: 300, channels: ['webhook-ops'], isEnabled: true, scope: '全部电梯' },
  { id: 'rule-008', code: 'ext_callback_fail', name: '回调重试耗尽', metric: 'callback_failed', operator: 'eq', threshold: 8, durationSec: 0, level: 'error', suppressSec: 300, escalateSec: null, channels: ['webhook-wms'], isEnabled: false, scope: '外部系统' }
]

/* ---------------- 地图版本 ---------------- */
function buildVersions (mapMeta, graph) {
  const base = Date.now()
  return [
    { versionNo: 6, publishedBy: 'ops.li', publishedAt: iso(base - 32 * DAY), changeSummary: '新增 A3 出库区 12 个库位', validation: { blocking: 0, warnings: 3 }, stationCount: graph.stats.stationCount - 18, snapshotSha256: '6f2c…a91', current: false },
    { versionNo: 7, publishedBy: 'ops.wang', publishedAt: iso(base - 6 * DAY), changeSummary: '调整 2F 主干道限速与 E2 电梯厅位置', validation: { blocking: 0, warnings: 1 }, stationCount: graph.stats.stationCount, snapshotSha256: '9b71…3de', current: true },
    { versionNo: 8, publishedBy: '—', publishedAt: null, changeSummary: '草稿：新增 2F 分支巷道与 8 个库位', validation: { blocking: 2, warnings: 4 }, stationCount: graph.stats.stationCount + 8, snapshotSha256: null, current: false, draft: true }
  ]
}

/* ---------------- 组装 ---------------- */
function build () {
  const vehicles = []
  const tasks = []
  const versions = {}
  MAPS.forEach((m, idx) => {
    const rand = rng(1000 + idx * 977)
    const vs = buildVehicles(m, rand)
    vehicles.push(...vs)
    tasks.push(...buildTasks(m, vs, rand))
    versions[m.id] = buildVersions(m, getGraph(m.id))
  })
  const alarms = buildAlarms(MAPS, vehicles, tasks, rng(4242))
  const resources = []
  MAPS.forEach(m => {
    const g = getGraph(m.id)
    g.elevators.forEach(e => resources.push({ id: e.id, mapId: m.id, type: 'elevator', code: e.code, floorId: e.currentFloor, state: e.state, commState: e.commState, capacity: e.capacity, ref: e }))
    for (let i = 1; i <= 4; i++) resources.push({ id: `${m.code}-D${i}`, mapId: m.id, type: 'door', code: `DOOR-${i}`, floorId: i % m.floors + 1, state: i === 3 ? 'fault' : 'closed', commState: i === 3 ? 'fault' : 'online', capacity: 1 })
    for (let i = 1; i <= 6; i++) resources.push({ id: `${m.code}-CH${i}`, mapId: m.id, type: 'charger', code: `CH-${i}`, floorId: i % m.floors + 1, state: i === 2 ? 'charging' : i === 5 ? 'fault' : 'idle', commState: i === 5 ? 'offline' : 'online', capacity: 1 })
    for (let i = 1; i <= 4; i++) resources.push({ id: `${m.code}-CV${i}`, mapId: m.id, type: 'conveyor', code: `CV-${i}`, floorId: i % m.floors + 1, state: i === 3 ? 'waiting' : 'idle', commState: 'online', capacity: 1 })
  })
  return { vehicles, tasks, alarms, resources, versions }
}

export const dataset = build()
export const vehiclesById = new Map(dataset.vehicles.map(v => [v.id, v]))
export const tasksById = new Map(dataset.tasks.map(t => [t.id, t]))
export const alarmsById = new Map(dataset.alarms.map(a => [a.id, a]))

export function tasksOf (mapId) { return dataset.tasks.filter(t => t.mapId === mapId) }
export function vehiclesOf (mapId) { return dataset.vehicles.filter(v => v.mapId === mapId) }
export function alarmsOf (mapId) { return dataset.alarms.filter(a => a.mapId === mapId) }

export function overview (mapId) {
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
