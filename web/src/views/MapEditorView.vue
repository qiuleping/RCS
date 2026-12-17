<script setup>
import { ref, computed, onMounted, watch, nextTick } from 'vue'
import { useRouter, onBeforeRouteLeave } from 'vue-router'
import MapCanvas from '../components/map/MapCanvas.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import Drawer from '../components/Drawer.vue'
import Glyph from '../components/Glyph.vue'
import StatusPill from '../components/StatusPill.vue'
import { api, validateGraph } from '../live/api'
import { getGraph, CN, ENUMS, VEHICLE_TYPES } from '../live/maps'
import { app, currentMap, floors, fmtMs, pushToast, toastError, cn } from '../store'

const router = useRouter()
const draft = ref(null)
const savedJson = ref('')
const draftVersion = ref(0)
const tool = ref('select')
const selected = ref(null)
const linkFrom = ref('')
const undoStack = ref([])
const redoStack = ref([])
const validating = ref(false)
const validation = ref(null)
const publishing = ref(false)
const publishResult = ref(null)
const versions = ref([])
const tab = ref('props')
const batchIds = ref([])
const batchArea = ref('')
const batchType = ref('')
const batchVehicle = ref('')
const focus = ref(null)
const mapRef = ref(null)
const leaving = ref(null)
const confirm = ref({ open: false, kind: 'warn', title: '', text: '', confirmText: '确认', action: null })
const publishDialog = ref(false)
const versionNote = ref('')
const forcePublish = ref(false)
const selectedVehicle = ref(null)
const loadingDraft = ref(true)

const tools = [
  { key: 'select', label: '选择 / 移动', icon: 'target', hint: '拖拽站点移动，空白拖拽框选批量' },
  { key: 'main', label: '主干道', icon: 'route', hint: '依次点击两个站点生成主干道边（roadClass=main）' },
  { key: 'branch', label: '分支线', icon: 'route', hint: '依次点击两个站点生成分支边（roadClass=branch）' },
  { key: 'station', label: '站点', icon: 'plus', hint: '点击空白处新增站点（自动归属区域）' },
  { key: 'location', label: '库位', icon: 'resource', hint: '点击站点生成库位编码并绑定' },
  { key: 'area', label: '区域', icon: 'layers', hint: '拖拽绘制区域矩形' },
  { key: 'pan', label: '平移', icon: 'maximize', hint: '拖拽平移画布（空格键临时切换）' },
  { key: 'delete', label: '删除', icon: 'trash', hint: '点击站点/边/库位/区域删除（仅草稿）' }
]

const dirty = computed(() => draft.value && JSON.stringify(draft.value) !== savedJson.value)
const stats = computed(() => {
  if (!draft.value) return null
  const main = draft.value.edges.filter(e => e.roadClass === 'main')
  const branch = draft.value.edges.filter(e => e.roadClass === 'branch')
  const sum = l => Math.round(l.reduce((a, e) => a + e.lengthM, 0))
  return {
    stationCount: draft.value.stations.length,
    edgeCount: draft.value.edges.length,
    locationCount: draft.value.locations.length,
    areaCount: draft.value.areas.length,
    mainLengthM: sum(main),
    branchLengthM: sum(branch),
    mainStationCount: new Set(main.flatMap(e => [e.fromStation, e.toStation])).size
  }
})
const currentVersion = computed(() => versions.value.find(v => v.current)?.versionNo || '—')
const selectedStation = computed(() => selected.value?.type === 'station' ? draft.value.stations.find(s => s.stationId === selected.value.id) : null)
const selectedEdge = computed(() => selected.value?.type === 'edge' ? draft.value.edges.find(e => e.edgeId === selected.value.id) : null)
const selectedArea = computed(() => selected.value?.type === 'area' ? draft.value.areas.find(a => a.areaId === selected.value.id && a.floorId === app.floorId) : null)
const selectedLocation = computed(() => selected.value?.type === 'location' ? draft.value.locations.find(l => l.locationId === selected.value.id) : null)
const blockingCount = computed(() => validation.value?.blocking.length || 0)
const warningCount = computed(() => validation.value?.warnings.length || 0)
const canPublish = computed(() => validation.value && blockingCount.value === 0)

onMounted(async () => {
  await reload()
})

// FE-001：地图切换必须整图重载，禁止沿用上一张图的 draft（UI-001 / UI-006）。
watch(() => app.mapId, async (id, oldId) => {
  if (!id || id === oldId) return
  const discarded = dirty.value
  await reload(id)
  if (id !== app.mapId) return
  pushToast({
    kind: discarded ? 'warn' : 'info',
    title: `已切换到 ${currentMap.value.code}`,
    message: discarded ? '上一张地图的未保存草稿已丢弃，草稿/版本已按当前地图重载' : '草稿与版本已按当前地图重载',
    meta: `mapId=${id} · 编辑隔离（UI-006）`
  })
})

async function reload (mapId = app.mapId) {
  loadingDraft.value = true
  draft.value = null
  versions.value = []
  validation.value = null
  selected.value = null
  batchIds.value = []
  undoStack.value = []
  redoStack.value = []
  try {
    const [g, v] = await Promise.all([api.getMapGraph(mapId), api.listVersions(mapId)])
    // 请求期间再次切图时丢弃旧响应，避免旧图草稿覆盖新图。
    if (mapId !== app.mapId) return
    if (g.data?.mapId && g.data.mapId !== app.mapId) {
      throw new Error(`草稿 mapId=${g.data.mapId} 与当前地图 ${app.mapId} 不一致`)
    }
    const graph = g.data
    draft.value = graph
    draftVersion.value = graph.draftVersion || 0
    savedJson.value = JSON.stringify(graph)
    versions.value = v.data
    await nextTick()
    mapRef.value?.fit()
    setTimeout(() => mapRef.value?.fit(), 320)
  } catch (e) {
    if (mapId === app.mapId) toastError('地图草稿加载失败', e)
  } finally {
    if (mapId === app.mapId) loadingDraft.value = false
  }
}

function assertDraftTarget (action) {
  if (loadingDraft.value || !draft.value) {
    pushToast({ kind: 'warn', title: `无法${action}`, message: '地图草稿正在加载，请稍候' })
    return false
  }
  if (draft.value.mapId !== app.mapId) {
    pushToast({
      kind: 'err', title: `已阻断跨图${action}`,
      message: `草稿 mapId=${draft.value.mapId}，当前地图=${app.mapId}；正在重新加载当前地图草稿`,
      meta: 'FE-001 / UI-006 编辑隔离'
    })
    void reload()
    return false
  }
  return true
}

/* ---------------- 撤销 / 重做 ---------------- */
function pushUndo () {
  undoStack.value.push(JSON.stringify(draft.value))
  if (undoStack.value.length > 50) undoStack.value.shift()
  redoStack.value = []
}
function undo () {
  if (!undoStack.value.length) return
  redoStack.value.push(JSON.stringify(draft.value))
  draft.value = JSON.parse(undoStack.value.pop())
  selected.value = null
  batchIds.value = []
  pushToast({ kind: 'info', title: '已撤销', message: `剩余可撤销 ${undoStack.value.length} 步 / 上限 50（MAP-004 判据 2）`, timeout: 2200 })
}
function redo () {
  if (!redoStack.value.length) return
  undoStack.value.push(JSON.stringify(draft.value))
  draft.value = JSON.parse(redoStack.value.pop())
  selected.value = null
}

/* ---------------- 编辑操作 ---------------- */
function nextStationId (floorId) {
  let n = 1
  while (draft.value.stations.some(s => s.stationId === `S${floorId}-N${String(n).padStart(2, '0')}`)) n++
  return `S${floorId}-N${String(n).padStart(2, '0')}`
}
function pointInArea (x, y) {
  return draft.value.areas.find(a => a.floorId === app.floorId && x >= Math.min(a.boundary[0][0], a.boundary[2][0]) && x <= Math.max(a.boundary[0][0], a.boundary[2][0]) && y >= Math.min(a.boundary[0][1], a.boundary[2][1]) && y <= Math.max(a.boundary[0][1], a.boundary[2][1]))
}
function onGround (p) {
  if (tool.value !== 'station') return
  if (draft.value.stations.some(s => s.floorId === app.floorId && Math.hypot(s.x - p.x, s.y - p.y) < 1.6)) {
    pushToast({ kind: 'warn', title: '站点过近', message: '1.6m 内已有站点，已阻止新增（避免重复坐标）' })
    return
  }
  pushUndo()
  const area = pointInArea(p.x, p.y)
  const st = {
    stationId: nextStationId(app.floorId), floorId: app.floorId, areaId: area?.areaId || null,
    type: 'normal', x: Math.round(p.x * 2) / 2, y: Math.round(p.y * 2) / 2, yaw: 0, elevatorId: null, attrs: {}
  }
  draft.value.stations.push(st)
  selected.value = { type: 'station', id: st.stationId }
  tab.value = 'props'
}
function onPick (hit) {
  if (!hit) { selected.value = null; linkFrom.value = ''; return }
  if (tool.value === 'delete') { deleteTarget(hit); return }
  if (tool.value === 'main' || tool.value === 'branch') {
    if (hit.type !== 'station') return
    if (!linkFrom.value) { linkFrom.value = hit.id; selected.value = { type: 'station', id: hit.id } }
    else if (linkFrom.value === hit.id) { linkFrom.value = '' }
    else connect(linkFrom.value, hit.id)
    return
  }
  if (tool.value === 'location') {
    if (hit.type === 'station') addLocation(hit.item)
    return
  }
  selected.value = { type: hit.type, id: hit.id }
  tab.value = 'props'
  if (hit.type === 'vehicle') selectedVehicle.value = hit.item
}
function connect (from, to) {
  const a = draft.value.stations.find(s => s.stationId === from)
  const b = draft.value.stations.find(s => s.stationId === to)
  if (!a || !b) return
  if (a.floorId !== b.floorId) { pushToast({ kind: 'warn', title: '不支持跨层直接连边', message: '跨层必须经电梯厅—梯内停靠位（FLR-001）' }); linkFrom.value = ''; return }
  if (draft.value.edges.some(e => (e.fromStation === from && e.toStation === to) || (e.fromStation === to && e.toStation === from))) {
    pushToast({ kind: 'warn', title: '边已存在', message: '两端站点之间已有连接（校验项：重合边）' })
    linkFrom.value = ''
    return
  }
  pushUndo()
  let n = 1
  while (draft.value.edges.some(e => e.edgeId === `E${a.floorId}-N${String(n).padStart(3, '0')}`)) n++
  const length = Math.round(Math.hypot(b.x - a.x, b.y - a.y) * 10) / 10
  const roadClass = tool.value
  const edge = {
    edgeId: `E${a.floorId}-N${String(n).padStart(3, '0')}`,
    fromStation: from, toStation: to, direction: 'bidirectional', lengthM: length,
    maxSpeed: roadClass === 'main' ? 1.6 : 1.0, roadClass,
    costWeight: roadClass === 'main' ? 1 : 1.25,
    allowedVehicleTypes: null, speedByType: {}, attrs: {}
  }
  draft.value.edges.push(edge)
  selected.value = { type: 'edge', id: edge.edgeId }
  tab.value = 'props'
  pushToast({ kind: 'ok', title: `${cn('roadClass', roadClass)}已创建`, message: `${from} → ${to} · ${length}m`, timeout: 2600 })
  linkFrom.value = ''
}
function addLocation (station) {
  if (draft.value.locations.some(l => l.stationId === station.stationId)) {
    pushToast({ kind: 'warn', title: '站点已有库位', message: `${station.stationId} 已绑定库位（一站点一库位）` })
    return
  }
  pushUndo()
  const areaId = station.areaId || 'A1'
  const seq = String(draft.value.locations.filter(l => l.areaId === areaId).length + 1).padStart(3, '0')
  const locId = `${areaId}-${seq}-01`
  draft.value.locations.push({
    locationId: locId, stationId: station.stationId, areaId, floorId: station.floorId,
    status: 'free', lockReason: null, version: 0, updatedAt: new Date().toISOString()
  })
  const st = draft.value.stations.find(s => s.stationId === station.stationId)
  st.type = 'location'
  st.locationId = locId
  selected.value = { type: 'station', id: station.stationId }
  pushToast({ kind: 'ok', title: '库位已生成', message: `${locId} → ${station.stationId}`, timeout: 2600 })
}
function onArea (rect) {
  pushUndo()
  let n = 1
  while (draft.value.areas.some(a => a.areaId === `A${n + 3}`)) n++
  const area = {
    areaId: `A${n + 3}`, floorId: app.floorId, name: `新增区域 A${n + 3}`, parentAreaId: null,
    capacity: 20, state: 'normal', stateReason: null, stateChangedAt: null, stateChangedBy: null,
    boundary: [[rect.x1, rect.y1], [rect.x2, rect.y1], [rect.x2, rect.y2], [rect.x1, rect.y2]],
    allowedVehicleTypes: null
  }
  draft.value.areas.push(area)
  selected.value = { type: 'area', id: area.areaId }
  pushToast({ kind: 'ok', title: '区域已绘制', message: `${area.areaId} · 请设置容量与边界（校验会检查重叠）` })
}
function deleteTarget (hit) {
  pushUndo()
  if (hit.type === 'station') {
    const id = hit.id
    draft.value.stations = draft.value.stations.filter(s => s.stationId !== id)
    draft.value.edges = draft.value.edges.filter(e => e.fromStation !== id && e.toStation !== id)
    draft.value.locations = draft.value.locations.filter(l => l.stationId !== id)
    pushToast({ kind: 'ok', title: '站点已删除（草稿）', message: `${id} 及相关边/库位；已发布版本 v${currentVersion.value} 不受影响`, timeout: 2600 })
  } else if (hit.type === 'edge') {
    draft.value.edges = draft.value.edges.filter(e => e.edgeId !== hit.id)
    pushToast({ kind: 'ok', title: '边已删除（草稿）', message: hit.id, timeout: 2000 })
  } else if (hit.type === 'area') {
    draft.value.areas = draft.value.areas.filter(a => !(a.areaId === hit.id && a.floorId === app.floorId))
    pushToast({ kind: 'ok', title: '区域已删除（草稿）', message: hit.id, timeout: 2000 })
  }
  selected.value = null
}
let moveSnapshotTaken = false
function onStationMove ({ id, x, y, live }) {
  const st = draft.value.stations.find(s => s.stationId === id)
  if (!st) return
  if (live && !moveSnapshotTaken) { pushUndo(); moveSnapshotTaken = true }
  st.x = x; st.y = y
  selected.value = { type: 'station', id }
  if (!live) { moveSnapshotTaken = false }
}
function onBox (ids) {
  batchIds.value = ids
  selected.value = null
  tab.value = 'props'
  pushToast({ kind: 'info', title: `已框选 ${ids.length} 个站点`, message: '可在右侧批量修改区域 / 类型 / 通行车型（MAP-004 判据 3）', timeout: 2600 })
}
function applyBatch () {
  if (!batchIds.value.length) return
  const patch = {}
  if (batchArea.value) patch.areaId = batchArea.value
  if (batchType.value) patch.type = batchType.value
  if (batchVehicle.value) patch.allowedVehicleTypes = [batchVehicle.value]
  if (!Object.keys(patch).length) {
    pushToast({ kind: 'warn', title: '请选择要修改的字段' })
    return
  }
  pushUndo()
  const t0 = performance.now()
  batchIds.value.forEach(id => {
    const st = draft.value.stations.find(s => s.stationId === id)
    if (!st) return
    Object.assign(st, patch)
  })
  const ms = Math.round(performance.now() - t0)
  pushToast({ kind: 'ok', title: '批量修改已应用', message: `${batchIds.value.length} 个站点 · ${ms}ms（判据 ≤2s）`, meta: '单次事务提交草稿' })
}
function toggleAllowed (edge, type) {
  const list = new Set(edge.allowedVehicleTypes || [])
  list.has(type) ? list.delete(type) : list.add(type)
  return list.size ? [...list] : null
}
function updateStation (key, value) {
  const st = selectedStation.value
  if (!st) return
  pushUndo()
  st[key] = value
}
function updateEdge (key, value) {
  const e = selectedEdge.value
  if (!e) return
  pushUndo()
  e[key] = value
}
function updateArea (key, value) {
  const a = selectedArea.value
  if (!a) return
  pushUndo()
  a[key] = value
}

/* ---------------- 校验 ---------------- */
function normalizeIssue (i, kind) {
  const legacy = /^MAP-(\d{3})$/.exec(i.code || '')
  let code = i.code
  if (legacy) {
    const n = legacy[1].slice(-2)
    code = kind === 'blocking' ? `MAP-E${n}` : `MAP-W${n}`
  }
  if (!/^MAP-[EW]\d{2}$/.test(code || '')) code = kind === 'blocking' ? 'MAP-E00' : 'MAP-W00'
  const targetType = i.targetType || i.target?.type || ''
  const targetId = i.targetId || i.target?.id || ''
  return { ...i, code, kind, targetType, targetId, target: { type: targetType, id: targetId } }
}

async function runValidate () {
  if (!assertDraftTarget('校验')) return
  validating.value = true
  tab.value = 'validation'
  try {
    const res = await api.validateMap(app.mapId, draft.value)
    const d = res.data
    validation.value = {
      ...d,
      blocking: (d.blocking || []).map(x => normalizeIssue(x, 'blocking')),
      warnings: (d.warnings || []).map(x => normalizeIssue(x, 'warning'))
    }
    pushToast({ kind: blockingCount.value ? 'err' : 'ok', title: '静态校验完成', message: `阻断 ${blockingCount.value} · 警告 ${warningCount.value} · 耗时 ${d.costMs || 0}ms（判据 ≤10s）`, meta: `MAP-E/W 编码 · 扫描 ${d.scanned?.stations || 0} 站点 / ${d.scanned?.edges || 0} 边` })
  } catch (e) {
    toastError('静态校验失败', e)
  } finally { validating.value = false }
}
function locate (issue) {
  const target = issue.target || {}
  if (issue.floorId) app.floorId = issue.floorId
  selected.value = { type: target.type, id: target.id }
  tab.value = 'props'
  let x = null; let y = null
  if (target.type === 'station') { const s = draft.value.stations.find(s => s.stationId === target.id); if (s) { x = s.x; y = s.y } }
  if (target.type === 'edge') {
    const e = draft.value.edges.find(e => e.edgeId === target.id)
    const a = e && draft.value.stations.find(s => s.stationId === e.fromStation)
    const b = e && draft.value.stations.find(s => s.stationId === e.toStation)
    if (a && b) { x = (a.x + b.x) / 2; y = (a.y + b.y) / 2 }
  }
  if (target.type === 'area') {
    const a = draft.value.areas.find(a => a.areaId === target.id && a.floorId === app.floorId)
    if (a) { x = (a.boundary[0][0] + a.boundary[1][0]) / 2; y = (a.boundary[0][1] + a.boundary[2][1]) / 2 }
  }
  if (target.type === 'location') {
    const l = draft.value.locations.find(l => l.locationId === target.id)
    const s = l && draft.value.stations.find(s => s.stationId === l.stationId)
    if (s) { x = s.x; y = s.y }
  }
  if (x != null) focus.value = { x, y, nonce: Date.now() }
}

/* ---------------- 发布 / 版本 ---------------- */
async function openPublish () {
  if (!assertDraftTarget('发布')) return
  if (!validation.value) {
    await runValidate()
  }
  if (!validation.value) return
  if (draft.value.mapId !== app.mapId) {
    pushToast({ kind: 'err', title: '已阻断跨图发布', message: '当前草稿与所选地图不一致，请等待重载完成', meta: 'FE-001 / UI-006' })
    return
  }
  if (blockingCount.value) {
    pushToast({ kind: 'err', title: '存在阻断问题，禁止发布', message: `阻断 ${blockingCount.value} 项，请先在“校验”页定位修复` })
    tab.value = 'validation'
    return
  }
  versionNote.value = ''
  forcePublish.value = false
  publishDialog.value = true
}
async function doPublish () {
  if (!assertDraftTarget('发布')) {
    publishDialog.value = false
    return
  }
  if (dirty.value && !validation.value) {
    pushToast({ kind: 'warn', title: '草稿已变更', message: '发布前请重新执行静态校验' })
    return
  }
  publishing.value = true
  try {
    const res = await api.publishMap(app.mapId, { versionNote: versionNote.value, force: forcePublish.value, graph: draft.value })
    publishResult.value = res.data
    publishDialog.value = false
    if (typeof res.data.draftVersion === 'number') {
      draftVersion.value = res.data.draftVersion
      draft.value.draftVersion = res.data.draftVersion
    }
    savedJson.value = JSON.stringify(draft.value)
    const v = await api.listVersions(app.mapId)
    versions.value = v.data
    validation.value = null
    pushToast({ kind: 'ok', title: `地图已发布 v${res.data.versionNo}`, message: `受影响车辆 ${res.data.affectedVehicles} 台 · 任务 ${res.data.affectedTasks} 条 · ≤3s 生效`, meta: 'map.published → rcs-sched 热切换 + audit_log' })
  } catch (e) {
    if (e.code === 'RCS-3005' || (e.code === 'RCS-3002' && /警告/.test(e.message || ''))) {
      const n = e.detail?.warnings?.length || warningCount.value
      pushToast({
        kind: 'warn',
        title: `存在 ${n} 条警告，需确认后发布`,
        message: '勾选“已逐条确认警告”后以 force=true 重新提交；阻断级不可强制（RCS-3005）',
        meta: e.code === 'RCS-3005' ? 'RCS-3005' : '当前后端复用 RCS-3002（待 C-04 联调）'
      })
    } else if (e.code === 'RCS-3003') {
      pushToast({ kind: 'err', title: '存在阻断问题，禁止发布', message: e.message, meta: 'RCS-3003 · detail.blocking[]' })
    } else {
      toastError('发布失败', e)
    }
  } finally { publishing.value = false }
}
function askRollback (v) {
  if (!assertDraftTarget('回滚')) return
  confirm.value = {
    open: true, kind: 'danger', title: `回滚到 v${v.versionNo}`,
    text: `回滚后调度将立即使用 v${v.versionNo} 的不可变快照（MAP-003 判据 1）。当前运行版本 v${currentVersion.value} 的发布记录保留，回滚动作写审计。`,
    confirmText: '确认回滚',
    action: async () => {
      try {
        const mapId = app.mapId
        const res = await api.rollbackMap(mapId, v.versionNo)
        const list = await api.listVersions(mapId)
        if (mapId === app.mapId) versions.value = list.data
        confirm.value.open = false
        const vehicles = res.data?.affectedVehicles
        const tasks = res.data?.affectedTasks
        pushToast({
          kind: 'ok', title: `已回滚到 v${v.versionNo}`,
          message: vehicles == null ? '调度核心已切换快照，回执未返回受影响数量' : `调度核心已切换快照，受影响车辆 ${vehicles} 台${tasks == null ? '' : ` · 任务 ${tasks} 条`}已重规划`,
          meta: 'audit_log 已写入 · map.rollback'
        })
      } catch (e) {
        toastError('回滚失败', e)
      }
    }
  }
}
async function saveDraft () {
  if (!assertDraftTarget('保存')) return
  try {
    const res = await api.saveMapDraft(app.mapId, draft.value)
    draftVersion.value = res.data.draftVersion
    draft.value.draftVersion = res.data.draftVersion
    savedJson.value = JSON.stringify(draft.value)
    pushToast({ kind: 'ok', title: '草稿已保存', message: `draftVersion=${res.data.draftVersion} · 运行版本 v${currentVersion.value} 不受影响`, meta: 'PUT /maps/{id}/graph（乐观锁）' })
  } catch (e) {
    toastError('保存草稿失败', e)
  }
}
function exitEdit () {
  if (!dirty.value) { router.push('/monitor'); return }
  confirm.value = {
    open: true, kind: 'warn', title: '退出编辑模式',
    text: '当前草稿存在未保存修改。退出后未保存内容将丢失（已发布版本不受影响）。是否放弃修改并退出？',
    confirmText: '放弃并退出',
    action: () => { savedJson.value = JSON.stringify(draft.value); confirm.value.open = false; router.push('/monitor') }
  }
}
onBeforeRouteLeave((to, from, next) => {
  if (dirty.value) {
    leaving.value = to.fullPath
    confirm.value = {
      open: true, kind: 'warn', title: '离开地图编辑',
      text: '草稿有未保存修改，离开将丢失（UI-006 判据 3）。是否继续？',
      confirmText: '放弃并离开',
      action: () => { savedJson.value = JSON.stringify(draft.value); confirm.value.open = false; router.push(leaving.value) }
    }
    next(false)
  } else next()
})

const toolHint = computed(() => tools.find(t => t.key === tool.value)?.hint || '')
const issues = computed(() => validation.value ? [...validation.value.blocking.map(x => ({ ...x, level: 'blocking' })), ...validation.value.warnings.map(x => ({ ...x, level: 'warn' }))] : [])
</script>

<template>
  <div v-if="!draft" class="empty" style="height:100%;align-items:center;justify-content:center;display:flex;flex-direction:column;gap:8px">
    <span>{{ loadingDraft ? `正在加载 ${currentMap.code} 草稿与版本…` : '草稿加载失败' }}</span>
    <button v-if="!loadingDraft" class="btn sm" @click="reload()">重新加载</button>
  </div>
  <div v-if="draft" class="view">
    <!-- 编辑态横幅（UI-006） -->
    <div class="edit-banner">
      <Glyph name="alarm" :size="13" />
      <b>地图编辑模式</b>
      <span>草稿编辑不执行真实调度，已发布版本 v{{ currentVersion }} 保持运行 · 发布需二次确认并通过静态校验</span>
      <span class="right mono">{{ currentMap.code }} · draft v{{ draftVersion }}{{ dirty ? ' · 未保存' : ' · 已保存' }}</span>
    </div>

    <header class="view-hd" style="height:50px; flex-basis:50px">
      <div class="titles">
        <h1>地图编辑 <em>MAP EDITOR</em></h1>
        <span class="sub">{{ currentMap.name }} · {{ app.floorId }}F · {{ stats.stationCount }} 站点 / {{ stats.edgeCount }} 边 / {{ stats.locationCount }} 库位</span>
      </div>
      <div class="spacer" />
      <div class="flex" style="gap:4px">
        <button class="btn icon" :disabled="!undoStack.length" title="撤销 (Ctrl+Z)" @click="undo"><Glyph name="undo" :size="14" /></button>
        <button class="btn icon" :disabled="!redoStack.length" title="重做" @click="redo"><Glyph name="redo" :size="14" /></button>
        <button class="btn icon" title="适配窗口" @click="mapRef?.fit()"><Glyph name="maximize" :size="13" /></button>
        <span class="mono-xs" style="margin:0 6px">{{ undoStack.length }}/50</span>
      </div>
      <button class="btn" :disabled="validating" @click="runValidate">
        <span v-if="validating" class="spin" /><Glyph v-else name="check" :size="13" />校验
        <span v-if="validation" class="badge" :style="blockingCount ? 'background:rgba(224,90,78,.3)' : ''">{{ blockingCount }}/{{ warningCount }}</span>
      </button>
      <button class="btn" @click="saveDraft">保存草稿</button>
      <button class="btn primary" @click="openPublish"><Glyph name="upload" :size="13" />发布版本</button>
      <button class="btn" @click="exitEdit"><Glyph name="arrowleft" :size="12" />退出编辑</button>
    </header>

    <div class="view-bd" style="gap:8px; padding-top:8px">
      <div class="edit-body">
        <!-- 工具栏 -->
        <aside class="tool-col">
          <div class="panel corner" style="flex:0 0 auto">
            <div class="panel-hd">工具<span class="right mono-xs">{{ app.floorId }}F</span></div>
            <div class="tool-list">
              <button v-for="t in tools" :key="t.key" class="tool-btn" :class="{ active: tool === t.key, danger: t.key === 'delete' }" :title="t.hint" @click="tool = t.key; linkFrom = ''">
                <Glyph :name="t.icon" :size="15" />
                <span>{{ t.label }}</span>
              </button>
            </div>
          </div>
          <div class="panel" style="flex:0 0 auto">
            <div class="panel-hd">楼层</div>
            <div class="panel-bd">
              <div class="flex wrap" style="gap:4px">
                <button v-for="f in floors" :key="f.floorId" class="btn sm" :class="{ on: app.floorId === f.floorId }" @click="app.floorId = f.floorId">{{ f.name }}</button>
              </div>
              <div class="hair" style="margin:8px 0" />
              <div class="micro">主干 {{ stats.mainLengthM }}m · 分支 {{ stats.branchLengthM }}m</div>
              <div class="micro">主干站点 {{ stats.mainStationCount }} · 区域 {{ stats.areaCount }}</div>
            </div>
          </div>
          <div class="panel grow" style="min-height:0">
            <div class="panel-hd">操作提示</div>
            <div class="panel-bd">
              <div class="hint-box">{{ toolHint }}</div>
              <div v-if="linkFrom" class="warn-box" style="margin-top:8px">
                <Glyph name="route" :size="13" />
                <div>起点 <b class="mono">{{ linkFrom }}</b>，请点击第二个站点完成连边</div>
              </div>
              <div class="micro" style="margin-top:10px; line-height:1.8">
                空格 / 中键拖拽平移<br />
                滚轮缩放（1.2×–26×）<br />
                选择工具下拖拽站点可移动<br />
                选择工具空白框选可批量修改
              </div>
            </div>
          </div>
        </aside>

        <!-- 画布 -->
        <section class="panel corner canvas-panel">
          <MapCanvas
            ref="mapRef"
            :graph="draft"
            :floor-id="app.floorId"
            :vehicles="[]"
            :layers="{ areas: true, edges: true, stations: true, locations: true, vehicles: false, congestion: false, alarms: false, elevators: true, grid: true, paths: false }"
            mode="edit"
            :tool="tool"
            :selected="selected"
            :link-from="linkFrom"
            :focus="focus"
            :show-fps="false"
            @pick="onPick"
            @ground="onGround"
            @area="onArea"
            @box="onBox"
            @station-move="onStationMove"
          />
          <div class="canvas-status">
            <span class="chip" :class="tool === 'select' ? '' : 'amber'">{{ tools.find(t => t.key === tool)?.label }}</span>
            <span class="mono-xs">选中 {{ selected ? `${selected.type}:${selected.id}` : '无' }}</span>
            <span v-if="batchIds.length" class="chip amber">框选 {{ batchIds.length }} 站点</span>
            <span class="right mono-xs">按楼层隔离渲染 · 跨层仅经电梯</span>
          </div>
        </section>

        <!-- 右侧面板 -->
        <aside class="right-col">
          <div class="tabs">
            <button class="tab" :class="{ active: tab === 'props' }" @click="tab = 'props'">属性</button>
            <button class="tab" :class="{ active: tab === 'validation' }" @click="tab = 'validation'">
              校验<span v-if="validation" class="badge" :style="blockingCount ? 'background:rgba(224,90,78,.3)' : 'background:rgba(109,191,139,.25)'">{{ blockingCount }}</span>
            </button>
            <button class="tab" :class="{ active: tab === 'versions' }" @click="tab = 'versions'">版本</button>
            <button class="tab" :class="{ active: tab === 'stats' }" @click="tab = 'stats'">统计</button>
          </div>

          <div class="panel grow" style="min-height:0">
            <!-- 属性 -->
            <div v-if="tab === 'props'" class="panel-bd scroll" style="height:100%">
              <template v-if="batchIds.length">
                <div class="sec-title">批量编辑 {{ batchIds.length }} 个站点</div>
                <div class="col">
                  <div class="mono-xs">一次提交，判据 ≤2s（MAP-004 判据 3）</div>
                  <div class="field">
                    <label>归属区域</label>
                    <select v-model="batchArea" class="select">
                      <option value="">不修改</option>
                      <option v-for="a in draft.areas.filter(x => x.floorId === app.floorId)" :key="a.areaId" :value="a.areaId">{{ a.areaId }} · {{ a.name }}</option>
                    </select>
                  </div>
                  <div class="field">
                    <label>站点类型</label>
                    <select v-model="batchType" class="select">
                      <option value="">不修改</option>
                      <option v-for="t in ENUMS.stationType" :key="t" :value="t">{{ t }} · {{ cn('stationType', t) }}</option>
                    </select>
                  </div>
                  <div class="field">
                    <label>默认通行车型</label>
                    <select v-model="batchVehicle" class="select">
                      <option value="">不修改</option>
                      <option v-for="t in VEHICLE_TYPES" :key="t.code" :value="t.code">{{ t.code }} · {{ t.name }}</option>
                    </select>
                  </div>
                  <button class="btn primary sm" @click="applyBatch">应用批量修改</button>
                </div>
                <div class="hair" style="margin:10px 0" />
                <button class="btn sm" @click="batchIds = []">清除框选</button>
              </template>
              <template v-else-if="selectedStation">
                <div class="sec-title">站点属性</div>
                <div class="prop-grid">
                  <div class="field"><label>stationId</label><input class="input" :value="selectedStation.stationId" readonly /></div>
                  <div class="field"><label>楼层 floorId</label><input class="input" :value="selectedStation.floorId + 'F'" readonly /></div>
                  <div class="field"><label>类型 type</label>
                    <select class="select" :value="selectedStation.type" @change="updateStation('type', $event.target.value)">
                      <option v-for="t in ENUMS.stationType" :key="t" :value="t">{{ t }} · {{ cn('stationType', t) }}</option>
                    </select>
                  </div>
                  <div class="field"><label>区域 areaId</label>
                    <select class="select" :value="selectedStation.areaId || ''" @change="updateStation('areaId', $event.target.value || null)">
                      <option value="">未归属</option>
                      <option v-for="a in draft.areas.filter(x => x.floorId === selectedStation.floorId)" :key="a.areaId" :value="a.areaId">{{ a.areaId }}</option>
                    </select>
                  </div>
                  <div class="field"><label>X (m)</label><input class="input" type="number" step="0.5" :value="selectedStation.x" @change="updateStation('x', Number($event.target.value))" /></div>
                  <div class="field"><label>Y (m)</label><input class="input" type="number" step="0.5" :value="selectedStation.y" @change="updateStation('y', Number($event.target.value))" /></div>
                  <div class="field"><label>yaw (rad)</label><input class="input" type="number" step="0.001" :value="selectedStation.yaw ?? 0" @change="updateStation('yaw', Number($event.target.value))" /></div>
                  <div class="field"><label>绑定电梯</label>
                    <select class="select" :value="selectedStation.elevatorId || ''" @change="updateStation('elevatorId', $event.target.value || null)">
                      <option value="">未绑定</option>
                      <option v-for="e in draft.elevators" :key="e.id" :value="e.id">{{ e.code }} · {{ e.servedFloors.join('/') }}F</option>
                    </select>
                  </div>
                  <div v-if="draft.locations.find(l => l.stationId === selectedStation.stationId)" class="full">
                    <div class="k">绑定库位</div>
                    <div class="v mono">{{ draft.locations.find(l => l.stationId === selectedStation.stationId).locationId }}</div>
                  </div>
                </div>
                <div class="micro" style="margin-top:8px">库位一站点一库位；电梯厅必须绑电梯，否则阻断发布（MAP-006）。</div>
              </template>
              <template v-else-if="selectedEdge">
                <div class="sec-title">路径边属性</div>
                <div class="prop-grid">
                  <div class="field"><label>edgeId</label><input class="input" :value="selectedEdge.edgeId" readonly /></div>
                  <div class="field"><label>长度 lengthM</label><input class="input" :value="selectedEdge.lengthM + ' m'" readonly /></div>
                  <div class="field"><label>起点</label><input class="input" :value="selectedEdge.fromStation" readonly /></div>
                  <div class="field"><label>终点</label><input class="input" :value="selectedEdge.toStation" readonly /></div>
                  <div class="field"><label>方向 direction</label>
                    <select class="select" :value="selectedEdge.direction" @change="updateEdge('direction', $event.target.value)">
                      <option value="bidirectional">bidirectional</option>
                      <option value="oneway">oneway</option>
                    </select>
                  </div>
                  <div class="field"><label>道路等级</label>
                    <select class="select" :value="selectedEdge.roadClass" @change="updateEdge('roadClass', $event.target.value)">
                      <option value="main">main 主干道</option>
                      <option value="branch">branch 分支线</option>
                    </select>
                  </div>
                  <div class="field"><label>限速 m/s</label><input class="input" type="number" step="0.1" :value="selectedEdge.maxSpeed" @change="updateEdge('maxSpeed', Number($event.target.value))" /></div>
                  <div class="field"><label>代价权重</label><input class="input" type="number" step="0.1" :value="selectedEdge.costWeight" @change="updateEdge('costWeight', Number($event.target.value))" /></div>
                  <div class="full"><div class="k">通行车型 allowedVehicleTypes（MAP-011）</div>
                    <div class="flex wrap" style="gap:4px; margin-top:4px">
                      <button v-for="t in VEHICLE_TYPES" :key="t.code" class="btn sm" :class="{ on: (selectedEdge.allowedVehicleTypes || []).includes(t.code) }" @click="updateEdge('allowedVehicleTypes', toggleAllowed(selectedEdge, t.code))">{{ t.code }}</button>
                      <span class="micro">空 = 全部车型</span>
                    </div>
                  </div>
                </div>
              </template>
              <template v-else-if="selectedArea">
                <div class="sec-title">区域属性</div>
                <div class="prop-grid">
                  <div class="field"><label>areaId</label><input class="input" :value="selectedArea.areaId" readonly /></div>
                  <div class="field"><label>楼层</label><input class="input" :value="selectedArea.floorId + 'F'" readonly /></div>
                  <div class="field"><label>名称</label><input class="input" :value="selectedArea.name" @change="updateArea('name', $event.target.value)" /></div>
                  <div class="field"><label>容量 capacity</label><input class="input" type="number" min="0" :value="selectedArea.capacity" @change="updateArea('capacity', Number($event.target.value))" /></div>
                  <div class="field"><label>状态 state</label><input class="input" :value="selectedArea.state" readonly /></div>
                  <div class="field"><label>边界点数</label><input class="input" :value="selectedArea.boundary.length" readonly /></div>
                </div>
                <div class="micro" style="margin-top:8px">容量 0 = 不限；容量为 0 会产生“无法触发准入排队”警告。</div>
              </template>
              <template v-else-if="selectedLocation">
                <div class="sec-title">库位属性</div>
                <div class="prop-grid">
                  <div class="field"><label>locationId</label><input class="input" :value="selectedLocation.locationId" readonly /></div>
                  <div class="field"><label>站点</label><input class="input" :value="selectedLocation.stationId" readonly /></div>
                  <div class="field"><label>区域</label><input class="input" :value="selectedLocation.areaId" readonly /></div>
                  <div class="field"><label>状态</label><input class="input" :value="selectedLocation.status" readonly /></div>
                </div>
              </template>
              <div v-else class="empty">
                <b>未选中对象</b>
                点击地图上的站点 / 边 / 区域查看属性；或使用左侧工具建图。
              </div>
            </div>

            <!-- 校验 -->
            <div v-else-if="tab === 'validation'" class="panel-bd scroll" style="height:100%">
              <div class="flex" style="justify-content:space-between">
                <span class="micro">阻断 {{ blockingCount }} · 警告 {{ warningCount }}</span>
                <span class="flex" style="gap:4px">
                  <button class="btn sm" :disabled="validating" @click="runValidate">
                    <span v-if="validating" class="spin" />重新校验
                  </button>
                </span>
              </div>
              <div v-if="!validation" class="empty"><b>尚未校验</b>发布前必须通过静态校验（MAP-006 八类阻断）</div>
              <template v-else>
                <div class="mono-xs" style="margin:6px 0">
                  扫描 {{ validation.scanned.stations }} 站点 / {{ validation.scanned.edges }} 边 · 耗时 {{ validation.costMs }}ms · {{ validation.checkedAt }}
                </div>
                <div v-for="i in issues" :key="i.code + i.target.id" class="issue" :class="i.level" @click="locate(i)">
                  <span class="code mono">{{ i.code }}</span>
                  <div class="grow">
                    <div class="fs12">{{ i.kind }}</div>
                    <div class="mono-xs">{{ i.message }}</div>
                  </div>
                  <Glyph name="target" :size="13" />
                </div>
                <div v-if="!issues.length" class="ok-box">
                  <Glyph name="check" :size="14" /> 校验通过，可发布版本（无阻断、无警告）
                </div>
              </template>
            </div>

            <!-- 版本 -->
            <div v-else-if="tab === 'versions'" class="panel-bd scroll" style="height:100%">
              <div class="sec-title">版本历史</div>
              <div v-for="v in versions" :key="v.versionNo || 'draft'" class="ver-row" :class="{ current: v.current, draft: v.draft }">
                <div class="flex">
                  <b class="mono">{{ v.versionNo ? 'v' + v.versionNo : 'DRAFT' }}</b>
                  <span v-if="v.current" class="chip green">运行中</span>
                  <span v-if="v.draft" class="chip amber">草稿</span>
                  <span class="right mono-xs">{{ v.stationCount }} 站点</span>
                </div>
                <div class="fs11 dim" style="margin:3px 0">{{ v.changeSummary }}</div>
                <div class="mono-xs">{{ v.publishedBy }} · {{ v.publishedAt ? fmtMs(v.publishedAt) : '未发布' }} · 校验 {{ v.validation.blocking }} 阻断 / {{ v.validation.warnings }} 警告</div>
                <div class="flex" style="margin-top:5px">
                  <span class="mono-xs">{{ v.snapshotSha256 ? 'sha256=' + v.snapshotSha256 : '无快照' }}</span>
                  <button v-if="!v.current && !v.draft" class="btn sm right" @click="askRollback(v)">回滚到此版本</button>
                </div>
              </div>
            </div>

            <!-- 统计 -->
            <div v-else class="panel-bd scroll" style="height:100%">
              <div class="sec-title">地图统计 <span class="right mono-xs">MAP-005</span></div>
              <div class="kv" style="grid-template-columns:1fr 1fr">
                <div><div class="k">站点数</div><div class="v mono">{{ stats.stationCount }}</div></div>
                <div><div class="k">边数</div><div class="v mono">{{ stats.edgeCount }}</div></div>
                <div><div class="k">库位数</div><div class="v mono">{{ stats.locationCount }}</div></div>
                <div><div class="k">区域数</div><div class="v mono">{{ stats.areaCount }}</div></div>
                <div><div class="k">主干里程</div><div class="v mono">{{ stats.mainLengthM }} m</div></div>
                <div><div class="k">分支里程</div><div class="v mono">{{ stats.branchLengthM }} m</div></div>
                <div><div class="k">主干站点</div><div class="v mono">{{ stats.mainStationCount }}</div></div>
                <div><div class="k">楼层</div><div class="v mono">{{ floors.length }}</div></div>
              </div>
              <div class="sec-title" style="margin-top:12px">电梯建模</div>
              <div v-for="e in draft.elevators" :key="e.id" class="ver-row">
                <div class="flex"><b class="mono">{{ e.code }}</b><span class="chip">{{ e.servedFloors.join('/') }}F</span><span class="right mono-xs">capacity={{ e.capacity }}</span></div>
                <div class="mono-xs">hall={{ Object.entries(e.hallStations || {}).map(([f, id]) => f + 'F:' + id).join(' / ') }} · timeout={{ e.timeoutConfig.call }}s</div>
              </div>
            </div>
          </div>
        </aside>
      </div>
    </div>

    <!-- 发布弹窗 -->
    <ConfirmDialog
      :open="publishDialog"
      kind="danger"
      title="发布地图版本（二次确认）"
      confirm-text="确认发布"
      :busy="publishing"
      width="wide"
      @close="publishDialog = false"
      @confirm="doPublish"
    >
      <div class="grid-2">
        <div class="field">
          <label>当前运行版本</label>
          <input class="input" :value="'v' + currentVersion + '（运行中）'" readonly />
        </div>
        <div class="field">
          <label>新版本号</label>
          <input class="input" :value="'v' + (Number(currentVersion) + 1) + '（发布生成不可变快照）'" readonly />
        </div>
      </div>
      <div class="field">
        <label>变更摘要 versionNote（写入发布记录）</label>
        <textarea v-model="versionNote" class="input" rows="2" placeholder="如：新增 2F 分支巷道与 8 个库位" />
      </div>
      <div class="kv" style="grid-template-columns:1fr 1fr 1fr">
        <div><div class="k">阻断</div><div class="v mono" style="color:var(--green)">{{ blockingCount }}</div></div>
        <div><div class="k">警告</div><div class="v mono" style="color:var(--amber)">{{ warningCount }}</div></div>
        <div><div class="k">站点 / 边</div><div class="v mono">{{ stats.stationCount }} / {{ stats.edgeCount }}</div></div>
      </div>
      <label v-if="warningCount" class="check">
        <input v-model="forcePublish" type="checkbox" />
        已逐条确认 {{ warningCount }} 条警告，允许发布（force=true，仅对警告有效）
      </label>
      <div class="danger-box">
        <Glyph name="alarm" :size="14" />
        发布后调度核心将在 ≤3 秒内热切换：受影响车辆就地待命或按策略重规划；引用被删站点的未完成任务标记 failed 并给出原因（MAP-009）。
      </div>
    </ConfirmDialog>

    <!-- 发布结果抽屉 -->
    <Drawer v-if="publishResult" :title="`发布完成 · v${publishResult.versionNo}`" subtitle="受影响车辆与任务处理结果（MAP-009 判据 2）" width="560px" @close="publishResult = null">
      <div class="kv">
        <div><div class="k">版本号</div><div class="v mono">v{{ publishResult.versionNo }}</div></div>
        <div><div class="k">发布时间</div><div class="v mono">{{ fmtMs(publishResult.publishedAt) }}</div></div>
        <div><div class="k">受影响车辆</div><div class="v mono">{{ publishResult.affectedVehicles }}</div></div>
        <div><div class="k">受影响任务</div><div class="v mono">{{ publishResult.affectedTasks }}</div></div>
        <div class="full"><div class="k">校验结果</div><div class="v mono">阻断 {{ publishResult.validation.blocking }} · 警告 {{ publishResult.validation.warnings }}</div></div>
      </div>
      <div class="sec-title">受影响范围 <span class="right mono-xs">C-04：affected 明细 + 兼容计数</span></div>
      <div class="kv">
        <div><div class="k">受影响车辆</div><div class="v mono">{{ publishResult.affectedVehicles }} 台</div></div>
        <div><div class="k">受影响任务</div><div class="v mono">{{ publishResult.affectedTasks }} 条</div></div>
      </div>
      <template v-if="publishResult.affected?.vehicles?.length">
        <div class="sec-title">车辆处理明细</div>
        <div v-for="v in publishResult.affected.vehicles" :key="v.vehicleId || v.code" class="issue" style="cursor:default">
          <span class="code mono">{{ v.code }}</span>
          <div class="grow"><div class="mono-xs">{{ v.reason }}</div></div>
        </div>
      </template>
      <template v-if="publishResult.affected?.tasks?.length">
        <div class="sec-title">任务处理明细</div>
        <div v-for="t in publishResult.affected.tasks" :key="t.taskId" class="issue" style="cursor:default">
          <span class="code mono">{{ (t.action || '').toUpperCase() }}</span>
          <div class="grow">
            <div class="mono" style="font-size:11px">{{ t.extTaskId }}</div>
            <div class="mono-xs">{{ t.reason }}</div>
          </div>
        </div>
      </template>
      <div v-if="!publishResult.affected?.vehicles && !publishResult.affected?.tasks" class="warn-box">
        <Glyph name="info" :size="14" />
        <div>
          调度核心将在 ≤3s 内热切换：受影响车辆就地待命或按策略重规划；引用被删站点的未完成任务标记 failed 并给出原因（MAP-009）。
          当前后端尚未返回 `affected.vehicles[]/tasks[]` 明细（C-04 待联调），暂展示数量。
        </div>
      </div>
      <div class="micro">发布事件：map.published → rcs-sched 热切换 → rt:stream 推送前端；审计已写入 map.publish。</div>
    </Drawer>

    <ConfirmDialog
      :open="confirm.open"
      :title="confirm.title"
      :kind="confirm.kind"
      :confirm-text="confirm.confirmText"
      @close="confirm.open = false"
      @confirm="confirm.action && confirm.action()"
    >
      <div class="fs12 dim" style="line-height:1.65">{{ confirm.text }}</div>
      <div class="danger-box" v-if="confirm.kind === 'danger'"><Glyph name="alarm" :size="14" /> 该操作会改变运行版本或退出编辑；已发布快照不可修改。</div>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.edit-banner {
  flex: 0 0 30px; display: flex; align-items: center; gap: 9px;
  padding: 0 14px; background: linear-gradient(90deg, rgba(229,161,58,.16), rgba(229,161,58,.05));
  border-bottom: 1px solid var(--amber-line); color: #e9c894; font-size: 11px;
}
.edit-banner b { color: var(--amber); letter-spacing: .04em; }
.edit-banner .mono { color: #b99a63; }
.edit-body { flex: 1; min-height: 0; display: grid; grid-template-columns: 172px minmax(0, 1fr) 336px; gap: 8px; }
.tool-col, .right-col { display: flex; flex-direction: column; gap: 8px; min-height: 0; }
.tool-list { display: flex; flex-direction: column; padding: 4px; gap: 2px; }
.tool-btn {
  display: flex; align-items: center; gap: 8px; padding: 6px 8px;
  background: transparent; border: 1px solid transparent; color: var(--text-dim);
  font-size: 11px; cursor: pointer; text-align: left; border-radius: var(--r);
}
.tool-btn:hover { background: rgba(255, 255, 255, .04); color: var(--text); }
.tool-btn.active { background: var(--amber-soft); border-color: var(--amber-line); color: var(--amber); }
.tool-btn.danger:hover { color: #f0a49a; border-color: rgba(224, 90, 78, .4); }
.hint-box { font-size: 11px; color: var(--text-dim); line-height: 1.65; border-left: 2px solid var(--amber-line); padding-left: 8px; }
.canvas-panel { position: relative; min-height: 0; overflow: hidden; }
.canvas-status {
  position: absolute; left: 0; right: 0; bottom: 0; height: 26px; display: flex; align-items: center; gap: 8px;
  padding: 0 9px; background: rgba(10, 13, 14, .85); border-top: 1px solid var(--line-soft);
  pointer-events: none;
}
.tabs { display: flex; border: 1px solid var(--line); background: #0f1314; flex: 0 0 auto; }
.tab {
  flex: 1; height: 30px; background: transparent; border: 0; border-right: 1px solid var(--line-soft);
  color: var(--text-mute); font-size: 11px; cursor: pointer; display: flex; align-items: center; justify-content: center; gap: 5px;
}
.tab:last-child { border-right: 0; }
.tab.active { color: var(--amber); background: var(--amber-soft); box-shadow: inset 0 -1px 0 var(--amber); }
.prop-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.prop-grid .full { grid-column: span 2; }
.prop-grid .k { font-size: 10px; color: var(--text-mute); font-family: var(--mono); margin-bottom: 3px; }
.prop-grid .v { font-size: 12px; color: var(--text); }
.issue {
  display: flex; align-items: flex-start; gap: 8px; padding: 6px 7px; border: 1px solid var(--line-soft);
  margin-top: 5px; cursor: pointer; border-left: 2px solid var(--red); background: rgba(224, 90, 78, .04);
}
.issue.warn { border-left-color: var(--amber); background: rgba(229, 161, 58, .04); }
.issue:hover { border-color: var(--line-bright); }
.issue .code { font-size: 9px; color: var(--text-mute); margin-top: 1px; }
.ok-box {
  display: flex; align-items: center; gap: 7px; border: 1px solid rgba(109, 191, 139, .4);
  background: rgba(109, 191, 139, .08); color: #a9d6b9; padding: 9px; margin-top: 8px; font-size: 12px;
}
.ver-row { border: 1px solid var(--line-soft); padding: 7px 8px; margin-bottom: 6px; }
.ver-row.current { border-color: rgba(109, 191, 139, .4); background: rgba(109, 191, 139, .05); }
.ver-row.draft { border-style: dashed; border-color: var(--amber-line); }
.grid-2 { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
</style>
