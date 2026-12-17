// 从原型（handoff/prototype）确定性生成演示种子数据 internal/seed/demo.json。
// 用法：node scripts/gen-demo.mjs /path/to/handoff/prototype/prototype
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { pathToFileURL } from 'node:url'

const src = process.argv[2]
if (!src) {
  console.error('usage: node scripts/gen-demo.mjs <prototype-dir>')
  process.exit(1)
}
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'rcs-gen-'))
for (const f of ['maps.js', 'data.js']) {
  let code = fs.readFileSync(path.join(src, 'src/mock', f), 'utf8')
  code = code.replaceAll("from './maps'", "from './maps.js'")
  fs.writeFileSync(path.join(tmp, f), code)
}
const mapsMod = await import(pathToFileURL(path.join(tmp, 'maps.js')).href)
const dataMod = await import(pathToFileURL(path.join(tmp, 'data.js')).href)

const { MAPS, SCENES, VEHICLE_TYPES, getGraph } = mapsMod
const { dataset, ALARM_RULES } = dataMod

const iso = (ms) => new Date(ms).toISOString().replace('Z', '+00:00')
const now = Date.now()
const graphs = {}
const stationIndex = {}
for (const m of MAPS) {
  const g = getGraph(m.id)
  graphs[m.id] = g
  stationIndex[m.id] = new Map(g.stations.map(s => [s.stationId, s]))
}
function nearestStation (mapId, floorId, x, y) {
  let best = null
  let bestD = Infinity
  for (const s of graphs[mapId].stations) {
    if (s.floorId !== floorId) continue
    const d = (s.x - x) ** 2 + (s.y - y) ** 2
    if (d < bestD) { bestD = d; best = s }
  }
  return best
}

const vehicles = dataset.vehicles.map(v => {
  const st = v.position.stationId
    ? stationIndex[v.mapId].get(v.position.stationId)
    : nearestStation(v.mapId, v.position.floorId, v.position.x, v.position.y)
  return {
    ...v,
    position: {
      ...v.position,
      stationId: st ? st.stationId : null,
      areaId: st ? st.areaId : v.position.areaId,
      at: iso(now - 1000)
    },
    lastHeartbeatAt: iso(now - 1000),
    updatedAt: iso(now - 1000)
  }
})
const vehicleByCode = new Map(vehicles.map(v => [v.code, v]))

// 只保留少量活跃任务用于演示闭环，其余活跃任务转为已完成，避免 7 天前的悬挂任务。
const activeCount = {}
const usedVehicles = new Set()
const tasks = []
for (const t of dataset.tasks) {
  const active = ['dispatch', 'load', 'unload'].includes(t.status)
  if (active) {
    activeCount[t.mapId] = (activeCount[t.mapId] || 0) + 1
    // 一个车辆最多保留一个活跃任务，避免演示时互相覆盖
    if (activeCount[t.mapId] > 10 || (t.vehicleCode && usedVehicles.has(t.vehicleCode))) {
      t.status = 'finished'
      t.finishedAt = iso(now - Math.floor(Math.random() * 36) * 3600_000)
      t.actions.forEach(a => { a.status = 'done' })
    } else if (t.vehicleCode) {
      usedVehicles.add(t.vehicleCode)
    }
  }
  if (t.status === 'finished' && !t.finishedAt) t.finishedAt = iso(now - 3600_000)
  if (['dispatch', 'load', 'unload'].includes(t.status)) {
    t.createdAt = iso(now - 180_000)
    t.dispatchedAt = iso(now - 150_000)
    t.startedAt = iso(now - 120_000)
    t.statusSeq = 4
    if (t.status === 'load') {
      t.actions[0].status = 'running'
      t.actions[0].startedAt = iso(now - 100_000)
      t.actions[1].status = 'pending'
    } else if (t.status === 'unload') {
      t.actions[0].status = 'done'
      t.actions[0].startedAt = iso(now - 160_000)
      t.actions[0].finishedAt = iso(now - 130_000)
      t.actions[1].status = 'running'
      t.actions[1].startedAt = iso(now - 90_000)
    } else {
      t.actions.forEach(a => { a.status = 'pending' })
    }
    if (t.vehicleCode && vehicleByCode.has(t.vehicleCode)) {
      const v = vehicleByCode.get(t.vehicleCode)
      v.status = 'work'
      const st = stationIndex[t.mapId].get(t.currentStation)
      if (st) {
        v.position = { x: st.x, y: st.y, yaw: st.yaw, floorId: st.floorId, stationId: st.stationId, areaId: st.areaId }
        console.log(`active task ${t.id} vehicle ${v.code} -> ${t.status} @${st.stationId}`)
      }
    }
  }
  const { _createdMs, ...rest } = t
  tasks.push(rest)
}

const alarms = dataset.alarms.map(a => ({ ...a }))
const out = {
  generatedAt: iso(now),
  maps: MAPS,
  scenes: SCENES.map(s => ({
    ...s,
    mapIds: MAPS.filter(m => m.sceneIds.includes(s.id)).map(m => m.id),
    areaIds: ['A1', 'A2', 'A3']
  })),
  vehicleTypes: VEHICLE_TYPES,
  graphs,
  vehicles,
  tasks,
  alarms,
  rules: ALARM_RULES
}
const target = path.resolve('internal/seed/demo.json')
fs.mkdirSync(path.dirname(target), { recursive: true })
fs.writeFileSync(target, JSON.stringify(out))
console.log('wrote', target, (fs.statSync(target).size / 1024 / 1024).toFixed(1) + 'MB',
  'vehicles', vehicles.length, 'tasks', tasks.length, 'alarms', alarms.length)
