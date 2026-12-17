<script setup>
import { ref, computed, onMounted, watch } from 'vue'
import Drawer from '../components/Drawer.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import StatusPill from '../components/StatusPill.vue'
import Glyph from '../components/Glyph.vue'
import { api } from '../live/api'
import { dataset, vehiclesById } from '../live/data'
import { getGraph, VEHICLE_TYPES, ENUMS } from '../live/maps'
import { app, currentMap, fmtMs, ago, pushToast, toastError, cn } from '../store'
import { rt } from '../live/realtime'

const filters = ref({ status: [], type: '', areaId: '', keyword: '' })
const sel = ref(null)
const loading = ref(false)
const busy = ref(false)
const reason = ref('')
const dialog = ref({ open: false, kind: 'warn', title: '', text: '', confirmText: '确认', action: null })
const COMMANDS = [
  { key: 'pause', label: '暂停', needReason: true },
  { key: 'resume', label: '恢复', needReason: false },
  { key: 'cancel_task', label: '取消任务', needReason: true },
  { key: 'to_standby', label: '去待命', needReason: false },
  { key: 'to_charge', label: '去充电', needReason: false },
  { key: 'manual', label: '人工模式', needReason: true },
  { key: 'auto', label: '自动模式', needReason: false }
]

const areas = computed(() => (getGraph(app.mapId).areas || []))
const list = computed(() => {
  void rt.revision
  const kw = filters.value.keyword.trim().toLowerCase()
  return dataset.vehicles
    .filter(v => v.mapId === app.mapId)
    .filter(v => !filters.value.status.length || filters.value.status.includes(v.status))
    .filter(v => !filters.value.type || v.typeCode === filters.value.type)
    .filter(v => !filters.value.areaId || v.position?.areaId === filters.value.areaId)
    .filter(v => !kw || v.code.toLowerCase().includes(kw) || (v.taskId || '').includes(kw))
    .sort((a, b) => a.code.localeCompare(b.code))
})
const counts = computed(() => {
  const out = { total: list.value.length }
  ENUMS.agvStatus.forEach(s => { out[s] = list.value.filter(v => v.status === s).length })
  return out
})
const selLive = computed(() => sel.value ? vehiclesById.get(sel.value.id) || sel.value : null)
const cmd = computed(() => {
  if (!sel.value) return null
  return Object.values(rt.commands).filter(c => c.vehicleId === sel.value.id).slice(-1)[0] || null
})
const offline = computed(() => sel.value?.status === 'offline' || sel.value?.lifecycle !== 'active')

async function load () {
  loading.value = true
  try {
    await api.listVehicles({ mapId: app.mapId, limit: 5000 })
  } catch (e) {
    toastError('车辆列表加载失败', e)
  } finally { loading.value = false }
}
async function open (v) {
  sel.value = v
  reason.value = ''
  try {
    const res = await api.getVehicle(v.id)
    sel.value = res.data
  } catch { /* 保留列表数据 */ }
}
function toggleStatus (s) {
  const i = filters.value.status.indexOf(s)
  i >= 0 ? filters.value.status.splice(i, 1) : filters.value.status.push(s)
}
function ask (c) {
  if (!sel.value) return
  if (offline.value) {
    pushToast({ kind: 'warn', title: '车辆不可控制', message: '离线/非 active 车辆禁止下发控制（VEH-007）', meta: `status=${sel.value.status} · lifecycle=${sel.value.lifecycle}` })
    return
  }
  reason.value = ''
  dialog.value = {
    open: true, kind: c.needReason ? 'danger' : 'warn',
    title: `车辆控制 · ${sel.value.code}`,
    text: `下发「${c.label}」（command=${c.key}）。需二次确认；后续经 WS vehicle.command 推送 issued/acked/failed 三态，超时 5s 标记 failed。`,
    confirmText: '下发指令',
    needReason: c.needReason,
    action: async () => {
      if (c.needReason && !reason.value.trim()) { pushToast({ kind: 'warn', title: '请填写操作原因' }); return }
      busy.value = true
      try {
        const res = await api.controlVehicle(sel.value.id, c.key, { reason: reason.value.trim() })
        const cid = res.data?.commandId
        if (cid) rt.commands[cid] = { vehicleId: sel.value.id, state: res.data.state || 'issued', command: c.key, at: new Date().toISOString() }
        dialog.value.open = false
        pushToast({
          kind: res.compat ? 'warn' : 'ok',
          title: res.compat ? '指令已按兼容指令集下发' : '指令已下发',
          message: `${c.key} → ${res.data?.state || 'issued'} · timeout=${res.data?.timeoutMs || 5000}ms`,
          meta: res.compat ? `当前 BFF 仍为旧指令集（${res.data.legacyCommand}），待 I-03 联调` : 'POST /vehicles/{id}/control'
        })
        await load()
      } catch (e) {
        toastError('指令下发失败', e)
      } finally { busy.value = false }
    }
  }
}
onMounted(load)
watch(() => app.mapId, load)
</script>

<template>
  <div class="view">
    <header class="view-hd">
      <div class="titles">
        <h1>车辆管理 <em>FLEET</em></h1>
        <span class="sub">状态与电量 ≤2s 更新 · 离线车辆显著区分且禁止控制 · {{ currentMap.code }}</span>
      </div>
      <div class="spacer" />
      <span class="chip mono">{{ list.length }} / {{ counts.total }}</span>
      <button class="btn" :disabled="loading" @click="load"><span v-if="loading" class="spin" />刷新</button>
    </header>

    <div class="panel" style="flex:1;min-height:0;display:flex;flex-direction:column">
      <div class="panel-hd">
        <div class="flex" style="gap:4px">
          <button v-for="s in ENUMS.agvStatus" :key="s" class="btn sm" :class="{ on: filters.status.includes(s) }" @click="toggleStatus(s)">
            {{ cn('agvStatus', s) }} <span class="mono-xs">{{ counts[s] || 0 }}</span>
          </button>
        </div>
        <div class="right flex">
          <select v-model="filters.type" class="select" style="width:130px">
            <option value="">全部车型</option>
            <option v-for="t in VEHICLE_TYPES" :key="t.code" :value="t.code">{{ t.name }}</option>
          </select>
          <select v-model="filters.areaId" class="select" style="width:100px">
            <option value="">全部区域</option>
            <option v-for="a in areas" :key="a.areaId" :value="a.areaId">{{ a.areaId }}</option>
          </select>
          <input v-model="filters.keyword" class="input" style="width:170px" placeholder="编码 / 任务 ID" />
        </div>
      </div>
      <div class="tbl-wrap scroll" style="flex:1">
        <table class="tbl">
          <thead><tr><th style="width:92px">车辆</th><th style="width:88px">状态</th><th style="width:120px">电量</th><th style="width:120px">车型</th><th style="width:110px">位置</th><th>任务</th><th style="width:110px">心跳</th></tr></thead>
          <tbody>
            <tr v-for="v in list" :key="v.id" :class="{ sel: sel?.id === v.id, zero: v.status === 'offline' }" @click="open(v)">
              <td class="mono strong">{{ v.code }}</td>
              <td><StatusPill :value="v.status" group="agvStatus" /></td>
              <td>
                <div class="bat"><i :style="{ width: (v.battery || 0) + '%', background: v.battery < 20 ? 'var(--red)' : v.battery < 50 ? 'var(--amber)' : 'var(--green)' }" /></div>
                <span class="mono-xs">{{ v.battery }}%</span>
              </td>
              <td class="fs11">{{ v.typeName || v.typeCode }}</td>
              <td class="mono-xs">{{ v.position?.floorId }}F · {{ v.position?.areaId || '—' }}<br />{{ v.position?.stationId || '—' }}</td>
              <td class="mono-xs">{{ v.taskId ? v.taskId.slice(0, 12) + '…' : '—' }}</td>
              <td class="mono-xs" :style="ago(v.lastHeartbeatAt).includes('前') ? '' : 'color:var(--red)'">{{ ago(v.lastHeartbeatAt) }}</td>
            </tr>
          </tbody>
        </table>
        <div v-if="!list.length && !loading" class="empty">当前筛选无车辆</div>
      </div>
    </div>

    <Drawer v-if="selLive" :title="selLive.code" :subtitle="`${selLive.typeCode} · ${selLive.mapCode} · ${selLive.protocol}`" width="520px" @close="sel = null">
      <template #title><StatusPill :value="selLive.status" group="agvStatus" /><span style="font-size:14px">{{ selLive.code }}</span></template>
      <div class="kv">
        <div><div class="k">电量</div><div class="v mono">{{ selLive.battery }}%</div></div>
        <div><div class="k">车型</div><div class="v">{{ selLive.typeName || selLive.typeCode }}</div></div>
        <div><div class="k">位置</div><div class="v mono">{{ selLive.position?.floorId }}F · {{ selLive.position?.stationId || '—' }} · {{ selLive.position?.areaId || '—' }}</div></div>
        <div><div class="k">坐标</div><div class="v mono">{{ selLive.position?.x?.toFixed?.(2) }}, {{ selLive.position?.y?.toFixed?.(2) }} · yaw {{ selLive.position?.yaw }}</div></div>
        <div><div class="k">任务</div><div class="v mono">{{ selLive.taskId || '—' }}</div></div>
        <div><div class="k">生命周期</div><div class="v mono">{{ selLive.lifecycle }}</div></div>
        <div><div class="k">协议</div><div class="v mono">{{ selLive.protocol }} · FW {{ selLive.protocolMeta?.firmware || '—' }}</div></div>
        <div><div class="k">心跳</div><div class="v mono">{{ fmtMs(selLive.lastHeartbeatAt) }}</div></div>
      </div>
      <div v-if="cmd" class="warn-box">
        <Glyph name="info" :size="14" /> 最近指令 {{ cmd.command }} · {{ cmd.state }} {{ cmd.error ? '· ' + cmd.error : '' }}
      </div>
      <div v-if="offline" class="danger-box"><Glyph name="alarm" :size="14" /> 离线/非 active 车辆不可下发控制（VEH-007 判据 3）。</div>
      <div class="sec-title">控制指令 <span class="right mono-xs">二次确认 · WS 三态回执</span></div>
      <div class="cmd-grid">
        <button v-for="c in COMMANDS" :key="c.key" class="btn sm" :disabled="offline || busy" @click="ask(c)">{{ c.label }}</button>
      </div>
    </Drawer>

    <ConfirmDialog :open="dialog.open" :title="dialog.title" :kind="dialog.kind" :confirm-text="dialog.confirmText" :busy="busy" @close="dialog.open = false" @confirm="dialog.action && dialog.action()">
      <div class="fs12 dim" style="line-height:1.65">{{ dialog.text }}</div>
      <div v-if="dialog.needReason" class="field" style="margin-top:8px">
        <label>操作原因（写审计）</label>
        <input v-model="reason" class="input" placeholder="如：现场异常，需暂停车辆" />
      </div>
    </ConfirmDialog>
  </div>
</template>

<style scoped>
.view { display: flex; flex-direction: column; gap: 10px; height: 100%; }
.bat { height: 4px; background: var(--line-soft); width: 80px; display: inline-block; margin-right: 6px; vertical-align: middle; }
.bat i { display: block; height: 100%; }
.cmd-grid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 5px; }
</style>
