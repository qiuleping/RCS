<script setup>
import { ref, computed, onMounted, watch } from 'vue'
import Drawer from '../components/Drawer.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import StatusPill from '../components/StatusPill.vue'
import Glyph from '../components/Glyph.vue'
import { api } from '../live/api'
import { dataset, tasksOf, CLIENT_IDS } from '../live/data'
import { ENUMS, CN } from '../live/maps'
import { app, currentMap, fmt, fmtMs, dayStart, pushToast, toastError, cn, saveBlob, csvDownload } from '../store'
import { rt } from '../live/realtime'

const rows = ref([])
const page = ref({ total: 0, hasMore: false, nextCursor: null })
const loading = ref(false)
const exporting = ref(false)
const detail = ref(null)
const detailLoading = ref(false)
const filtersOpen = ref(false)
const extOpen = ref(false)
const filters = ref({
  status: [],
  priority: [],
  clientId: '',
  vehicleId: '',
  keyword: app.taskKeyword || '',
  from: dayStart(6).slice(0, 16),
  to: dayStart(-1).slice(0, 16),
  limit: 50
})
const dialog = ref({ open: false, kind: 'warn', title: '', text: '', confirmText: '确认', action: null })
const priorityValue = ref('high')
const reason = ref('')
const busy = ref(false)
let searchTimer = null
let vehicleTimer = null

const detailActions = computed(() => detail.value?.actions || [])
const detailCarriers = computed(() => detail.value?.carrierNos || [])
const detailCrossLayer = computed(() => {
  const list = detailActions.value
  return list.length > 1 && list.some(a => a.layer !== list[0].layer)
})
const detailPending = computed(() => !!detailLoading.value && !detail.value)

const statusCounts = computed(() => {
  void rt.revision
  const list = tasksOf(app.mapId)
  const out = {}
  ENUMS.taskStatus.forEach(s => { out[s] = list.filter(t => t.status === s).length })
  return out
})
const canCancel = computed(() => detail.value?.status === 'wait')
const canPriority = computed(() => detail.value?.status === 'wait')
const canManual = computed(() => ['dispatch', 'load', 'unload'].includes(detail.value?.status))
const disabledReason = computed(() => {
  if (!detail.value) return ''
  if (detail.value.status === 'wait') return ''
  if (['finished', 'finished_manual', 'failed', 'cancel'].includes(detail.value.status)) {
    return `任务已处于终态 ${detail.value.status}，不可再变更（SCH-007 四终态不可变）`
  }
  return `当前状态 ${detail.value.status} 仅允许查看；取消/调优先级仅 wait 可执行（RCS-3002）`
})

function isoLocal (v) {
  if (!v) return undefined
  return v.length === 16 ? `${v}:00+08:00` : v
}

async function load (reset = true) {
  loading.value = true
  if (reset) page.value = { total: 0, hasMore: false, nextCursor: null }
  try {
    const res = await api.listTasks({
      mapId: app.mapId,
      sceneId: app.sceneId || undefined,
      status: filters.value.status,
      priority: filters.value.priority,
      clientId: filters.value.clientId || undefined,
      vehicleId: filters.value.vehicleId || undefined,
      keyword: filters.value.keyword || undefined,
      from: isoLocal(filters.value.from),
      to: isoLocal(filters.value.to),
      cursor: reset ? undefined : page.value.nextCursor,
      limit: filters.value.limit
    })
    rows.value = reset ? res.data : rows.value.concat(res.data)
    page.value = { ...res.page }
    if (reset && app.taskOpenId) {
      const row = rows.value.find(t => t.id === app.taskOpenId)
      if (row) void openDetail(row)
      app.taskOpenId = ''
    }
  } catch (e) {
    toastError('任务列表加载失败', e)
  } finally { loading.value = false }
}

onMounted(load)
watch(() => [app.mapId, app.sceneId, app.taskKeyword], () => { filters.value.keyword = app.taskKeyword; load() })
watch(() => filters.value.status.slice(), () => load())
watch(() => filters.value.priority.slice(), () => load())
watch(() => filters.value.clientId, () => load())
watch(() => filters.value.from, () => load())
watch(() => filters.value.to, () => load())
watch(() => filters.value.limit, () => load())
watch(() => filters.value.vehicleId, () => {
  clearTimeout(vehicleTimer)
  vehicleTimer = setTimeout(load, 320)
})
watch(() => filters.value.keyword, () => {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => { app.taskKeyword = filters.value.keyword; load() }, 320)
})

function toggleStatus (s) {
  const i = filters.value.status.indexOf(s)
  if (i >= 0) filters.value.status.splice(i, 1)
  else filters.value.status.push(s)
}
function reset () {
  filters.value = { status: [], priority: [], clientId: '', vehicleId: '', keyword: '', from: dayStart(6).slice(0, 16), to: dayStart(-1).slice(0, 16), limit: 50 }
  app.taskKeyword = ''
  load()
}
async function openDetail (row) {
  detailLoading.value = true
  extOpen.value = false
  try {
    const res = await api.getTask(row.id)
    detail.value = res.data
  } catch (e) {
    toastError('任务详情加载失败', e)
  } finally { detailLoading.value = false }
}

function askCancel () {
  if (!canCancel.value) return
  reason.value = ''
  dialog.value = {
    open: true, kind: 'danger', title: '取消任务', confirmText: '确认取消',
    text: `将 ${detail.value.extTaskId} 置为 cancel，并写 task_event、触发状态反馈、释放站点/路段/电梯/库位占用（EXT-003 判据 4）。`,
    action: async () => {
      busy.value = true
      try {
        await api.cancelTask(detail.value.id, reason.value.trim() || '操作员在任务中心取消')
        pushToast({ kind: 'ok', title: '任务已取消', message: `${detail.value.extTaskId} → cancel`, meta: 'outbox → 状态反馈' })
        dialog.value.open = false
        await refreshDetail(); await load()
      } catch (e) {
        toastError('取消失败', e)
      } finally { busy.value = false }
    }
  }
}
function askPriority () {
  if (!canPriority.value) return
  priorityValue.value = detail.value.priority === 'none' ? 'normal' : detail.value.priority
  reason.value = ''
  dialog.value = {
    open: true, kind: 'warn', title: '调整任务优先级', confirmText: '应用调整',
    text: `仅 wait 状态可调整；改为 none 后不再分派但状态仍为 wait。前后值写入任务时间线（EXT-005 判据 4）。`,
    action: async () => {
      busy.value = true
      try {
        await api.setPriority(detail.value.id, priorityValue.value)
        pushToast({ kind: 'ok', title: '优先级已调整', message: `${detail.value.extTaskId} → ${priorityValue.value}` })
        dialog.value.open = false
        await refreshDetail(); await load()
      } catch (e) {
        toastError('调整失败', e)
      } finally { busy.value = false }
    }
  }
}
function askManual () {
  if (!canManual.value) return
  reason.value = ''
  dialog.value = {
    open: true, kind: 'danger', title: '人工强制完成任务', confirmText: '确认强制完成',
    text: `将任务置为 finished_manual，时间线记录人工介入节点，并写审计（FLR-007 / NFR-018）。该操作不可撤销。`,
    action: async () => {
      if (!reason.value.trim()) { pushToast({ kind: 'warn', title: '请填写人工介入原因' }); return }
      busy.value = true
      try {
        await api.manualFinish(detail.value.id, reason.value)
        pushToast({ kind: 'ok', title: '任务已人工完成', message: `${detail.value.extTaskId} → finished_manual`, meta: 'audit_log 已写入' })
        dialog.value.open = false
        await refreshDetail(); await load()
      } catch (e) {
        toastError('操作失败', e)
      } finally { busy.value = false }
    }
  }
}
async function refreshDetail () {
  try { const res = await api.getTask(detail.value.id); detail.value = res.data } catch (e) { /* noop */ }
}
const EXPORT_HEADER = ['taskId', 'extTaskId', 'clientId', 'status', 'priority', 'vehicleId', 'vehicleCode',
  'mapId', 'type', 'currentStation', 'createdAt', 'dispatchedAt', 'finishedAt']

function exportQuery () {
  return {
    mapId: app.mapId, sceneId: app.sceneId || undefined,
    status: filters.value.status, priority: filters.value.priority,
    clientId: filters.value.clientId || undefined, vehicleId: filters.value.vehicleId || undefined,
    keyword: filters.value.keyword || undefined,
    from: isoLocal(filters.value.from), to: isoLocal(filters.value.to)
  }
}

// FE-003 / BE-010：当前后端 export 被夹到 50 行，按同一筛选分页补齐全部结果。
async function fetchAllForExport () {
  const all = []
  let cursor = ''
  for (let pageNo = 0; pageNo < 500; pageNo++) {
    const res = await api.listTasks({ ...exportQuery(), cursor: cursor || undefined, limit: 50 })
    all.push(...res.data)
    if (!res.page?.hasMore || !res.page?.nextCursor) break
    cursor = res.page.nextCursor
  }
  return all
}

function buildCsvRows (list) {
  return [EXPORT_HEADER, ...list.map(t => [
    t.id, t.extTaskId, t.clientId, t.status, t.priority, t.vehicleId || '', t.vehicleCode || '',
    t.mapId, t.type, t.currentStation || '', t.createdAt || '', t.dispatchedAt || '', t.finishedAt || ''
  ])]
}

async function exportCsv () {
  exporting.value = true
  try {
    const expected = page.value.total
    let serverRows = 0
    let serverText = ''
    try {
      const res = await api.exportTasks(exportQuery())
      serverText = await res.blob.text()
      const lines = serverText.replace(/^\uFEFF/, '').trim().split(/\r?\n/)
      serverRows = Math.max(0, lines.length - 1)
    } catch (e) {
      if (e.code === 'RCS-4002') throw e
      serverText = ''
    }
    if (serverText && serverRows >= expected) {
      const blob = new Blob(['\uFEFF' + serverText.replace(/^\uFEFF/, '')], { type: 'text/csv;charset=utf-8' })
      saveBlob(blob, 'rcs-tasks.csv')
      pushToast({ kind: 'ok', title: '已导出当前筛选结果', message: `共 ${serverRows} 条 · 服务端 CSV（UTF-8 BOM）`, meta: 'GET /tasks/export · UI-003 判据 4' })
      return
    }
    const all = await fetchAllForExport()
    const n = csvDownload('rcs-tasks.csv', buildCsvRows(all))
    pushToast({
      kind: serverText ? 'warn' : 'ok',
      title: '已导出当前筛选的全部结果',
      message: serverText
        ? `服务端仅返回 ${serverRows} 行，已按筛选分页补全为 ${n} 行（筛选总数 ${expected}）`
        : `服务端导出不可用，已按筛选分页导出 ${n} 行（筛选总数 ${expected}）`,
      meta: serverText ? 'FE-003 / BE-010 兼容补全 · UTF-8 BOM' : '分页导出 · UTF-8 BOM'
    })
  } catch (e) {
    if (e.code === 'RCS-4002') {
      pushToast({ kind: 'err', title: '导出范围超限', message: e.message, meta: e.code })
    } else {
      toastError('导出失败', e)
    }
  } finally { exporting.value = false }
}

const sourceColor = { external: 'var(--cyan)', system: 'var(--amber)', vehicle: 'var(--green)', manual: 'var(--violet)' }
const taskTypeCount = computed(() => {
  const list = tasksOf(app.mapId)
  return ENUMS.taskType.map(t => ({ t, n: list.filter(x => x.type === t).length })).filter(x => x.n).sort((a, b) => b.n - a.n).slice(0, 4)
})
</script>

<template>
  <div class="view">
    <header class="view-hd">
      <div class="titles">
        <h1>任务中心 <em>TASK CENTER</em></h1>
        <span class="sub">keyset 分页 · 默认 createdAt desc · 当前地图 {{ currentMap.code }}</span>
      </div>
      <div class="spacer" />
      <span class="chip mono">筛选结果 {{ page.total }} 条</span>
      <button class="btn" :disabled="exporting" @click="exportCsv">
        <span v-if="exporting" class="spin" /><Glyph v-else name="download" :size="13" />导出当前筛选
      </button>
      <button class="btn" :disabled="loading" @click="load(true)">
        <span v-if="loading" class="spin" /><Glyph v-else name="refresh" :size="13" />刷新
      </button>
    </header>

    <div class="view-bd">
      <!-- 筛选 -->
      <section class="panel">
        <div class="panel-hd">
          筛选条件 <span class="mono-xs">GET /api/v1/tasks</span>
          <span v-if="!filtersOpen" class="mono-xs" style="color:var(--text-dim)">
            · {{ filters.status.length ? filters.status.map(s => cn('taskStatus', s)).join('/') : '全部状态' }}
            · {{ filters.clientId || '全部来源' }}
            · {{ filters.from.replace('T', ' ').slice(5) }} → {{ filters.to.replace('T', ' ').slice(5) }}
            <span v-if="filters.keyword">· 关键字 “{{ filters.keyword }}”</span>
          </span>
          <span class="right">
            <button class="btn sm ghost" @click="filtersOpen = !filtersOpen">{{ filtersOpen ? '收起' : '展开筛选' }}</button>
          </span>
        </div>
        <div v-if="filtersOpen" class="filter-bd">
          <div class="filter-row">
            <span class="micro" style="width:56px">状态 8</span>
            <div class="flex wrap" style="gap:4px">
              <button v-for="s in ENUMS.taskStatus" :key="s" class="btn sm" :class="{ on: filters.status.includes(s) }" @click="toggleStatus(s)">
                {{ cn('taskStatus', s) }}<span class="badge">{{ statusCounts[s] }}</span>
              </button>
            </div>
            <span class="right micro">{{ filters.status.length ? `已选 ${filters.status.length}` : '全部' }}</span>
          </div>
          <div class="filter-row">
            <span class="micro" style="width:56px">条件</span>
            <div class="flex wrap" style="gap:8px; flex:1">
              <div class="field" style="width:150px">
                <label>优先级</label>
                <select v-model="filters.priority" class="select" multiple size="1" style="display:none" />
                <div class="flex" style="gap:3px">
                  <button v-for="p in ENUMS.priority" :key="p" class="btn sm" :class="{ on: filters.priority.includes(p) }" @click="filters.priority.includes(p) ? filters.priority.splice(filters.priority.indexOf(p), 1) : filters.priority.push(p)">
                    {{ cn('priority', p) }}
                  </button>
                </div>
              </div>
              <div class="field" style="width:142px">
                <label>来源系统 ClientId</label>
                <select v-model="filters.clientId" class="select">
                  <option value="">全部</option>
                  <option v-for="c in CLIENT_IDS" :key="c" :value="c">{{ c }}</option>
                </select>
              </div>
              <div class="field" style="width:132px">
                <label>车辆 VehicleId</label>
                <input v-model="filters.vehicleId" class="input" placeholder="AGV-007" />
              </div>
              <div class="field" style="width:196px">
                <label>创建时间起（必填）</label>
                <input v-model="filters.from" type="datetime-local" class="input" />
              </div>
              <div class="field" style="width:196px">
                <label>创建时间止（必填）</label>
                <input v-model="filters.to" type="datetime-local" class="input" />
              </div>
              <div class="field grow" style="min-width:180px">
                <label>关键字</label>
                <input v-model="filters.keyword" class="input" placeholder="任务 ID / 外部单号 / 载具号" />
              </div>
              <div class="field" style="width:76px">
                <label>每页</label>
                <select v-model.number="filters.limit" class="select">
                  <option :value="50">50</option>
                  <option :value="100">100</option>
                  <option :value="200">200</option>
                </select>
              </div>
            </div>
            <button class="btn" @click="reset">重置</button>
          </div>
          <div class="filter-meta mono-xs">
            时间范围必填（服务端强制，防全表扫描）· 默认近 7 天 · 排序 createdAt desc · total 为约数（totalExact=false）
          </div>
        </div>
      </section>

      <!-- 统计 -->
      <div class="stat-strip">
        <div><span class="micro">等待 WAIT</span><b class="mono">{{ statusCounts.wait }}</b></div>
        <div><span class="micro">分派 DISPATCH</span><b class="mono">{{ statusCounts.dispatch }}</b></div>
        <div><span class="micro">取货 LOAD</span><b class="mono">{{ statusCounts.load }}</b></div>
        <div><span class="micro">放货 UNLOAD</span><b class="mono">{{ statusCounts.unload }}</b></div>
        <div><span class="micro">已完成 FINISHED</span><b class="mono" style="color:var(--green)">{{ statusCounts.finished }}</b></div>
        <div><span class="micro">失败 FAILED</span><b class="mono" style="color:var(--red)">{{ statusCounts.failed }}</b></div>
        <div class="types">
          <span v-for="x in taskTypeCount" :key="x.t" class="chip">{{ cn('taskType', x.t) }} {{ x.n }}</span>
        </div>
      </div>

      <!-- 列表 -->
      <section class="panel" style="flex:1; min-height:0">
        <div class="panel-hd">
          任务列表
          <span class="right mono-xs">已加载 {{ rows.length }} / 约 {{ page.total }} · cursor={{ page.nextCursor || 'end' }}</span>
        </div>
        <div class="tbl-wrap scroll">
          <table class="tbl">
            <thead>
              <tr>
                <th style="width:88px">状态</th>
                <th>外部任务 ID</th>
                <th style="width:74px">类型</th>
                <th style="width:66px">优先级</th>
                <th style="width:86px">车辆</th>
                <th>当前位置</th>
                <th style="width:52px">楼层</th>
                <th>等待原因 / 失败原因</th>
                <th style="width:126px">创建时间</th>
                <th style="width:126px">完成时间</th>
                <th style="width:54px">ver</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="t in rows" :key="t.id"
                :class="{ sel: detail?.id === t.id, zero: t.status === 'cancel' }"
                @click="openDetail(t)"
              >
                <td><StatusPill :value="t.status" /></td>
                <td>
                  <div class="strong mono" style="font-size:11px">{{ t.extTaskId }}</div>
                  <div class="sub">{{ t.clientId }} · {{ t.id.slice(0, 14) }}…</div>
                </td>
                <td class="mono">{{ cn('taskType', t.type) }}</td>
                <td><span class="mono" :style="{ color: t.priority === 'high' ? 'var(--red)' : t.priority === 'none' ? 'var(--text-mute)' : 'var(--text-dim)' }">{{ cn('priority', t.priority) }}</span></td>
                <td class="mono">{{ t.vehicleCode || '—' }}</td>
                <td class="mono" style="font-size:11px">{{ t.currentStation || '—' }}</td>
                <td class="mono">{{ t.currentLayer }}F</td>
                <td class="ellipsis" style="max-width:220px; font-size:11px">
                  <span v-if="t.waitReason" style="color:var(--amber)">{{ t.waitReason }}</span>
                  <span v-else style="color:var(--text-mute)">—</span>
                </td>
                <td class="mono" style="font-size:11px">{{ fmt(t.createdAt) }}</td>
                <td class="mono" style="font-size:11px">{{ fmt(t.finishedAt) }}</td>
                <td class="mono">{{ t.version }}</td>
              </tr>
              <tr v-if="!rows.length && !loading">
                <td colspan="11">
                  <div class="tbl-empty">
                    <b>当前筛选无任务</b>
                    调整状态/时间范围后重试；空态与错误态为 UI-010 强制要求
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="list-foot">
          <span class="mono-xs">每页 {{ filters.limit }} · 排序 createdAt desc</span>
          <span class="right flex">
            <span v-if="loading" class="mono-xs"><span class="spin" /> 加载中</span>
            <button class="btn" :disabled="loading" @click="load(true)">回到首页</button>
            <button class="btn" :disabled="!page.hasMore || loading" @click="load(false)">
              加载下一页 <Glyph name="chevron" :size="11" />
            </button>
          </span>
        </div>
      </section>
    </div>

    <!-- 任务详情 -->
    <Drawer
      v-if="detail || detailPending"
      :title="detail ? detail.extTaskId : '加载中'"
      :subtitle="detail ? `taskId=${detail.id} · ${detail.clientId} · ${detail.origin}` : ''"
      width="640px"
      @close="detail = null"
    >
      <template #title>
        <template v-if="detail">
          <span class="mono" style="font-size:13px">{{ detail.extTaskId }}</span>
          <StatusPill :value="detail.status" />
        </template>
        <template v-else>加载中 <span class="spin" /></template>
      </template>

      <template v-if="detail">
        <div class="flex wrap" style="gap:6px">
          <span class="chip mono">type={{ detail.type }}</span>
          <span class="chip mono">priority={{ detail.priority }}</span>
          <span class="chip mono">statusSeq={{ detail.statusSeq }}</span>
          <span class="chip mono">version={{ detail.version }}</span>
          <span class="chip" :class="detailCrossLayer ? 'amber' : ''">
            {{ detailCrossLayer ? '跨层任务' : '同层任务' }}
          </span>
        </div>

        <div class="sec-title">概要 SUMMARY</div>
        <div class="kv">
          <div><div class="k">状态 status</div><div class="v"><StatusPill :value="detail.status" /></div></div>
          <div><div class="k">优先级 priority</div><div class="v mono">{{ detail.priority }} · {{ cn('priority', detail.priority) }}</div></div>
          <div><div class="k">执行车辆</div><div class="v mono">{{ detail.vehicleCode || '未分派' }}</div></div>
          <div><div class="k">指定车辆</div><div class="v mono">{{ detail.requestedVehicleCode || '—' }}</div></div>
          <div><div class="k">当前站点 / 层</div><div class="v mono">{{ detail.currentStation }} · {{ detail.currentLayer }}F</div></div>
          <div><div class="k">载具 CarrierNo</div><div class="v mono">{{ detailCarriers.join(',') || '—' }}</div></div>
          <div><div class="k">创建时间</div><div class="v mono">{{ fmtMs(detail.createdAt) }}</div></div>
          <div><div class="k">分派时间</div><div class="v mono">{{ fmt(detail.dispatchedAt) }}</div></div>
          <div><div class="k">完成时间</div><div class="v mono">{{ fmt(detail.finishedAt) }}</div></div>
          <div><div class="k">来源 origin</div><div class="v mono">{{ detail.origin }} · {{ detail.clientId }}</div></div>
          <div v-if="detail.waitReason" class="full"><div class="k">等待原因 waitReason</div><div class="v" style="color:var(--amber)">{{ detail.waitReason }}</div></div>
          <div v-if="detail.failReason" class="full"><div class="k">失败原因 failReason</div><div class="v" style="color:#f0a49a">{{ detail.failReason }}</div></div>
        </div>

        <div class="sec-title">动作序列 ACTIONS <span class="right mono-xs">按 seq 顺序执行</span></div>
        <table class="tbl" style="border:1px solid var(--line-soft)">
          <thead><tr><th style="width:36px">seq</th><th style="width:66px">类型</th><th>站点 / 楼层</th><th style="width:74px">状态</th><th style="width:120px">开始</th><th style="width:120px">结束</th></tr></thead>
          <tbody>
            <tr v-for="a in detailActions" :key="a.seq">
              <td class="mono">{{ a.seq }}</td>
              <td class="mono">{{ a.type }}</td>
              <td class="mono">{{ a.station }} · {{ a.layer }}F</td>
              <td><StatusPill :value="a.status" group="taskStatus" :label="{ pending:'待执行', running:'执行中', done:'已完成', failed:'失败', skipped:'跳过' }[a.status]" /></td>
              <td class="mono" style="font-size:10px">{{ fmt(a.startedAt, false) }}</td>
              <td class="mono" style="font-size:10px">{{ fmt(a.finishedAt, false) }}</td>
            </tr>
          </tbody>
        </table>
        <div class="mono-xs">中间动作失败时最终状态为 failed 或按策略继续并标记，不出现“完成”假象（SCN-003）。库位与层数按动作分别校验。</div>

        <div class="sec-title">状态时间线 TIMELINE <span class="right mono-xs">与实际状态变更一一对应（UI-003 判据 2）</span></div>
        <div class="timeline">
          <div v-for="ev in detail.timeline || []" :key="ev.seq" class="tl-item" :class="{ 'is-current': ev.seq === detail.statusSeq }">
            <span class="seq mono">{{ String(ev.seq).padStart(2, '0') }}</span>
            <span class="rail-dot"><i /></span>
            <div class="tl-body">
              <div class="line">
                <StatusPill v-if="ev.from" :value="ev.from" />
                <span v-if="ev.from" class="arrow">→</span>
                <StatusPill :value="ev.to" />
                <span class="chip" :style="{ color: sourceColor[ev.source], borderColor: 'var(--line)' }">{{ ev.source }}</span>
              </div>
              <div class="meta">
                <span>{{ fmtMs(ev.at) }}</span>
                <span>operator={{ ev.operator }}</span>
              </div>
              <div v-if="ev.reason" class="reason">{{ ev.reason }}</div>
            </div>
          </div>
        </div>

        <div class="sec-title">资源占用 RESOURCES</div>
        <div v-if="detail.resources?.length" class="res-list">
          <div v-for="(r, i) in detail.resources" :key="i" class="res-row">
            <span class="chip mono">{{ r.type }}</span>
            <span class="mono">{{ r.id }}</span>
            <span class="right mono-xs">{{ fmt(r.from, false) }} → {{ r.to ? fmt(r.to, false) : '占用中' }}</span>
          </div>
        </div>
        <div v-else class="empty" style="padding:10px">无未释放资源占用（终态任务占用已释放）</div>

        <div class="sec-title">原始报文 EXT PAYLOAD <span class="right"><button class="btn sm ghost" @click="extOpen = !extOpen">{{ extOpen ? '收起' : '展开' }}</button></span></div>
        <pre v-if="extOpen" class="code">{{ JSON.stringify(detail.extPayload || {}, null, 2) }}</pre>
        <div v-else class="mono-xs">ReqId={{ detail.extPayload?.ReqId || '—' }} · ClientId={{ detail.extPayload?.ClientId || detail.clientId }} · 字段透传留痕（EXT-002）</div>
      </template>

      <template #footer v-if="detail">
        <div class="col grow" style="gap:3px">
          <div class="flex" style="gap:6px">
            <button class="btn sm" :disabled="!canCancel" :title="canCancel ? '仅 wait 可取消' : disabledReason" @click="askCancel">取消任务</button>
            <button class="btn sm" :disabled="!canPriority" :title="canPriority ? '仅 wait 可调整' : disabledReason" @click="askPriority">调整优先级</button>
            <button class="btn sm danger" :disabled="!canManual" :title="canManual ? 'dispatch/load/unload 可人工强制完成' : '当前状态不可人工强制完成'" @click="askManual">人工强制完成</button>
          </div>
          <span class="mono-xs" style="color: var(--amber)">
            {{ detail.status === 'wait' ? 'wait 可取消 / 调优先级；人工强制完成需 dispatch / load / unload（FLR-007）' : disabledReason }}
          </span>
        </div>
      </template>
    </Drawer>

    <ConfirmDialog
      :open="dialog.open"
      :title="dialog.title"
      :kind="dialog.kind"
      :confirm-text="dialog.confirmText"
      :busy="busy"
      @close="dialog.open = false"
      @confirm="dialog.action && dialog.action()"
    >
      <div class="fs12 dim" style="line-height:1.65">{{ dialog.text }}</div>
      <div class="field" v-if="dialog.title === '调整任务优先级'">
        <label>目标优先级</label>
        <select v-model="priorityValue" class="select">
          <option v-for="p in ENUMS.priority" :key="p" :value="p">{{ p }} · {{ cn('priority', p) }}</option>
        </select>
      </div>
      <div class="field" v-if="dialog.title === '人工强制完成任务' || dialog.kind === 'danger'">
        <label>操作原因（必填，写入 task_event 与审计）</label>
        <textarea v-model="reason" class="input" rows="2" placeholder="如：车端货叉故障，现场人工确认已取放完成" />
      </div>
      <div class="danger-box" v-if="dialog.kind === 'danger'">
        <Glyph name="alarm" :size="14" /> 危险操作：二次确认 + 操作人记录 + 审计留痕（NFR-018）。
      </div>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.filter-bd { padding: 8px 10px; display: flex; flex-direction: column; gap: 6px; }
.filter-row { display: flex; align-items: flex-start; gap: 8px; }
.filter-row .btn.sm .badge { background: transparent; color: var(--text-mute); padding: 0 0 0 2px; }
.filter-row .btn.sm.on .badge { color: var(--amber); }
.filter-meta { color: var(--text-mute); padding-left: 64px; }
.stat-strip {
  display: flex; align-items: center; gap: 0; border: 1px solid var(--line);
  background: #0f1314; padding: 0;
}
.stat-strip > div { display: flex; flex-direction: column; gap: 1px; padding: 6px 14px; border-right: 1px solid var(--line-soft); }
.stat-strip b { font-size: 16px; font-weight: 500; }
.stat-strip .types { margin-left: auto; display: flex; flex-direction: row; gap: 5px; border-right: 0; flex-wrap: wrap; max-width: 42%; overflow: hidden; }
.list-foot { flex: 0 0 40px; display: flex; align-items: center; padding: 0 10px; border-top: 1px solid var(--line-soft); }
.res-list { border: 1px solid var(--line-soft); }
.res-row { display: flex; align-items: center; gap: 8px; padding: 5px 8px; border-bottom: 1px solid var(--line-soft); font-size: 11px; }
.res-row:last-child { border-bottom: 0; }
.code {
  margin: 0; padding: 9px; background: #0a0d0e; border: 1px solid var(--line-soft);
  font-family: var(--mono); font-size: 10px; color: var(--text-dim); line-height: 1.6;
  max-height: 260px; overflow: auto; white-space: pre-wrap; word-break: break-all;
}
</style>
