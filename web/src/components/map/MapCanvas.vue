<script setup>
import { ref, onMounted, onBeforeUnmount, watch, computed } from 'vue'
import { tasksById } from '../../live/data'
import { CN } from '../../live/maps'

const props = defineProps({
  graph: { type: Object, required: true },
  floorId: { type: Number, default: 2 },
  vehicles: { type: Array, default: () => [] },
  mode: { type: String, default: 'view' }, // view | edit
  tool: { type: String, default: 'select' },
  layers: { type: Object, default: () => ({ areas: true, edges: true, stations: true, locations: true, vehicles: true, congestion: true, alarms: true, elevators: true, grid: true, paths: true }) },
  selected: { type: Object, default: null },
  selectedVehicleId: { type: String, default: '' },
  linkFrom: { type: String, default: '' },
  focus: { type: Object, default: null },
  highlightVehicles: { type: Array, default: () => [] },
  showFps: { type: Boolean, default: true }
})
const emit = defineEmits(['pick', 'ground', 'connect', 'station-move', 'box', 'area', 'vehicle', 'fps', 'hover', 'zoom'])

const wrap = ref(null)
const canvas = ref(null)
let ctx = null
let W = 800
let H = 500
let dpr = 1
let raf = 0
let ro = null
// 静态图层离屏缓存：网格/区域/边/站点/库位/电梯只在视图或图变化时重绘，
// 每帧仅叠加车辆/拥堵/选中/HUD，保证 500 车场景的帧率稳定（UI-002 判据 1）。
const staticLayer = document.createElement('canvas')
let staticCtx = null
let staticKey = ''
const perfSamples = []

const view = { scale: 6, tx: 40, ty: 40 }
const pointer = { x: 0, y: 0, down: false, panning: false, dragging: null, box: null, moved: false, startX: 0, startY: 0 }
const hover = ref(null)
let spaceDown = false
let frames = 0
let lastFpsAt = performance.now()
const fps = ref(0)
const zoomLabel = ref(6)

const stationsOfFloor = computed(() => props.graph.stations.filter(s => s.floorId === props.floorId))
const stationById = computed(() => new Map(props.graph.stations.map(s => [s.stationId, s])))
const edgesOfFloor = computed(() => {
  const ids = new Set(stationsOfFloor.value.map(s => s.stationId))
  return props.graph.edges.filter(e => ids.has(e.fromStation) && ids.has(e.toStation))
})
const areasOfFloor = computed(() => props.graph.areas.filter(a => a.floorId === props.floorId))
const locationsOfFloor = computed(() => props.graph.locations.filter(l => l.floorId === props.floorId))
const vehiclesOfFloor = computed(() => props.vehicles.filter(v => (v.position?.floorId || 0) === props.floorId))

const COLORS = {
  bg: '#0b0f10',
  grid: 'rgba(120,142,146,0.075)',
  gridMajor: 'rgba(120,142,146,0.14)',
  text: '#93a1a6',
  main: 'rgba(163,182,186,0.46)',
  branch: 'rgba(126,145,150,0.26)',
  station: 'rgba(150,170,175,0.5)',
  locationFree: 'rgba(86,198,211,0.55)',
  locationOcc: 'rgba(229,161,58,0.8)',
  amber: '#e5a13a',
  red: '#e05a4e',
  cyan: '#56c6d3',
  green: '#6dbf8b',
  blue: '#6f9fe0',
  violet: '#a78bc8',
  gray: '#5c6a6f'
}
const AGV_COLORS = {
  work: '#6dbf8b', idle: '#56c6d3', charging: '#6f9fe0', offline: '#5c6a6f',
  error: '#e05a4e', manual: '#a78bc8', transition: '#e5a13a'
}
const AREA_STYLE = {
  normal: { fill: 'rgba(86,198,211,0.035)', line: 'rgba(86,198,211,0.20)', label: '#7fb9c0' },
  locking: { fill: 'rgba(229,161,58,0.075)', line: 'rgba(229,161,58,0.5)', label: '#e5a13a' },
  locked: { fill: 'rgba(224,90,78,0.075)', line: 'rgba(224,90,78,0.55)', label: '#e05a4e' },
  clearing: { fill: 'rgba(111,159,224,0.06)', line: 'rgba(111,159,224,0.42)', label: '#6f9fe0' },
  disabled: { fill: 'rgba(92,106,111,0.07)', line: 'rgba(92,106,111,0.45)', label: '#7c8a8f' }
}

function resize () {
  if (!wrap.value || !canvas.value) return
  const rect = wrap.value.getBoundingClientRect()
  W = Math.max(200, rect.width)
  H = Math.max(200, rect.height)
  dpr = Math.min(2, window.devicePixelRatio || 1)
  canvas.value.width = Math.floor(W * dpr)
  canvas.value.height = Math.floor(H * dpr)
  canvas.value.style.width = W + 'px'
  canvas.value.style.height = H + 'px'
  ctx = canvas.value.getContext('2d')
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
  requestAnimationFrame(fit)
}

function fit () {
  const sts = stationsOfFloor.value
  if (!sts.length) return
  const xs = sts.map(s => s.x); const ys = sts.map(s => s.y)
  const minX = Math.min(...xs) - 8; const maxX = Math.max(...xs) + 8
  const minY = Math.min(...ys) - 8; const maxY = Math.max(...ys) + 8
  const scale = Math.min((W - 60) / (maxX - minX), (H - 56) / (maxY - minY))
  view.scale = scale
  const mapW = (maxX - minX) * scale
  const mapH = (maxY - minY) * scale
  view.tx = (W - mapW) / 2 - minX * scale
  view.ty = H / 2 - mapH / 2 - minY * scale
  zoomLabel.value = Math.round(scale * 10) / 10
  emit('zoom', zoomLabel.value)
}

function sx (x) { return x * view.scale + view.tx }
function sy (y) { return H - (y * view.scale + view.ty) }
function wx (px) { return (px - view.tx) / view.scale }
function wy (py) { return (H - py - view.ty) / view.scale }

let dragStation = null
let dragStartWorld = null

function hitTest (px, py) {
  // 车辆优先级最高（仅视图模式）
  if (props.mode === 'view' && props.layers.vehicles) {
    let best = null; let bestD = 14
    vehiclesOfFloor.value.forEach(v => {
      const d = Math.hypot(sx(v._rx ?? v.position.x) - px, sy(v._ry ?? v.position.y) - py)
      if (d < bestD) { bestD = d; best = v }
    })
    if (best) return { type: 'vehicle', id: best.id, item: best }
  }
  // 站点 / 库位
  let bestStation = null; let bestD = props.mode === 'edit' ? 12 : 9
  stationsOfFloor.value.forEach(s => {
    const d = Math.hypot(sx(s.x) - px, sy(s.y) - py)
    if (d < bestD) { bestD = d; bestStation = s }
  })
  if (bestStation) {
    const loc = props.graph.locations.find(l => l.stationId === bestStation.stationId)
    return { type: 'station', id: bestStation.stationId, item: bestStation, location: loc || null }
  }
  // 边
  const wxr = wx(px); const wyr = wy(py)
  for (const e of edgesOfFloor.value) {
    const a = props.graph.stations.find(s => s.stationId === e.fromStation)
    const b = props.graph.stations.find(s => s.stationId === e.toStation)
    if (!a || !b) continue
    if (distToSegment(wxr, wyr, a.x, a.y, b.x, b.y) < 1.1) return { type: 'edge', id: e.edgeId, item: e }
  }
  // 区域
  for (const a of areasOfFloor.value) {
    const poly = a.boundary
    const inside = wxr >= poly[0][0] && wxr <= poly[1][0] && wyr >= poly[0][1] && wyr <= poly[2][1]
    if (inside) return { type: 'area', id: a.areaId, item: a }
  }
  return null
}

function distToSegment (px, py, x1, y1, x2, y2) {
  const dx = x2 - x1; const dy = y2 - y1
  const len = dx * dx + dy * dy
  let t = len ? ((px - x1) * dx + (py - y1) * dy) / len : 0
  t = Math.max(0, Math.min(1, t))
  return Math.hypot(px - (x1 + t * dx), py - (y1 + t * dy))
}

/* ---------------- 绘制 ---------------- */
function staticSignature () {
  const l = props.layers
  return [
    W, H, dpr, props.floorId, view.scale.toFixed(4), view.tx.toFixed(2), view.ty.toFixed(2),
    props.graph.mapId, props.graph.version, props.graph.draftVersion,
    stationsOfFloor.value.length, edgesOfFloor.value.length, areasOfFloor.value.length, locationsOfFloor.value.length,
    l.grid ? 1 : 0, l.areas ? 1 : 0, l.edges ? 1 : 0, l.stations ? 1 : 0, l.locations ? 1 : 0, l.elevators ? 1 : 0,
    areasOfFloor.value.map(a => a.areaId + a.state).join(','),
    (props.graph.elevators || []).map(e => e.id + e.state + e.phase + e.currentFloor + e.doorState + e.direction + e.commState).join(',')
  ].join('|')
}

function renderStatic () {
  if (!staticCtx) staticCtx = staticLayer.getContext('2d')
  staticLayer.width = Math.floor(W * dpr)
  staticLayer.height = Math.floor(H * dpr)
  staticCtx.setTransform(dpr, 0, 0, dpr, 0, 0)
  const prev = ctx
  ctx = staticCtx
  ctx.clearRect(0, 0, W, H)
  ctx.fillStyle = COLORS.bg
  ctx.fillRect(0, 0, W, H)
  if (props.layers.grid) drawGrid()
  if (props.layers.areas) drawAreas()
  if (props.layers.edges) drawEdges()
  if (props.layers.locations) drawLocations()
  if (props.layers.stations) drawStations()
  if (props.layers.elevators) drawElevators()
  ctx = prev
  staticKey = staticSignature()
}

let drawMsSum = 0
let drawMsCount = 0

function draw () {
  if (!ctx) return
  if (document.hidden) { raf = requestAnimationFrame(draw); return }
  const t0 = performance.now()
  ctx.clearRect(0, 0, W, H)
  ctx.fillStyle = COLORS.bg
  ctx.fillRect(0, 0, W, H)

  const sig = staticSignature()
  if (sig !== staticKey) renderStatic()
  if (staticLayer.width) ctx.drawImage(staticLayer, 0, 0, W, H)

  if (props.layers.congestion) drawCongestion()
  if (props.layers.paths && props.selectedVehicleId) drawRoute()
  if (props.layers.vehicles) drawVehicles()
  if (props.layers.alarms) drawAlarms()
  drawSelection()
  if (props.linkFrom) drawLinkPreview()
  if (pointer.box) drawBox()
  drawHud()

  frames++
  drawMsSum += performance.now() - t0
  drawMsCount++
  const now = performance.now()
  if (now - lastFpsAt > 600) {
    fps.value = Math.round((frames * 1000) / (now - lastFpsAt))
    frames = 0
    lastFpsAt = now
    perfSamples.push({ at: Date.now(), fps: fps.value, vehicles: vehiclesOfFloor.value.length })
    if (perfSamples.length > 240) perfSamples.shift()
    emit('fps', fps.value)
  }
  raf = requestAnimationFrame(draw)
}

function drawGrid () {
  const step = view.scale > 4 ? 10 : 20
  const x0 = Math.floor(wx(0) / step) * step
  const y0 = Math.floor(wy(H) / step) * step
  const x1 = wx(W); const y1 = wy(0)
  ctx.lineWidth = 1
  ctx.font = '9px "IBM Plex Mono", sans-serif'
  for (let x = x0; x <= x1; x += step) {
    ctx.strokeStyle = x % 50 === 0 ? COLORS.gridMajor : COLORS.grid
    ctx.beginPath(); ctx.moveTo(sx(x), 0); ctx.lineTo(sx(x), H); ctx.stroke()
    if (x % 20 === 0) {
      ctx.fillStyle = 'rgba(120,142,146,0.35)'
      ctx.fillText(`${x}m`, sx(x) + 3, H - 6)
    }
  }
  for (let y = y0; y <= y1; y += step) {
    ctx.strokeStyle = y % 50 === 0 ? COLORS.gridMajor : COLORS.grid
    ctx.beginPath(); ctx.moveTo(0, sy(y)); ctx.lineTo(W, sy(y)); ctx.stroke()
    if (y % 20 === 0) {
      ctx.fillStyle = 'rgba(120,142,146,0.32)'
      ctx.fillText(`${y}m`, 4, sy(y) - 3)
    }
  }
}

function drawAreas () {
  areasOfFloor.value.forEach(a => {
    const st = AREA_STYLE[a.state] || AREA_STYLE.normal
    const x1 = sx(a.boundary[0][0]); const y1 = sy(a.boundary[2][1])
    const w = (a.boundary[1][0] - a.boundary[0][0]) * view.scale
    const h = (a.boundary[2][1] - a.boundary[0][1]) * view.scale
    ctx.fillStyle = st.fill
    ctx.fillRect(x1, y1, w, h)
    ctx.strokeStyle = st.line
    ctx.lineWidth = 1
    if (a.state === 'locking' || a.state === 'clearing') ctx.setLineDash([5, 4])
    ctx.strokeRect(x1 + 0.5, y1 + 0.5, w, h)
    ctx.setLineDash([])
    // 斜线纹理
    if (a.state === 'locked' || a.state === 'locking') {
      ctx.save()
      ctx.beginPath(); ctx.rect(x1, y1, w, h); ctx.clip()
      ctx.strokeStyle = a.state === 'locked' ? 'rgba(224,90,78,0.10)' : 'rgba(229,161,58,0.09)'
      for (let i = -h; i < w; i += 14) {
        ctx.beginPath(); ctx.moveTo(x1 + i, y1 + h); ctx.lineTo(x1 + i + h, y1); ctx.stroke()
      }
      ctx.restore()
    }
    const occ = vehiclesOfFloor.value.filter(v => v.position.areaId === a.areaId).length
    ctx.font = '600 10px "IBM Plex Mono", "Noto Sans SC", sans-serif'
    ctx.fillStyle = st.label
    const label = `${a.areaId} · ${CN.areaState[a.state] || a.state} · ${occ}/${a.capacity || '∞'}`
    ctx.fillText(label, x1 + 8, y1 + 14)
    ctx.font = '9px "IBM Plex Mono", "Noto Sans SC", sans-serif'
    ctx.fillStyle = 'rgba(147,161,166,0.55)'
    ctx.fillText(`${a.floorId}F ${a.name}`, x1 + 8, y1 + 26)
  })
}

function drawEdges () {
  const byId = stationById.value
  edgesOfFloor.value.forEach(e => {
    const a = byId.get(e.fromStation)
    const b = byId.get(e.toStation)
    if (!a || !b) return
    const isSel = props.selected?.type === 'edge' && props.selected.id === e.edgeId
    ctx.strokeStyle = isSel ? COLORS.amber : e.roadClass === 'main' ? COLORS.main : COLORS.branch
    ctx.lineWidth = isSel ? 3 : e.roadClass === 'main' ? 2.2 : 1.2
    if (e.roadClass === 'branch') ctx.setLineDash([])
    ctx.beginPath(); ctx.moveTo(sx(a.x), sy(a.y)); ctx.lineTo(sx(b.x), sy(b.y)); ctx.stroke()
    if (e.direction === 'oneway' && view.scale > 3.4) {
      const mx = (a.x + b.x) / 2; const my = (a.y + b.y) / 2
      const ang = Math.atan2(b.y - a.y, b.x - a.x)
      ctx.save()
      ctx.translate(sx(mx), sy(my)); ctx.rotate(-ang)
      ctx.fillStyle = 'rgba(163,182,186,0.5)'
      ctx.beginPath(); ctx.moveTo(4, 0); ctx.lineTo(-3, 3); ctx.lineTo(-3, -3); ctx.closePath(); ctx.fill()
      ctx.restore()
    }
  })
}

function drawCongestion () {
  const counts = new Map()
  props.vehicles.forEach(v => {
    if (!v._edgeId || v.status !== 'work') return
    counts.set(v._edgeId, (counts.get(v._edgeId) || 0) + 1)
  })
  let shown = 0
  const byId = stationById.value
  edgesOfFloor.value.forEach(e => {
    const c = counts.get(e.edgeId) || 0
    if (c < 10) return
    const a = byId.get(e.fromStation)
    const b = byId.get(e.toStation)
    if (!a || !b) return
    const level = c >= 16 ? 'high' : 'mid'
    ctx.strokeStyle = level === 'high' ? 'rgba(224,90,78,0.48)' : 'rgba(229,161,58,0.32)'
    ctx.lineWidth = level === 'high' ? 6 : 4
    ctx.lineCap = 'round'
    ctx.beginPath(); ctx.moveTo(sx(a.x), sy(a.y)); ctx.lineTo(sx(b.x), sy(b.y)); ctx.stroke()
    ctx.lineCap = 'butt'
    if (shown < 2 && view.scale > 2) {
      const mx = (a.x + b.x) / 2; const my = (a.y + b.y) / 2
      ctx.font = '9px "IBM Plex Mono", sans-serif'
      ctx.fillStyle = level === 'high' ? '#f0a49a' : '#e9c894'
      ctx.fillText(`${level === 'high' ? '拥堵' : '缓行'} ${c}`, sx(mx) + 5, sy(my) - 5)
      shown++
    }
  })
}

function drawStations () {
  stationsOfFloor.value.forEach(s => {
    const x = sx(s.x); const y = sy(s.y)
    const sel = props.selected?.type === 'station' && props.selected.id === s.stationId
    const scale = view.scale
    if (s.type === 'location') return
    if (s.type === 'elevator_hall') {
      ctx.strokeStyle = sel ? COLORS.amber : 'rgba(167,139,200,0.85)'
      ctx.lineWidth = 1.6
      ctx.strokeRect(x - 6, y - 6, 12, 12)
      ctx.fillStyle = 'rgba(167,139,200,0.12)'; ctx.fillRect(x - 6, y - 6, 12, 12)
      if (scale > 3) {
        ctx.font = '8px "IBM Plex Mono", sans-serif'
        ctx.fillStyle = 'rgba(200,180,225,0.9)'
        ctx.fillText('EV', x - 5, y + 3)
      }
      return
    }
    if (s.type === 'elevator_inside') {
      ctx.strokeStyle = 'rgba(167,139,200,0.5)'
      ctx.setLineDash([2, 2])
      ctx.strokeRect(x - 4, y - 4, 8, 8)
      ctx.setLineDash([])
      return
    }
    if (s.type === 'charger') {
      ctx.strokeStyle = sel ? COLORS.amber : COLORS.blue
      ctx.lineWidth = 1.5
      ctx.beginPath(); ctx.arc(x, y, 4.5, 0, Math.PI * 2); ctx.stroke()
      ctx.fillStyle = 'rgba(111,159,224,0.28)'; ctx.fill()
      return
    }
    if (s.type === 'standby') {
      ctx.strokeStyle = 'rgba(86,198,211,0.65)'
      ctx.beginPath(); ctx.arc(x, y, 4, 0, Math.PI * 2); ctx.stroke()
      return
    }
    if (s.type === 'handover') {
      ctx.strokeStyle = sel ? COLORS.amber : 'rgba(229,161,58,0.7)'
      ctx.beginPath(); ctx.moveTo(x, y - 5); ctx.lineTo(x + 5, y); ctx.lineTo(x, y + 5); ctx.lineTo(x - 5, y); ctx.closePath(); ctx.stroke()
      return
    }
    // normal / buffer / safe_park
    ctx.fillStyle = sel ? COLORS.amber : COLORS.station
    if (props.mode === 'edit' && scale > 3) {
      ctx.strokeStyle = sel ? COLORS.amber : 'rgba(163,182,186,0.55)'
      ctx.lineWidth = 1
      ctx.beginPath(); ctx.arc(x, y, 3.2, 0, Math.PI * 2); ctx.stroke()
      if (scale > 3.6) {
        ctx.font = '8px "IBM Plex Mono", sans-serif'
        ctx.fillStyle = 'rgba(147,161,166,0.6)'
        ctx.fillText(s.stationId, x + 6, y + 3)
      }
    } else {
      ctx.fillRect(x - 1.6, y - 1.6, 3.2, 3.2)
    }
    if (sel) {
      ctx.strokeStyle = COLORS.amber
      ctx.lineWidth = 1
      ctx.beginPath(); ctx.arc(x, y, 9, 0, Math.PI * 2); ctx.stroke()
    }
  })
}

function drawLocations () {
  const byId = stationById.value
  locationsOfFloor.value.forEach(l => {
    const st = byId.get(l.stationId)
    if (!st) return
    const x = sx(st.x); const y = sy(st.y)
    const occ = l.status === 'occupied'
    ctx.fillStyle = occ ? 'rgba(229,161,58,0.30)' : 'rgba(86,198,211,0.12)'
    ctx.strokeStyle = occ ? COLORS.locationOcc : COLORS.locationFree
    ctx.lineWidth = 1
    ctx.fillRect(x - 4, y - 4, 8, 8)
    ctx.strokeRect(x - 4, y - 4, 8, 8)
    if (view.scale > 9) {
      ctx.font = '7px "IBM Plex Mono", sans-serif'
      ctx.fillStyle = occ ? 'rgba(229,161,58,0.9)' : 'rgba(86,198,211,0.8)'
      ctx.fillText(l.locationId, x + 6, y + 2)
    }
  })
}

function drawElevators () {
  const evs = (props.graph.elevators || []).filter(e => e.servedFloors.includes(props.floorId))
  const byId = stationById.value
  evs.forEach(ev => {
    const hallId = ev.hallStations?.[props.floorId] || ev.hallStation
    const st = byId.get(hallId)
    if (!st || st.floorId !== props.floorId) return
    const x = sx(st.x) + 16; const y = sy(st.y) - 26
    const w = 62; const h = 22
    ctx.fillStyle = 'rgba(18,23,25,0.92)'
    ctx.strokeStyle = ev.commState === 'fault' ? 'rgba(224,90,78,0.7)' : 'rgba(167,139,200,0.55)'
    ctx.fillRect(x, y, w, h); ctx.strokeRect(x + 0.5, y + 0.5, w, h)
    ctx.font = '9px "IBM Plex Mono", sans-serif'
    ctx.fillStyle = ev.commState === 'fault' ? '#f0a49a' : '#c9b6de'
    ctx.fillText(`${ev.code} ${ev.currentFloor}F ${ev.direction === 'up' ? '↑' : ev.direction === 'down' ? '↓' : '·'}`, x + 5, y + 10)
    ctx.fillStyle = 'rgba(147,161,166,0.7)'
    ctx.fillText(`${ev.doorState} · ${ev.state}`, x + 5, y + 18)
  })
}

function drawVehicles () {
  const list = vehiclesOfFloor.value
  const showLabels = list.length <= 40
  // 按颜色/透明度合并为少量 Path2D 批次，避免 500 车逐台 save/rotate/fill 的调用开销。
  const groups = new Map()
  const marks = []
  list.forEach(v => {
    if (v._rx == null) { v._rx = v.position.x; v._ry = v.position.y; v._yaw = v.position.yaw || 0 }
    v._rx += (v.position.x - v._rx) * 0.14
    v._ry += (v.position.y - v._ry) * 0.14
    v._yaw = v.position.yaw || 0
    const x = sx(v._rx + Math.sin(v._yaw) * (v._lane || 0) * -1)
    const y = sy(v._ry + Math.cos(v._yaw) * (v._lane || 0))
    if (x < -20 || y < -20 || x > W + 20 || y > H + 20) return
    const col = AGV_COLORS[v.status] || COLORS.text
    const isSel = props.selectedVehicleId === v.id
    const isHi = props.highlightVehicles.includes(v.code)
    const hovered = props.mode === 'view' && !pointer.down && Math.hypot(x - pointer.x, y - pointer.y) < 7
    const alpha = v.status === 'offline' ? 0.4 : 0.88
    const key = col + alpha
    if (!groups.has(key)) groups.set(key, { col, alpha, items: [] })
    groups.get(key).items.push({ x, y, yaw: v._yaw, r: isSel ? 6.5 : hovered ? 5.2 : 3.2 })
    if (isSel || isHi) marks.push({ x, y, r: isSel ? 6.5 : 3.2, col: isHi ? COLORS.cyan : COLORS.amber })
    if (showLabels || isSel || isHi || hovered) {
      ctx.font = '9px "IBM Plex Mono", sans-serif'
      ctx.fillStyle = isSel ? COLORS.amber : 'rgba(203,216,219,0.72)'
      ctx.fillText(v.code, x + 7, y - 4)
      if (isSel && view.scale > 6) {
        ctx.fillStyle = 'rgba(120,138,143,0.7)'
        ctx.fillText(`${v.battery}%`, x + 7, y + 6)
      }
    }
  })
  groups.forEach(({ col, alpha, items }) => {
    ctx.fillStyle = col
    ctx.globalAlpha = alpha
    ctx.beginPath()
    items.forEach(({ x, y, yaw, r }) => {
      const c = Math.cos(-yaw); const s = Math.sin(-yaw)
      const p = (dx, dy) => [x + dx * c - dy * s, y + dx * s + dy * c]
      const a = p(r, 0); const b = p(-r * 0.75, r * 0.7); const d = p(-r * 0.4, 0); const e = p(-r * 0.75, -r * 0.7)
      ctx.moveTo(a[0], a[1]); ctx.lineTo(b[0], b[1]); ctx.lineTo(d[0], d[1]); ctx.lineTo(e[0], e[1]); ctx.closePath()
    })
    ctx.fill()
  })
  ctx.globalAlpha = 1
  marks.forEach(m => {
    ctx.strokeStyle = m.col
    ctx.lineWidth = 1.4
    ctx.beginPath(); ctx.arc(m.x, m.y, m.r + 4, 0, Math.PI * 2); ctx.stroke()
  })
}

function drawAlarms () {
  const active = (props.alarms || []).filter(a => a.status === 'active').slice(0, 8)
  const pulse = 0.5 + 0.5 * Math.sin(performance.now() / 320)
  active.forEach(a => {
    let x = null; let y = null
    if (a.objectType === 'vehicle') {
      const v = props.vehicles.find(v => v.code === a.objectId)
      if (v && v.position.floorId === props.floorId) { x = sx(v.position.x); y = sy(v.position.y) }
    } else if (a.objectType === 'elevator') {
      const ev = props.graph.elevators.find(e => a.objectId.includes(e.code) || a.title.includes(e.code))
      const hallId = ev && (ev.hallStations?.[props.floorId] || ev.hallStation)
      const st = hallId && props.graph.stations.find(s => s.stationId === hallId && s.floorId === props.floorId)
      if (st) { x = sx(st.x); y = sy(st.y) - 12 }
    }
    if (x == null) return
    const col = a.level === 'critical' ? COLORS.red : a.level === 'error' ? '#df7a3e' : COLORS.amber
    ctx.strokeStyle = col
    ctx.globalAlpha = 0.35 + pulse * 0.4
    ctx.lineWidth = 1.2
    ctx.beginPath(); ctx.arc(x, y, 12 + pulse * 5, 0, Math.PI * 2); ctx.stroke()
    ctx.globalAlpha = 1
    ctx.fillStyle = col
    ctx.beginPath(); ctx.moveTo(x, y - 8); ctx.lineTo(x + 6, y + 2); ctx.lineTo(x - 6, y + 2); ctx.closePath(); ctx.fill()
    ctx.fillStyle = '#0b0f10'
    ctx.font = '8px "IBM Plex Mono", sans-serif'
    ctx.fillText('!', x - 1.6, y + 1)
  })
}

function pathStations (fromId, toId) {
  const adj = new Map()
  stationsOfFloor.value.forEach(s => adj.set(s.stationId, []))
  edgesOfFloor.value.forEach(e => {
    adj.get(e.fromStation)?.push(e.toStation)
    if (e.direction === 'bidirectional') adj.get(e.toStation)?.push(e.fromStation)
  })
  const prev = new Map([[fromId, null]])
  const q = [fromId]
  while (q.length) {
    const cur = q.shift()
    if (cur === toId) break
    for (const n of adj.get(cur) || []) if (!prev.has(n)) { prev.set(n, cur); q.push(n) }
  }
  if (!prev.has(toId)) return []
  const out = []
  let cur = toId
  while (cur) { out.unshift(cur); cur = prev.get(cur) }
  return out
}

function drawRoute () {
  const v = props.vehicles.find(x => x.id === props.selectedVehicleId)
  if (!v) return
  const task = v.taskId ? tasksById.get(v.taskId) : null
  const target = task ? task.currentStation : null
  const fromStation = stationsOfFloor.value.reduce((best, s) => {
    const d = Math.hypot(s.x - v.position.x, s.y - v.position.y)
    return !best || d < best.d ? { s, d } : best
  }, null)
  if (!fromStation || !target) return
  const route = pathStations(fromStation.s.stationId, target)
  if (route.length < 2) return
  ctx.strokeStyle = 'rgba(86,198,211,0.85)'
  ctx.lineWidth = 2
  ctx.setLineDash([6, 5])
  ctx.lineDashOffset = -(performance.now() / 60) % 22
  ctx.beginPath()
  route.forEach((id, i) => {
    const s = props.graph.stations.find(x => x.stationId === id)
    if (!s) return
    const px = sx(s.x); const py = sy(s.y)
    i === 0 ? ctx.moveTo(px, py) : ctx.lineTo(px, py)
  })
  ctx.stroke()
  ctx.setLineDash([])
  const end = props.graph.stations.find(x => x.stationId === target)
  if (end) {
    ctx.strokeStyle = COLORS.cyan
    ctx.lineWidth = 1.5
    ctx.beginPath(); ctx.arc(sx(end.x), sy(end.y), 7, 0, Math.PI * 2); ctx.stroke()
  }
}

function drawSelection () {
  if (!props.selected) return
  const { type, id } = props.selected
  if (type === 'edge') {
    const e = props.graph.edges.find(x => x.edgeId === id)
    if (!e) return
    const a = props.graph.stations.find(s => s.stationId === e.fromStation)
    const b = props.graph.stations.find(s => s.stationId === e.toStation)
    if (!a || !b) return
    ctx.strokeStyle = COLORS.amber; ctx.lineWidth = 3
    ctx.beginPath(); ctx.moveTo(sx(a.x), sy(a.y)); ctx.lineTo(sx(b.x), sy(b.y)); ctx.stroke()
  }
  if (type === 'area') {
    const a = props.graph.areas.find(x => x.areaId === id && x.floorId === props.floorId)
    if (!a) return
    ctx.strokeStyle = COLORS.amber; ctx.lineWidth = 1.5; ctx.setLineDash([4, 3])
    ctx.strokeRect(sx(a.boundary[0][0]), sy(a.boundary[2][1]), (a.boundary[1][0] - a.boundary[0][0]) * view.scale, (a.boundary[2][1] - a.boundary[0][1]) * view.scale)
    ctx.setLineDash([])
  }
  if (type === 'location') {
    const l = props.graph.locations.find(x => x.locationId === id)
    const st = l && props.graph.stations.find(s => s.stationId === l.stationId)
    if (st) {
      ctx.strokeStyle = COLORS.amber; ctx.lineWidth = 1.5
      ctx.strokeRect(sx(st.x) - 7, sy(st.y) - 7, 14, 14)
    }
  }
}

function drawLinkPreview () {
  const from = props.graph.stations.find(s => s.stationId === props.linkFrom)
  if (!from) return
  ctx.strokeStyle = 'rgba(229,161,58,0.7)'; ctx.lineWidth = 1.2; ctx.setLineDash([5, 4])
  ctx.beginPath(); ctx.moveTo(sx(from.x), sy(from.y)); ctx.lineTo(pointer.x, pointer.y); ctx.stroke()
  ctx.setLineDash([])
  ctx.fillStyle = COLORS.amber
  ctx.beginPath(); ctx.arc(sx(from.x), sy(from.y), 5, 0, Math.PI * 2); ctx.stroke()
}

function drawBox () {
  const { x0, y0, x1, y1 } = pointer.box
  ctx.fillStyle = 'rgba(229,161,58,0.07)'
  ctx.strokeStyle = 'rgba(229,161,58,0.6)'
  ctx.lineWidth = 1
  ctx.fillRect(Math.min(x0, x1), Math.min(y0, y1), Math.abs(x1 - x0), Math.abs(y1 - y0))
  ctx.strokeRect(Math.min(x0, x1) + 0.5, Math.min(y0, y1) + 0.5, Math.abs(x1 - x0), Math.abs(y1 - y0))
}

function drawHud () {
  const scale = view.scale
  const barMeters = scale < 3 ? 20 : 10
  const barPx = barMeters * scale
  const x = 14; const y = 66
  ctx.strokeStyle = 'rgba(147,161,166,0.6)'; ctx.lineWidth = 1
  ctx.beginPath()
  ctx.moveTo(x, y - 4); ctx.lineTo(x, y); ctx.lineTo(x + barPx, y); ctx.lineTo(x + barPx, y - 4)
  ctx.stroke()
  ctx.font = '9px "IBM Plex Mono", sans-serif'
  ctx.fillStyle = 'rgba(147,161,166,0.8)'
  ctx.fillText(`${barMeters} m`, x + barPx / 2 - 10, y - 7)
  ctx.fillStyle = 'rgba(147,161,166,0.55)'
  ctx.fillText(`${props.floorId}F · ${stationsOfFloor.value.length} 站点 · ${vehiclesOfFloor.value.length} 车`, x, y - 18)
  // 指北针
  const nx = W - 26; const ny = 28
  ctx.strokeStyle = 'rgba(147,161,166,0.5)'
  ctx.beginPath(); ctx.arc(nx, ny, 12, 0, Math.PI * 2); ctx.stroke()
  ctx.fillStyle = COLORS.amber
  ctx.beginPath(); ctx.moveTo(nx, ny - 10); ctx.lineTo(nx + 4, ny + 4); ctx.lineTo(nx, ny + 1); ctx.lineTo(nx - 4, ny + 4); ctx.closePath(); ctx.fill()
  ctx.fillStyle = 'rgba(147,161,166,0.7)'
  ctx.font = '8px "IBM Plex Mono", sans-serif'
  ctx.fillText('N', nx - 2.5, ny + 22)
}

/* ---------------- 交互 ---------------- */
function onWheel (e) {
  e.preventDefault()
  const factor = e.deltaY > 0 ? 0.88 : 1.14
  const next = Math.min(26, Math.max(1.2, view.scale * factor))
  const k = next / view.scale
  const px = e.offsetX; const py = e.offsetY
  view.tx = px - (px - view.tx) * k
  view.ty = (H - py) - ((H - py) - view.ty) * k
  view.scale = next
  zoomLabel.value = Math.round(next * 10) / 10
  emit('zoom', zoomLabel.value)
}

function localPoint (e) {
  const r = canvas.value.getBoundingClientRect()
  return { x: e.clientX - r.left, y: e.clientY - r.top }
}

function onDown (e) {
  const p = localPoint(e)
  pointer.x = p.x; pointer.y = p.y
  pointer.down = true; pointer.moved = false
  pointer.startX = p.x; pointer.startY = p.y
  if (e.button === 1 || e.button === 2 || spaceDown || props.tool === 'pan') {
    pointer.panning = true
    pointer.panStart = { x: p.x, y: p.y, tx: view.tx, ty: view.ty }
    canvas.value.setPointerCapture(e.pointerId)
    return
  }
  const hit = hitTest(p.x, p.y)
  if (props.tool === 'area' && !hit) {
    pointer.box = { x0: p.x, y0: p.y, x1: p.x, y1: p.y, mode: 'area' }
    return
  }
  if (props.mode === 'edit' && props.tool === 'select' && hit?.type === 'station') {
    const st = hit.item
    dragStation = { id: st.stationId, x: st.x, y: st.y }
    dragStartWorld = { x: wx(p.x), y: wy(p.y) }
    canvas.value.setPointerCapture(e.pointerId)
    return
  }
  if (props.mode === 'edit' && props.tool === 'select' && !hit) {
    pointer.box = { x0: p.x, y0: p.y, x1: p.x, y1: p.y, mode: 'select' }
    return
  }
  emit('pick', hit)
}

function onMove (e) {
  const p = localPoint(e)
  pointer.x = p.x; pointer.y = p.y
  if (pointer.panning && pointer.panStart) {
    view.tx = pointer.panStart.tx + (p.x - pointer.panStart.x)
    view.ty = pointer.panStart.ty - (p.y - pointer.panStart.y)
    return
  }
  if (dragStation && dragStartWorld) {
    pointer.moved = true
    const nx = Math.round((wx(p.x)) * 2) / 2
    const ny = Math.round((wy(p.y)) * 2) / 2
    emit('station-move', { id: dragStation.id, x: nx, y: ny, live: true })
    return
  }
  if (pointer.box) {
    pointer.box.x1 = p.x; pointer.box.y1 = p.y
    if (Math.abs(p.x - pointer.box.x0) > 3) pointer.moved = true
    return
  }
  if (!pointer.down) {
    const hit = hitTest(p.x, p.y)
    hover.value = hit
    emit('hover', hit ? { type: hit.type, id: hit.id, x: p.x, y: p.y } : null)
    canvas.value.style.cursor = pointer.panning ? 'grabbing'
      : hit ? (props.tool === 'delete' ? 'crosshair' : props.mode === 'edit' ? 'pointer' : 'pointer') : (props.mode === 'edit' && props.tool !== 'select' ? 'crosshair' : 'default')
  }
}

function onUp (e) {
  const p = localPoint(e)
  if (pointer.panning) { pointer.panning = false; pointer.down = false; return }
  if (dragStation) {
    if (pointer.moved) emit('station-move', { id: dragStation.id, x: Math.round(wx(p.x) * 2) / 2, y: Math.round(wy(p.y) * 2) / 2, live: false })
    dragStation = null; dragStartWorld = null
    pointer.down = false
    return
  }
  if (pointer.box) {
    const box = pointer.box
    pointer.box = null
    if (box.mode === 'area') {
      const x1 = Math.min(wx(box.x0), wx(box.x1)); const x2 = Math.max(wx(box.x0), wx(box.x1))
      const y1 = Math.min(wy(box.y0), wy(box.y1)); const y2 = Math.max(wy(box.y0), wy(box.y1))
      if ((x2 - x1) > 3 && (y2 - y1) > 3) emit('area', { x1, y1, x2, y2 })
    } else {
      const ids = stationsOfFloor.value.filter(s => {
        const px = sx(s.x); const py = sy(s.y)
        return px >= Math.min(box.x0, box.x1) && px <= Math.max(box.x0, box.x1) && py >= Math.min(box.y0, box.y1) && py <= Math.max(box.y0, box.y1)
      }).map(s => s.stationId)
      if (ids.length) emit('box', ids)
    }
  }
  pointer.down = false
}

function onLeave () { pointer.panning = false; pointer.down = false; dragStation = null; pointer.box = null }

function onKey (e) {
  if (e.code === 'Space') { spaceDown = e.type === 'keydown'; if (e.type === 'keydown') e.preventDefault() }
}
function zoomBy (d) {
  const cx = W / 2; const cy = H / 2
  const next = Math.min(26, Math.max(1.2, view.scale * d))
  const k = next / view.scale
  view.tx = cx - (cx - view.tx) * k
  view.ty = (H - cy) - ((H - cy) - view.ty) * k
  view.scale = next
}

defineExpose({ fit, zoomBy, fps, hover, perfSummary })

function perfSummary (seconds = 60) {
  const cutoff = Date.now() - Math.max(1, seconds) * 1000
  const list = perfSamples.filter(s => s.at >= cutoff).map(s => s.fps)
  const drawAvg = drawMsCount ? Math.round((drawMsSum / drawMsCount) * 100) / 100 : 0
  drawMsSum = 0
  drawMsCount = 0
  if (!list.length) return { samples: 0, avg: 0, min: 0, max: 0, p95: 0, drawAvgMs: drawAvg, vehicles: vehiclesOfFloor.value.length }
  const sorted = [...list].sort((a, b) => a - b)
  return {
    samples: list.length,
    avg: Math.round(list.reduce((a, b) => a + b, 0) / list.length),
    min: sorted[0],
    max: sorted[sorted.length - 1],
    p95: sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * 0.95))],
    drawAvgMs: drawAvg,
    vehicles: vehiclesOfFloor.value.length
  }
}

onMounted(() => {
  resize()
  ro = new ResizeObserver(resize)
  ro.observe(wrap.value)
  window.addEventListener('keydown', onKey)
  window.addEventListener('keyup', onKey)
  window.addEventListener('resize', resize)
  setTimeout(() => { resize(); fit() }, 260)
  raf = requestAnimationFrame(draw)
  if (props.mode === 'view') {
    window.__rcsPerf = { summary: perfSummary, get fps () { return fps.value }, get samples () { return perfSamples.slice() } }
  }
})
onBeforeUnmount(() => {
  cancelAnimationFrame(raf)
  ro?.disconnect()
  window.removeEventListener('keydown', onKey)
  window.removeEventListener('keyup', onKey)
  window.removeEventListener('resize', resize)
  if (props.mode === 'view' && window.__rcsPerf?.summary === perfSummary) delete window.__rcsPerf
})

watch(() => [props.floorId, props.graph], () => { fit() }, { deep: false })
watch(() => props.focus, (f) => {
  if (!f) return
  view.scale = Math.max(view.scale, 7)
  view.tx = W / 2 - f.x * view.scale
  view.ty = H / 2 - f.y * view.scale
  zoomLabel.value = Math.round(view.scale * 10) / 10
  emit('zoom', zoomLabel.value)
})
</script>

<template>
  <div ref="wrap" class="map-wrap">
    <canvas
      ref="canvas"
      @wheel.prevent="onWheel"
      @pointerdown="onDown"
      @pointermove="onMove"
      @pointerup="onUp"
      @pointerleave="onLeave"
      @contextmenu.prevent
    />
    <div v-if="showFps" class="map-hud">
      <span class="fps" :class="{ low: fps < 25 }">{{ fps }} FPS</span>
      <span>{{ vehiclesOfFloor.length }} 台渲染</span>
      <span>缩放 {{ zoomLabel.toFixed(1) }}×</span>
    </div>
    <div v-if="hover" class="map-hover mono">
      {{ hover.type }} · {{ hover.id }}
    </div>
  </div>
</template>

<style scoped>
.map-wrap { position: relative; width: 100%; height: 100%; min-height: 0; overflow: hidden; background: #0b0f10; }
canvas { display: block; width: 100%; height: 100%; touch-action: none; }
.map-hud {
  position: absolute; right: 10px; bottom: 8px; display: flex; gap: 10px;
  font-family: var(--mono); font-size: 9px; color: var(--text-mute);
  background: rgba(10, 13, 14, 0.78); border: 1px solid var(--line-soft);
  padding: 3px 7px; pointer-events: none;
}
.map-hud .fps { color: var(--green); }
.map-hud .fps.low { color: var(--amber); }
.map-hover {
  position: absolute; left: 10px; top: 8px; font-size: 10px; color: var(--text-dim);
  background: rgba(10, 13, 14, 0.72); border: 1px solid var(--line-soft);
  padding: 3px 7px; pointer-events: none; max-width: 60%;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
</style>
