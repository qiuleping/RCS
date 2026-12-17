<script setup>
import { ref, computed, onMounted, onBeforeUnmount, watch } from 'vue'
import { useRouter } from 'vue-router'
import Drawer from '../components/Drawer.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import StatusPill from '../components/StatusPill.vue'
import Glyph from '../components/Glyph.vue'
import { api } from '../live/api'
import { dataset } from '../live/data'
import { ENUMS, CN } from '../live/maps'
import { app, currentMap, fmt, fmtMs, ago, pushToast, toastError, cn, csvDownload, saveBlob, dayStart } from '../store'
import { rt } from '../live/realtime'

const router = useRouter()
const rows = ref([])
const rules = ref([])
const detail = ref(null)
const loading = ref(false)
const tab = ref('list')
const showRules = ref(false)
const busy = ref(false)
const dialog = ref({ open: false, kind: 'warn', title: '', text: '', confirmText: '确认', action: null, needReason: false })
const reason = ref('')
const suppressMin = ref(30)
const ruleEdit = ref(null)
const ruleError = ref('')
const filters = ref({
  level: [],
  status: [],
  objectType: '',
  keyword: '',
  from: dayStart(13).slice(0, 16),
  to: dayStart(-1).slice(0, 16)
})
let keywordTimer = null
let liveTimer = null

const counts = computed(() => {
  void rt.revision
  const all = dataset.alarms.filter(a => a.mapId === app.mapId)
  return {
    active: all.filter(a => a.status === 'active').length,
    critical: all.filter(a => a.status === 'active' && a.level === 'critical').length,
    acked: all.filter(a => a.status === 'acked').length,
    suppressed: all.filter(a => a.status === 'suppressed').length
  }
})
const criticalList = computed(() => {
  void rt.revision
  return dataset.alarms.filter(a => a.mapId === app.mapId && a.status === 'active' && a.level === 'critical')
})
const activeRules = computed(() => rules.value.filter(r => r.isEnabled).length)
const detailRule = computed(() => detail.value?.rule || rules.value.find(r => r.id === detail.value?.ruleId) || null)
const detailLogs = computed(() => detail.value?.logs || [])
const detailNotify = computed(() => detail.value?.notify || [])
const detailText = computed(() => {
  const d = detail.value?.detail
  if (!d) return '—'
  return typeof d === 'string' ? d : JSON.stringify(d, null, 2)
})

function isoLocal (v) { return v && v.length === 16 ? `${v}:00+08:00` : v }

async function load () {
  loading.value = true
  try {
    const res = await api.listAlarms({
      mapId: app.mapId,
      level: filters.value.level,
      status: filters.value.status,
      objectType: filters.value.objectType || undefined,
      keyword: filters.value.keyword || undefined,
      from: isoLocal(filters.value.from)
    })
    const to = filters.value.to ? new Date(isoLocal(filters.value.to)).getTime() : 0
    rows.value = to ? res.data.filter(a => new Date(a.lastAt).getTime() <= to) : res.data
  } finally { loading.value = false }
}
async function loadRules () {
  const res = await api.listRules()
  rules.value = res.data
}
onMounted(async () => { await Promise.all([load(), loadRules()]) })
watch(() => [app.mapId, filters.value.level.slice(), filters.value.status.slice(), filters.value.objectType, filters.value.from, filters.value.to], load)
watch(() => filters.value.keyword, () => {
  clearTimeout(keywordTimer)
  keywordTimer = setTimeout(load, 280)
})
watch(() => rt.revision, () => {
  clearTimeout(liveTimer)
  liveTimer = setTimeout(() => {
    load()
    if (detail.value) refreshDetail().catch(() => {})
  }, 900)
})
onBeforeUnmount(() => { clearTimeout(keywordTimer); clearTimeout(liveTimer) })

function toggle (group, value) {
  const arr = filters.value[group]
  const i = arr.indexOf(value)
  i >= 0 ? arr.splice(i, 1) : arr.push(value)
}
function resetFilters () {
  filters.value = { level: [], status: [], objectType: '', keyword: '', from: dayStart(13).slice(0, 16), to: dayStart(-1).slice(0, 16) }
}
function openDetail (a) {
  detail.value = a
  reason.value = ''
  suppressMin.value = 30
  void refreshDetail().catch(e => toastError('告警详情加载失败', e))
}
async function refreshDetail () {
  if (!detail.value) return
  const res = await api.getAlarm(detail.value.id)
  detail.value = res.data
  await load()
}
function askAck (a) {
  reason.value = ''
  dialog.value = {
    open: true, kind: 'warn', title: '确认告警', confirmText: '确认',
    text: `确认后告警状态置为 acked，记录操作人与时间（NET-005）。若已确认，可继续关闭并填写处理原因。`,
    needReason: false,
    action: async () => {
      busy.value = true
      try {
        await api.ackAlarm(a.id, reason.value.trim())
        await refreshDetail()
        dialog.value.open = false
        pushToast({ kind: 'ok', title: '告警已确认', message: `${a.title} · ackedBy=系统当前用户`, meta: 'alarm_event(action=ack) · 幂等' })
      } catch (e) {
        toastError('操作失败', e)
      } finally { busy.value = false }
    }
  }
}
function askClose (a) {
  reason.value = ''
  dialog.value = {
    open: true, kind: 'danger', title: '关闭告警', confirmText: '关闭并留痕',
    text: `关闭后写入 closedBy / closedAt / closeReason，告警事件不可再变更（NET-005）。`,
    needReason: true,
    action: async () => {
      if (reason.value.trim().length < 2) { pushToast({ kind: 'warn', title: '请填写关闭原因', message: '关闭告警原因至少 2 个字符（RCS-1003）' }); return }
      busy.value = true
      try {
        await api.closeAlarm(a.id, reason.value)
        await refreshDetail()
        dialog.value.open = false
        pushToast({ kind: 'ok', title: '告警已关闭', message: reason.value, meta: 'alarm_event(action=close) · audit_log' })
      } catch (e) {
        toastError('操作失败', e)
      } finally { busy.value = false }
    }
  }
}
function askSuppress (a) {
  reason.value = ''
  dialog.value = {
    open: true, kind: 'warn', title: '屏蔽告警', confirmText: '屏蔽',
    text: `屏蔽窗口内不产生新告警，但仍记录原始事件；到期由 rcs-worker 恢复 active（NET-005 判据 2）。durationSec 范围 60–86400。`,
    needReason: true,
    action: async () => {
      const minutes = Math.min(1440, Math.max(1, Number(suppressMin.value) || 30))
      if (!reason.value.trim()) { pushToast({ kind: 'warn', title: '请填写屏蔽原因' }); return }
      busy.value = true
      try {
        const res = await api.suppressAlarm(a.id, minutes * 60, reason.value.trim())
        await refreshDetail()
        dialog.value.open = false
        pushToast({ kind: 'ok', title: '告警已屏蔽', message: `${minutes} 分钟 · 至 ${res.data?.suppressedUntil || '规则窗口到期'}`, meta: 'alarm_event(action=suppress) · audit_log' })
      } catch (e) {
        if (e.status === 404 || e.status === 405) {
          pushToast({ kind: 'warn', title: '屏蔽接口待联调', message: '后端尚未实现 POST /alarms/{id}/suppress（C-02，附录 B.2）', meta: e.code })
        } else {
          toastError('屏蔽失败', e)
        }
      } finally { busy.value = false }
    }
  }
}
function jumpDevice (a) {
  app.focusObject = { type: a.objectType, objectType: a.objectType, id: a.objectId, objectId: a.objectId }
  app.alarmFocusId = a.id
  pushToast({ kind: 'info', title: `定位设备 ${a.objectId}`, message: `已跳转实时监控并选中 ${a.objectType}:${a.objectId}（NET-006 / A6）`, meta: 'router.push(/monitor) + focusObject' })
  router.push('/monitor')
}
async function retryNotify (a, n) {
  const channelId = n.channelId || n.channel || ''
  const channelName = n.channelName || n.channel || channelId || n.name
  try {
    await api.notifyAlarm(a.id, [channelId], '人工补发')
    await refreshDetail()
    pushToast({ kind: 'ok', title: '通知已重发', message: `${channelName || '渠道'} · 已写入 notify_record`, meta: 'POST /alarms/{id}/notify' })
  } catch (e) {
    if (e.status === 404 || e.status === 405) {
      pushToast({ kind: 'warn', title: '通知重发接口待联调', message: '后端尚未实现 POST /alarms/{id}/notify（C-02）', meta: e.code })
    } else {
      toastError('重发失败', e)
    }
  }
}

function localExport () {
  // C-13 列名与服务端一致，便于对接方复用解析；csvDownload 自动加 UTF-8 BOM。
  const header = ['alarmId', 'level', 'status', 'objectType', 'objectId', 'title', 'firstAt', 'lastAt', 'count', 'ackedBy', 'ackedAt', 'closedBy', 'closedAt', 'closeReason']
  const data = rows.value.map(a => [a.id, a.level, a.status, a.objectType, a.objectId, a.title, a.firstAt, a.lastAt, a.count, a.ackedBy || '', a.ackedAt || '', a.closedBy || '', a.closedAt || '', a.closeReason || ''])
  return csvDownload(`alarms-${filters.value.from}-${filters.value.to}.csv`, [header, ...data])
}
async function exportCsv () {
  if (!filters.value.from || !filters.value.to) {
    pushToast({ kind: 'warn', title: '请选择完整时间范围', message: '导出要求 from/to 必填，最大 90 天（C-13）' })
    return
  }
  try {
    const res = await api.exportAlarms({
      mapId: app.mapId,
      level: filters.value.level, status: filters.value.status,
      objectType: filters.value.objectType || undefined,
      keyword: filters.value.keyword || undefined,
      from: isoLocal(filters.value.from), to: isoLocal(filters.value.to)
    })
    saveBlob(res.blob, res.filename || `alarms-${filters.value.from}-${filters.value.to}.csv`)
    pushToast({ kind: 'ok', title: '历史告警已导出', message: '服务端 CSV（UTF-8 BOM，≤5 万行）', meta: 'GET /alarms/export' })
  } catch (e) {
    if (e.code === 'RCS-4002') {
      pushToast({ kind: 'err', title: '导出范围超限', message: '时间范围 >90 天或行数 >5 万，请缩小筛选范围', meta: e.code })
      return
    }
    if (e.status === 404 || e.status === 405 || e.status === 500 || e.code === 'RCS-9001') {
      const n = localExport()
      pushToast({
        kind: 'warn',
        title: '服务端导出不可用，已本地导出',
        message: `${n} 行 · 当前 BFF 未实现 GET /alarms/export（请求被 /alarms/{id} 捕获）`,
        meta: `C-13 待联调 · ${e.code || e.status}`
      })
    } else {
      toastError('导出失败', e)
    }
  }
}
function editRule (r) {
  ruleEdit.value = JSON.parse(JSON.stringify(r))
  if (!Array.isArray(ruleEdit.value.channels)) ruleEdit.value.channels = []
  ruleError.value = ''
}
async function saveRule () {
  const r = ruleEdit.value
  const patch = {
    level: r.level,
    threshold: Number(r.threshold),
    durationSec: Number(r.durationSec),
    suppressSec: Number(r.suppressSec),
    escalateSec: r.escalateSec === '' || r.escalateSec === null ? null : Number(r.escalateSec),
    isEnabled: !!r.isEnabled,
    channels: [...(r.channels || [])]
  }
  if (!patch.channels.length) { ruleError.value = '至少选择一个通知渠道'; return }
  try {
    await api.updateRule(r.id, patch)
    ruleEdit.value = null
    await loadRules()
    pushToast({ kind: 'ok', title: '规则已保存并立即生效', message: '阈值 / 抑制窗口 / 等级 / 通知渠道已更新', meta: 'PATCH /api/v1/alarm-rules/{id}' })
  } catch (e) {
    ruleError.value = e.message
    toastError('保存失败', e)
  }
}
const levelRows = computed(() => rows.value)
const objectTypes = ['vehicle', 'elevator', 'door', 'charger', 'conveyor', 'task', 'resource', 'ext_client', 'map']
</script>

<template>
  <div class="view">
    <header class="view-hd">
      <div class="titles">
        <h1>告警中心 <em>ALARM CENTER</em></h1>
        <span class="sub">实时告警 + 历史告警 · 规则分级 / 抑制 / 通知 · {{ currentMap.code }}</span>
      </div>
      <div class="spacer" />
      <span class="chip green" title="严重告警到达 ≤3s 页面即时提示（UI-007 判据 1）">
        <i class="live-dot" /> 实时 · {{ rt.mode === 'ws' ? 'WS' : rt.mode }}
      </span>
      <span class="chip amber">抑制中 {{ counts.suppressed }}</span>
      <button class="btn" :class="{ on: showRules }" @click="showRules = !showRules; tab = 'list'">
        <Glyph name="gear" :size="13" /> 规则配置
      </button>
      <button class="btn" @click="exportCsv"><Glyph name="download" :size="13" />导出历史</button>
    </header>

    <div class="view-bd">
      <!-- 严重告警横幅 -->
      <div v-if="criticalList.length" class="critical-banner">
        <div class="pulse"><Glyph name="alarm" :size="16" /></div>
        <div class="grow">
          <b>{{ criticalList.length }} 条严重告警未确认：{{ criticalList[0].title }}</b>
          <div class="mono-xs">{{ criticalList[0].objectId }} · {{ criticalList[0].detail }} · 首次 {{ fmt(criticalList[0].firstAt) }}（{{ ago(criticalList[0].firstAt) }}）</div>
        </div>
        <button class="btn sm danger" @click="openDetail(criticalList[0])">立即处理</button>
        <span class="mono-xs" style="color:#b98d80">严重告警不可由普通用户关闭</span>
      </div>

      <div class="stat-strip">
        <div><span class="micro">未确认 ACTIVE</span><b class="mono" style="color:var(--red)">{{ counts.active }}</b></div>
        <div><span class="micro">严重 CRITICAL</span><b class="mono" style="color:#ff8f83">{{ counts.critical }}</b></div>
        <div><span class="micro">已确认 ACKED</span><b class="mono" style="color:var(--amber)">{{ counts.acked }}</b></div>
        <div><span class="micro">已屏蔽 SUPPRESSED</span><b class="mono" style="color:var(--violet)">{{ counts.suppressed }}</b></div>
        <div><span class="micro">规则 enabled</span><b class="mono">{{ activeRules }}/{{ rules.length }}</b></div>
        <div class="types mono-xs">
          等级：<span v-for="l in ENUMS.alarmLevel" :key="l" style="margin-right:8px"><i class="lv-dot" :class="l" />{{ cn('alarmLevel', l) }}</span>
        </div>
      </div>

      <div class="alarm-grid">
        <!-- 列表 -->
        <section class="panel" style="min-height:0">
          <div class="panel-hd">
            告警列表 <span class="mono-xs">GET /api/v1/alarms</span>
            <span class="right mono-xs">{{ rows.length }} 条 · 按 lastAt desc</span>
          </div>
          <div class="filter-bar">
            <span class="micro">等级</span>
            <button v-for="l in ENUMS.alarmLevel" :key="l" class="btn sm" :class="{ on: filters.level.includes(l) }" @click="toggle('level', l)">{{ cn('alarmLevel', l) }}</button>
            <div class="hair-v" />
            <span class="micro">状态</span>
            <button v-for="s in ENUMS.alarmStatus" :key="s" class="btn sm" :class="{ on: filters.status.includes(s) }" @click="toggle('status', s)">{{ cn('alarmStatus', s) }}</button>
            <div class="hair-v" />
            <select v-model="filters.objectType" class="select" style="height:22px; font-size:11px">
              <option value="">全部对象</option>
              <option v-for="t in objectTypes" :key="t" :value="t">{{ t }}</option>
            </select>
            <input v-model="filters.keyword" class="input" style="height:22px; width:150px" placeholder="标题 / 对象 ID" />
            <button class="btn sm right" @click="resetFilters">重置</button>
          </div>
          <div class="tbl-wrap scroll">
            <table class="tbl">
              <thead>
                <tr>
                  <th style="width:64px">等级</th>
                  <th>告警</th>
                  <th style="width:118px">对象</th>
                  <th style="width:78px">状态</th>
                  <th style="width:50px">次数</th>
                  <th style="width:116px">最近发生</th>
                  <th style="width:74px">处理人</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="a in rows" :key="a.id" :class="{ sel: detail?.id === a.id }" @click="openDetail(a)">
                  <td><StatusPill :value="a.level" group="alarmLevel" :dot="true" /></td>
                  <td>
                    <div class="strong fs12">{{ a.title }}</div>
                    <div class="mono-xs ellipsis" style="max-width:300px">{{ a.detail }}</div>
                  </td>
                  <td>
                    <div class="mono" style="font-size:11px">{{ a.objectId }}</div>
                    <div class="sub">{{ a.objectType }}</div>
                  </td>
                  <td><StatusPill :value="a.status" group="alarmStatus" /></td>
                  <td class="mono">{{ a.count }}</td>
                  <td class="mono" style="font-size:11px">{{ fmt(a.lastAt) }}</td>
                  <td class="mono" style="font-size:11px">{{ a.ackedBy || '—' }}</td>
                </tr>
                <tr v-if="!rows.length && !loading">
                  <td colspan="7"><div class="tbl-empty"><b>当前无告警</b>调整筛选条件或时间范围</div></td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>

        <!-- 规则 -->
        <section v-if="showRules" class="panel rules-panel" style="min-height:0">
          <div class="panel-hd">
            预警规则 <span class="mono-xs">GET/PATCH /alarm-rules</span>
            <span class="right"><button class="btn sm ghost" @click="showRules = false">关闭</button></span>
          </div>
          <div class="tbl-wrap scroll">
            <table class="tbl">
              <thead><tr><th>规则</th><th style="width:74px">等级</th><th style="width:74px">抑制</th><th style="width:56px">启用</th></tr></thead>
              <tbody>
                <tr v-for="r in rules" :key="r.id" @click="editRule(r)">
                  <td>
                    <div class="strong fs12">{{ r.name }}</div>
                    <div class="mono-xs">{{ r.metric }} {{ r.operator }} {{ r.threshold }} · 持续 {{ r.durationSec }}s · {{ r.scope }}</div>
                  </td>
                  <td><StatusPill :value="r.level" group="alarmLevel" /></td>
                  <td class="mono">{{ r.suppressSec }}s</td>
                  <td><span class="chip" :class="r.isEnabled ? 'green' : ''">{{ r.isEnabled ? 'ON' : 'OFF' }}</span></td>
                </tr>
              </tbody>
            </table>
          </div>
          <div class="rule-edit" v-if="ruleEdit">
            <div class="panel-hd">编辑规则 · {{ ruleEdit.code }}</div>
            <div class="panel-bd col" style="gap:7px">
              <div class="grid-2">
                <div class="field"><label>等级 level</label>
                  <select v-model="ruleEdit.level" class="select"><option v-for="l in ENUMS.alarmLevel" :key="l" :value="l">{{ l }}</option></select>
                </div>
                <div class="field"><label>阈值 threshold</label><input v-model.number="ruleEdit.threshold" class="input" type="number" /></div>
                <div class="field"><label>持续时长 (s)</label><input v-model.number="ruleEdit.durationSec" class="input" type="number" /></div>
                <div class="field"><label>抑制窗口 (s)</label><input v-model.number="ruleEdit.suppressSec" class="input" type="number" /></div>
                <div class="field"><label>升级 (s，空=不升级)</label><input v-model.number="ruleEdit.escalateSec" class="input" type="number" /></div>
                <div class="field"><label>启用</label>
                  <select v-model="ruleEdit.isEnabled" class="select"><option :value="true">启用</option><option :value="false">停用</option></select>
                </div>
              </div>
              <div class="field"><label>通知渠道</label>
                <div class="flex"><label v-for="c in ['webhook-ops', 'webhook-wms']" :key="c" class="check">
                  <input type="checkbox" :checked="ruleEdit.channels.includes(c)" @change="ruleEdit.channels.includes(c) ? ruleEdit.channels.splice(ruleEdit.channels.indexOf(c), 1) : ruleEdit.channels.push(c)" />{{ c }}
                </label></div>
              </div>
              <div v-if="ruleError" class="danger-box"><Glyph name="alarm" :size="13" />{{ ruleError }}（字段级校验 RCS-7001）</div>
              <div class="flex"><button class="btn primary sm" @click="saveRule">保存并生效</button><button class="btn sm" @click="ruleEdit = null">取消</button></div>
              <div class="mono-xs">规则修改后立即生效（NET-003 判据 1）；同一设备同类事件在抑制窗口内不重复告警。</div>
            </div>
          </div>
        </section>
      </div>
    </div>

    <!-- 告警详情 -->
    <Drawer v-if="detail" :title="detail.title" :subtitle="`alarmId=${detail.id} · ${detail.objectType}:${detail.objectId}`" width="560px" @close="detail = null">
      <template #title>
        <StatusPill :value="detail.level" group="alarmLevel" />
        <span style="font-size:14px">{{ detail.title }}</span>
        <StatusPill :value="detail.status" group="alarmStatus" />
      </template>

      <pre class="code detail-code">{{ detailText }}</pre>
      <div class="kv">
        <div><div class="k">对象</div><div class="v mono">{{ detail.objectType }} · {{ detail.objectId }}</div></div>
        <div><div class="k">关联任务</div><div class="v mono">{{ detail.taskId ? detail.taskId.slice(0, 12) + '…' : '—' }}</div></div>
        <div><div class="k">首次发生</div><div class="v mono">{{ fmtMs(detail.firstAt) }}</div></div>
        <div><div class="k">最近发生</div><div class="v mono">{{ fmtMs(detail.lastAt) }}</div></div>
        <div><div class="k">发生次数</div><div class="v mono">{{ detail.count }}</div></div>
        <div><div class="k">规则</div><div class="v mono">{{ detailRule?.code || detail.ruleId || '—' }}</div></div>
        <div><div class="k">确认人</div><div class="v mono">{{ detail.ackedBy || '—' }} {{ detail.ackedAt ? '· ' + fmt(detail.ackedAt) : '' }}</div></div>
        <div><div class="k">关闭人</div><div class="v mono">{{ detail.closedBy || '—' }} {{ detail.closedAt ? '· ' + fmt(detail.closedAt) : '' }}</div></div>
        <div v-if="detail.suppressedUntil" class="full"><div class="k">屏蔽至</div><div class="v mono">{{ fmtMs(detail.suppressedUntil) }}</div></div>
        <div v-if="detail.closeReason" class="full"><div class="k">关闭原因</div><div class="v">{{ detail.closeReason }}</div></div>
      </div>

      <div class="sec-title">触发规则 <span class="right mono-xs">detail.rule · alarm_rule</span></div>
      <div v-if="detailRule" class="kv">
        <div><div class="k">规则</div><div class="v mono">{{ detailRule.code }} · {{ detailRule.name }}</div></div>
        <div><div class="k">指标</div><div class="v mono">{{ detailRule.metric }} {{ detailRule.operator }} {{ detailRule.threshold }}</div></div>
        <div><div class="k">持续 / 抑制</div><div class="v mono">{{ detailRule.durationSec }}s / {{ detailRule.suppressSec }}s</div></div>
        <div><div class="k">升级</div><div class="v mono">{{ detailRule.escalateSec ? detailRule.escalateSec + 's' : '不升级' }}</div></div>
      </div>
      <div v-else class="empty" style="padding:10px">规则已删除或详情未返回 rule（C-03 待联调）</div>

      <div class="sec-title">通知记录 <span class="right mono-xs">detail.notify · NET-004</span></div>
      <div v-for="n in detailNotify" :key="n.id || n.channelId || n.channel" class="notify-row">
        <span class="chip mono">{{ n.channelId || n.channel || '—' }}</span>
        <span class="fs11">{{ n.channelName || '—' }}</span>
        <StatusPill :value="n.state" group="alarmStatus" :label="{ pending: '待发送', sent: '已发送', failed: '失败' }[n.state]" :dot="false" />
        <span class="mono-xs">attempts={{ n.attempts }}</span>
        <span v-if="n.lastError" class="mono-xs" style="color:#f0a49a">{{ n.lastError }}</span>
        <button class="btn sm right" @click="retryNotify(detail, n)">重发</button>
      </div>
      <div v-if="!detailNotify.length" class="empty" style="padding:10px">暂无通知记录（后端 C-03 三段待联调）</div>

      <div class="sec-title">生命周期 <span class="right mono-xs">detail.logs · raise / notify / ack / close / suppress</span></div>
      <div class="timeline">
        <div v-for="(ev, i) in detailLogs" :key="ev.id || i" class="tl-item" :class="{ 'is-current': i === 0 }">
          <span class="seq mono">{{ String(i + 1).padStart(2, '0') }}</span>
          <span class="rail-dot"><i /></span>
          <div class="tl-body">
            <div class="line">
              <b class="mono" style="font-size:11px">{{ ev.action }}</b>
              <span class="chip">{{ ev.operator || 'system' }}</span>
              <span v-if="ev.detail" class="mono-xs">{{ JSON.stringify(ev.detail) }}</span>
            </div>
            <div class="meta"><span>{{ fmtMs(ev.at) }}</span></div>
          </div>
        </div>
      </div>
      <div v-if="!detailLogs.length" class="empty" style="padding:10px">暂无生命周期事件（后端 C-03 三段待联调）</div>

      <div class="warn-box" v-if="detail.level === 'critical' && detail.status === 'active'">
        <Glyph name="alarm" :size="14" /> 严重告警：页面持续显著提示，普通用户不可关闭；需 ops 角色处理并填写关闭原因。
      </div>

      <template #footer>
        <select v-model.number="suppressMin" class="select" style="width:78px">
          <option :value="5">5min</option><option :value="30">30min</option><option :value="60">60min</option><option :value="1440">24h</option>
        </select>
        <button class="btn sm" :disabled="detail.status === 'closed'" @click="askAck(detail)">一键确认</button>
        <button class="btn sm" :disabled="detail.status === 'closed'" @click="askSuppress(detail)">屏蔽</button>
        <button class="btn sm" @click="jumpDevice(detail)">跳转设备</button>
        <button class="btn sm danger right" :disabled="detail.status === 'closed'" @click="askClose(detail)">关闭告警</button>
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
      <div class="field" v-if="dialog.needReason">
        <label>处理原因（必填，写入 alarm_event 与审计）</label>
        <textarea v-model="reason" class="input" rows="2" placeholder="如：现场复位完成，设备恢复正常" />
      </div>
      <div class="field" v-if="dialog.title === '屏蔽告警'">
        <label>屏蔽时长（分钟）</label>
        <input v-model.number="suppressMin" class="input" type="number" min="1" />
      </div>
      <div class="danger-box" v-if="dialog.kind === 'danger'">
        <Glyph name="alarm" :size="14" /> 关闭为终态，不可再变更；操作人、时间、原因全程留痕（UI-007 判据 2）。
      </div>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.critical-banner {
  display: flex; align-items: center; gap: 10px; padding: 8px 12px;
  border: 1px solid rgba(224, 80, 63, .5); background: linear-gradient(90deg, rgba(224, 80, 63, .16), rgba(224, 80, 63, .04));
}
.critical-banner b { font-size: 12px; color: #ffc9c3; }
.critical-banner .pulse {
  width: 30px; height: 30px; display: grid; place-items: center;
  border: 1px solid rgba(224, 80, 63, .6); color: #ff9c92; animation: pulse 1.4s infinite;
}
.stat-strip {
  display: flex; align-items: stretch; border: 1px solid var(--line); background: #0f1314;
}
.stat-strip > div { display: flex; flex-direction: column; gap: 1px; padding: 6px 14px; border-right: 1px solid var(--line-soft); }
.stat-strip b { font-size: 16px; font-weight: 500; }
.stat-strip .types { margin-left: auto; flex-direction: row; align-items: center; gap: 2px; border-right: 0; }
.lv-dot { display: inline-block; width: 5px; height: 5px; border-radius: 50%; background: var(--cyan); margin-right: 4px; }
.lv-dot.warn { background: var(--amber); }
.lv-dot.error { background: var(--orange); }
.lv-dot.critical { background: var(--red); }
.live-dot { display: inline-block; width: 5px; height: 5px; border-radius: 50%; background: var(--green); animation: pulse 1.8s infinite; }

.alarm-grid { flex: 1; min-height: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 8px; }
.alarm-grid:has(.rules-panel) { grid-template-columns: minmax(0, 1fr) 420px; }
.filter-bar {
  display: flex; align-items: center; gap: 5px; flex-wrap: wrap;
  padding: 6px 9px; border-bottom: 1px solid var(--line-soft); background: #0d1112;
}
.hair-v { width: 1px; height: 16px; background: var(--line); margin: 0 4px; }
.rules-panel { position: relative; }
.rule-edit {
  position: absolute; left: 0; right: 0; bottom: 0; background: #101415;
  border-top: 1px solid var(--line-bright); box-shadow: 0 -12px 30px rgba(0, 0, 0, .45);
  max-height: 74%; overflow: auto;
}
.notify-row { display: flex; align-items: center; gap: 8px; border: 1px solid var(--line-soft); padding: 5px 8px; margin-bottom: 5px; }
.detail-code { max-height: 130px; overflow: auto; margin: 6px 0; }
.grid-2 { display: grid; grid-template-columns: 1fr 1fr; gap: 7px; }
</style>
