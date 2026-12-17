<script setup>
import { ref, computed, onMounted, watch } from 'vue'
import { useRouter } from 'vue-router'
import Drawer from '../components/Drawer.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import StatusPill from '../components/StatusPill.vue'
import Glyph from '../components/Glyph.vue'
import { api } from '../mock/api'
import { dataset } from '../mock/data'
import { ENUMS, CN } from '../mock/maps'
import { app, currentMap, fmt, fmtMs, ago, pushToast, cn, dayStart } from '../store'
import { rt } from '../mock/realtime'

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
    rows.value = res.data
  } finally { loading.value = false }
}
async function loadRules () {
  const res = await api.listRules()
  rules.value = res.data
}
onMounted(async () => { await Promise.all([load(), loadRules()]) })
watch(() => [app.mapId, filters.value.level.slice(), filters.value.status.slice(), filters.value.objectType], load)
watch(() => filters.value.keyword, () => { setTimeout(load, 250) })
let liveTimer = null
watch(() => rt.revision, () => {
  clearTimeout(liveTimer)
  liveTimer = setTimeout(load, 900)
})

function toggle (group, value) {
  const arr = filters.value[group]
  const i = arr.indexOf(value)
  i >= 0 ? arr.splice(i, 1) : arr.push(value)
}
function resetFilters () {
  filters.value = { level: [], status: [], objectType: '', keyword: '', from: dayStart(13).slice(0, 16), to: dayStart(-1).slice(0, 16) }
}
async function openDetail (a) {
  detail.value = a
  reason.value = ''
  suppressMin.value = 30
  try {
    const res = await api.getAlarm(a.id)
    detail.value = res.data
  } catch (e) {
    pushToast({ kind: 'err', title: '告警详情加载失败', message: e.message, meta: e.code })
  }
}
async function refreshDetail () {
  if (!detail.value) return
  const res = await api.getAlarm(detail.value.id)
  detail.value = res.data
  await load()
}
function askAck (a) {
  dialog.value = {
    open: true, kind: 'warn', title: '确认告警', confirmText: '确认',
    text: `确认后告警状态置为 acked，记录操作人与时间（NET-005）。若已确认，可继续关闭并填写处理原因。`,
    needReason: false,
    action: async () => {
      busy.value = true
      try {
        await api.ackAlarm(a.id)
        await refreshDetail()
        dialog.value.open = false
        pushToast({ kind: 'ok', title: '告警已确认', message: `${a.title} · ackedBy=${'ops.wang'}`, meta: 'alarm_event(action=ack)' })
      } catch (e) {
        pushToast({ kind: 'err', title: '操作失败', message: e.message, meta: e.code })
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
      if (!reason.value.trim()) { pushToast({ kind: 'warn', title: '请填写关闭原因' }); return }
      busy.value = true
      try {
        await api.closeAlarm(a.id, reason.value)
        await refreshDetail()
        dialog.value.open = false
        pushToast({ kind: 'ok', title: '告警已关闭', message: reason.value, meta: 'alarm_event(action=close) · audit_log' })
      } catch (e) {
        pushToast({ kind: 'err', title: '操作失败', message: e.message, meta: e.code })
      } finally { busy.value = false }
    }
  }
}
function askSuppress (a) {
  reason.value = ''
  dialog.value = {
    open: true, kind: 'warn', title: '屏蔽告警', confirmText: '屏蔽',
    text: `屏蔽窗口内不产生新告警，但仍记录原始事件；到期自动失效（NET-005 判据 2）。屏蔽需填写原因并二次确认。`,
    needReason: true,
    action: async () => {
      if (!reason.value.trim()) { pushToast({ kind: 'warn', title: '请填写屏蔽原因' }); return }
      busy.value = true
      try {
        const res = await api.suppressAlarm(a.id, suppressMin.value * 60, reason.value, true)
        await refreshDetail()
        dialog.value.open = false
        pushToast({ kind: 'ok', title: '告警已屏蔽', message: `至 ${fmt(res.data.suppressedUntil)} · ${suppressMin.value} 分钟内同类事件不再告警`, meta: 'POST /alarms/{id}/suppress' })
      } catch (e) {
        pushToast({ kind: 'err', title: '操作失败', message: e.message, meta: e.code })
      } finally { busy.value = false }
    }
  }
}
function jumpDevice (a) {
  pushToast({ kind: 'info', title: `跳转设备 ${a.objectId}`, message: `在实时监控中定位 ${cn('agvStatus', 'work')} 对象；跨页面定位通过 mapId + objectId 传递`, meta: 'router.push(/monitor) + 选中态' })
  router.push('/monitor')
}
async function retryNotify (a, ch) {
  try {
    const res = await api.retryNotify(a.id, [ch], '人工重发通知')
    await new Promise(r => setTimeout(r, 700))
    await refreshDetail()
    pushToast({ kind: 'ok', title: '通知已重新入队', message: `${ch} · notifyIds=${(res.data.notifyIds || []).join(',')} · state=${res.data.state}`, meta: 'POST /alarms/{id}/notify' })
  } catch (e) {
    pushToast({ kind: 'err', title: '重发失败', message: e.message, meta: e.code })
  }
}
async function exportCsv () {
  try {
    const res = await api.exportAlarms({
      mapId: app.mapId, level: filters.value.level, status: filters.value.status,
      objectType: filters.value.objectType || undefined, keyword: filters.value.keyword || undefined,
      from: filters.value.from, to: filters.value.to
    })
    const blob = new Blob(['\uFEFF' + res.data.csv], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = res.data.filename
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
    pushToast({ kind: 'ok', title: '历史告警已导出', message: `${res.data.rows} 行 · 含时间与处理人（UI-007 判据 3）`, meta: 'GET /alarms/export' })
  } catch (e) {
    pushToast({ kind: 'err', title: '导出失败', message: e.message, meta: e.code })
  }
}
function editRule (r) {
  ruleEdit.value = JSON.parse(JSON.stringify(r))
  ruleError.value = ''
}
async function saveRule () {
  try {
    await api.updateRule(ruleEdit.value.id, ruleEdit.value)
    ruleEdit.value = null
    await loadRules()
    pushToast({ kind: 'ok', title: '规则已保存并立即生效', message: '阈值 / 抑制窗口 / 等级 / 通知渠道已更新', meta: 'PATCH /api/v1/alarm-rules/{id}' })
  } catch (e) {
    ruleError.value = e.message
    pushToast({ kind: 'err', title: '保存失败', message: e.message, meta: e.code })
  }
}
const levelRows = computed(() => rows.value)
const objectTypes = ['vehicle', 'elevator', 'door', 'charger', 'conveyor', 'task', 'ext_client']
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
                <div class="field"><label>比较符 operator</label>
                  <select v-model="ruleEdit.operator" class="select"><option v-for="o in ['gt', 'lt', 'eq', 'absent']" :key="o" :value="o">{{ o }}</option></select>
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

      <div class="fs12 dim">{{ detail.detail }}</div>
      <div class="kv">
        <div><div class="k">对象</div><div class="v mono">{{ detail.objectType }} · {{ detail.objectId }}</div></div>
        <div><div class="k">关联任务</div><div class="v mono">{{ detail.taskId ? detail.taskId.slice(0, 12) + '…' : '—' }}</div></div>
        <div><div class="k">首次发生</div><div class="v mono">{{ fmtMs(detail.firstAt) }}</div></div>
        <div><div class="k">最近发生</div><div class="v mono">{{ fmtMs(detail.lastAt) }}</div></div>
        <div><div class="k">发生次数</div><div class="v mono">{{ detail.count }}</div></div>
        <div><div class="k">确认人</div><div class="v mono">{{ detail.ackedBy || '—' }} {{ detail.ackedAt ? '· ' + fmt(detail.ackedAt) : '' }}</div></div>
        <div><div class="k">关闭人</div><div class="v mono">{{ detail.closedBy || '—' }} {{ detail.closedAt ? '· ' + fmt(detail.closedAt) : '' }}</div></div>
        <div v-if="detail.suppressedUntil"><div class="k">屏蔽至</div><div class="v mono">{{ fmt(detail.suppressedUntil) }}</div></div>
        <div v-if="detail.closeReason" class="full"><div class="k">关闭原因</div><div class="v">{{ detail.closeReason }}</div></div>
      </div>

      <div class="sec-title">规则 RULE <span class="right mono-xs">alarm_rule · {{ detail.ruleId || '—' }}</span></div>
      <div v-if="detail.rule" class="kv">
        <div class="full"><div class="k">规则</div><div class="v">{{ detail.rule.name }}（{{ detail.rule.code }}）</div></div>
        <div><div class="k">指标 / 比较符</div><div class="v mono">{{ detail.rule.metric }} {{ detail.rule.operator }} {{ detail.rule.threshold }}</div></div>
        <div><div class="k">持续 / 抑制</div><div class="v mono">{{ detail.rule.durationSec }}s / {{ detail.rule.suppressSec }}s</div></div>
        <div><div class="k">等级 / 渠道</div><div class="v mono">{{ detail.rule.level }} · {{ (detail.rule.channels || []).join(',') }}</div></div>
      </div>
      <div v-else class="fs12 dim">规则已删除或未关联</div>

      <div class="sec-title">通知记录 NOTIFY <span class="right mono-xs">NET-004 · 失败可手动重发</span></div>
      <div v-for="n in detail.notify" :key="n.id" class="notify-row">
        <span class="chip mono">{{ n.channelName || n.channelId }}</span>
        <StatusPill :value="n.state" group="alarmStatus" :label="{ pending: '待发送', sent: '已发送', failed: '失败' }[n.state]" :dot="false" />
        <span class="mono-xs">attempts={{ n.attempts }}</span>
        <span v-if="n.lastError" class="mono-xs" style="color:#f0a49a">{{ n.lastError }}</span>
        <button class="btn sm right" @click="retryNotify(detail, n.channelId)">重发</button>
      </div>

      <div class="sec-title">生命周期 LOGS <span class="right mono-xs">raise / notify / ack / close / suppress</span></div>
      <div class="timeline">
        <div v-for="(ev, i) in detail.logs" :key="ev.id" class="tl-item" :class="{ 'is-current': i === 0 }">
          <span class="seq mono">{{ String(detail.logs.length - i).padStart(2, '0') }}</span>
          <span class="rail-dot"><i /></span>
          <div class="tl-body">
            <div class="line">
              <b class="mono" style="font-size:11px">{{ ev.action }}</b>
              <span class="chip">{{ ev.operator }}</span>
              <span v-if="ev.detail" class="mono-xs">{{ JSON.stringify(ev.detail) }}</span>
            </div>
            <div class="meta"><span>{{ fmtMs(ev.at) }}</span></div>
          </div>
        </div>
      </div>

      <div class="warn-box" v-if="detail.level === 'critical' && detail.status === 'active'">
        <Glyph name="alarm" :size="14" /> 严重告警：页面持续显著提示，普通用户不可关闭；需 ops 角色处理并填写关闭原因。
      </div>

      <template #footer>
        <button class="btn sm" :disabled="detail.status !== 'active'" @click="askAck(detail)">一键确认</button>
        <button class="btn sm" :disabled="detail.status === 'closed'" @click="askSuppress(detail)">屏蔽 {{ suppressMin }}min</button>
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
.grid-2 { display: grid; grid-template-columns: 1fr 1fr; gap: 7px; }
</style>
