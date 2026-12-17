<script setup>
import { ref, computed, onMounted, watch } from 'vue'
import Drawer from '../components/Drawer.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import StatusPill from '../components/StatusPill.vue'
import Glyph from '../components/Glyph.vue'
import { api } from '../live/api'
import { dataset } from '../live/data'
import { ENUMS } from '../live/maps'
import { useRouter } from 'vue-router'
import { app, currentMap, fmtMs, pushToast, toastError, cn } from '../store'
import { rt } from '../live/realtime'

const router = useRouter()
const tab = ref('all')
const keyword = ref('')
const floorId = ref(0)
const sel = ref(null)
const loading = ref(false)
const busy = ref(false)
const reason = ref('')
const dialog = ref({ open: false, kind: 'warn', title: '', text: '', confirmText: '确认', action: null })
const TABS = [
  { key: 'all', label: '全部' },
  { key: 'elevator', label: '电梯' },
  { key: 'door', label: '自动门' },
  { key: 'charger', label: '充电桩' },
  { key: 'conveyor', label: '滚筒线' }
]

const resources = computed(() => {
  void rt.revision
  const kw = keyword.value.trim().toLowerCase()
  return dataset.resources
    .filter(r => r.mapId === app.mapId)
    .filter(r => r.type !== 'elevator')
    .filter(r => tab.value === 'all' || (tab.value !== 'elevator' && r.type === tab.value))
    .filter(r => !floorId.value || r.floorId === floorId.value)
    .filter(r => !kw || r.code.toLowerCase().includes(kw) || (r.stationId || '').toLowerCase().includes(kw))
    .sort((a, b) => a.code.localeCompare(b.code))
})
const elevators = computed(() => {
  void rt.revision
  const kw = keyword.value.trim().toLowerCase()
  return (dataset.elevators || [])
    .filter(e => e.mapId === app.mapId || !e.mapId)
    .filter(e => !kw || (e.code || '').toLowerCase().includes(kw))
    .filter(e => !floorId.value || (e.servedFloors || []).includes(floorId.value))
})
const counts = computed(() => {
  const all = dataset.resources.filter(r => r.mapId === app.mapId)
  return {
    all: all.length + elevators.value.length,
    elevator: elevators.value.length,
    door: all.filter(r => r.type === 'door').length,
    charger: all.filter(r => r.type === 'charger').length,
    conveyor: all.filter(r => r.type === 'conveyor').length
  }
})
const abnormal = r => !['idle', 'free', 'closed', 'online', 'charging'].includes(r.state) && r.commState !== 'online'

async function load () {
  loading.value = true
  try {
    const [r, e] = await Promise.all([api.listResources({ mapId: app.mapId }), api.listElevators(app.mapId)])
    dataset.resources = r.data
    dataset.elevators = e.data
  } catch (err) {
    toastError('资源列表加载失败', err)
  } finally { loading.value = false }
}
onMounted(load)
watch(() => app.mapId, load)

function open (r) { sel.value = r; reason.value = '' }

function ask (r, kind) {
  const label = kind === 'release' ? '强制释放' : kind === 'disable' ? '停用' : '复位'
  sel.value = r
  reason.value = ''
  dialog.value = {
    open: true, kind: kind === 'release' ? 'danger' : 'warn', title: `${label} · ${r.code}`,
    text: `执行「${label}」将立即影响占用中的任务/车辆；操作二次确认、记录操作人与原因并写审计（RES-008）。`,
    confirmText: label,
    action: async () => {
      if (kind !== 'reset' && !reason.value.trim()) { pushToast({ kind: 'warn', title: '请填写操作原因' }); return }
      busy.value = true
      try {
        if (kind === 'release') await api.releaseResource(r.id, reason.value.trim())
        else if (kind === 'disable') await api.disableResource(r.id, reason.value.trim())
        else await api.resetResource(r.id)
        dialog.value.open = false
        pushToast({ kind: 'ok', title: `${label}成功`, message: `${r.code} · ${r.type}`, meta: 'audit_log 已写入' })
        await load()
      } catch (e) {
        toastError(`${label}失败`, e)
      } finally { busy.value = false }
    }
  }
}
function jumpAlarm (r) {
  app.taskKeyword = ''
  router.push({ path: '/alarms', query: { objectId: r.code } })
}
function jumpMonitor (e) {
  app.focusObject = { type: 'elevator', objectType: 'elevator', id: e.id, objectId: e.code }
  router.push('/monitor')
}
</script>

<template>
  <div class="view">
    <header class="view-hd">
      <div class="titles">
        <h1>资源管理 <em>RESOURCES</em></h1>
        <span class="sub">电梯 / 自动门 / 充电桩 / 滚筒线 · 手动干预二次确认并留痕 · {{ currentMap.code }}</span>
      </div>
      <div class="spacer" />
      <button class="btn" :disabled="loading" @click="load"><span v-if="loading" class="spin" />刷新</button>
    </header>

    <div class="panel" style="flex:1;min-height:0;display:flex;flex-direction:column">
      <div class="panel-hd">
        <div class="flex" style="gap:4px">
          <button v-for="t in TABS" :key="t.key" class="btn sm" :class="{ on: tab === t.key }" @click="tab = t.key">
            {{ t.label }} <span class="mono-xs">{{ counts[t.key] || 0 }}</span>
          </button>
        </div>
        <div class="right flex">
          <select v-model.number="floorId" class="select" style="width:90px">
            <option :value="0">全部楼层</option>
            <option :value="1">1F</option><option :value="2">2F</option><option :value="3">3F</option>
          </select>
          <input v-model="keyword" class="input" style="width:190px" placeholder="资源编码 / 站点" />
        </div>
      </div>
      <div class="tbl-wrap scroll" style="flex:1">
        <table class="tbl">
          <thead><tr><th style="width:150px">资源</th><th style="width:90px">类型</th><th style="width:90px">状态</th><th style="width:90px">通信</th><th style="width:80px">楼层</th><th style="width:110px">站点</th><th>操作</th><th style="width:150px">更新时间</th></tr></thead>
          <tbody>
            <tr v-for="r in (tab === 'elevator' ? [] : resources)" :key="r.id" :class="{ sel: sel?.id === r.id, zero: abnormal(r) }" @click="open(r)">
              <td class="mono strong">{{ r.code }}</td>
              <td><span class="chip">{{ cn('resourceType', r.type) }}</span></td>
              <td><StatusPill :value="r.state" group="resourceAction" :dot="false" /></td>
              <td><StatusPill :value="r.commState" group="elevatorCommState" :dot="false" /></td>
              <td class="mono">{{ r.floorId }}F</td>
              <td class="mono-xs">{{ r.stationId || '—' }}</td>
              <td class="mono-xs">{{ r.attrs?.occupiedBy || r.attrs?.holder || '—' }}</td>
              <td class="mono-xs">{{ fmtMs(r.updatedAt) }}</td>
            </tr>
            <tr v-for="e in (tab === 'elevator' || tab === 'all' ? elevators : [])" :key="e.id" @click="jumpMonitor(e)">
              <td class="mono strong">{{ e.code }}</td>
              <td><span class="chip">电梯</span></td>
              <td><StatusPill :value="e.phase || e.state" group="elevatorPhase" :dot="false" /></td>
              <td><StatusPill :value="e.commState" group="elevatorCommState" :dot="false" /></td>
              <td class="mono">{{ e.currentFloor }}F</td>
              <td class="mono-xs">{{ e.hallStation || '—' }}</td>
              <td class="mono-xs">door={{ e.doorState }} · dir={{ e.direction }}</td>
              <td class="mono-xs">{{ fmtMs(e.updatedAt || e.stateChangedAt) }}</td>
            </tr>
          </tbody>
        </table>
        <div v-if="!loading && !resources.length && !elevators.length" class="empty">当前筛选无资源</div>
      </div>
    </div>

    <Drawer v-if="sel" :title="sel.code" :subtitle="`${sel.type} · ${sel.mapId}`" width="480px" @close="sel = null">
      <template #title><StatusPill :value="sel.state" group="resourceAction" :dot="false" /><span style="font-size:14px">{{ sel.code }}</span></template>
      <div class="kv">
        <div><div class="k">类型</div><div class="v">{{ cn('resourceType', sel.type) }}</div></div>
        <div><div class="k">通信态</div><div class="v mono">{{ sel.commState }}</div></div>
        <div><div class="k">楼层 / 区域</div><div class="v mono">{{ sel.floorId }}F · {{ sel.areaId || '—' }}</div></div>
        <div><div class="k">站点</div><div class="v mono">{{ sel.stationId || '—' }}</div></div>
        <div><div class="k">容量</div><div class="v mono">{{ sel.capacity }}</div></div>
        <div><div class="k">更新时间</div><div class="v mono">{{ fmtMs(sel.updatedAt) }}</div></div>
      </div>
      <div v-if="abnormal(sel)" class="danger-box"><Glyph name="alarm" :size="14" /> 资源异常：列表已高亮，可跳转告警中心查看关联告警。</div>
      <div class="sec-title">手动干预 <span class="right mono-xs">RES-008 · 写审计</span></div>
      <div class="flex" style="gap:5px;flex-wrap:wrap">
        <button class="btn sm" :disabled="busy" @click="ask(sel, 'release')">强制释放</button>
        <button class="btn sm" :disabled="busy" @click="ask(sel, 'disable')">停用</button>
        <button class="btn sm" :disabled="busy" @click="ask(sel, 'reset')">复位</button>
        <button class="btn sm right" @click="jumpAlarm(sel)">查看告警</button>
      </div>
      <div class="micro">操作记录操作人、原因与时间；异常状态同时出现在告警中心并可跳转设备。</div>
    </Drawer>

    <ConfirmDialog :open="dialog.open" :title="dialog.title" :kind="dialog.kind" :confirm-text="dialog.confirmText" :busy="busy" @close="dialog.open = false" @confirm="dialog.action && dialog.action()">
      <div class="fs12 dim" style="line-height:1.65">{{ dialog.text }}</div>
      <div class="field" style="margin-top:8px">
        <label>操作原因（写审计）</label>
        <input v-model="reason" class="input" placeholder="如：现场卡货，强制释放站点" />
      </div>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.view { display: flex; flex-direction: column; gap: 10px; height: 100%; }
</style>
