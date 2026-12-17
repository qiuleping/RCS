import { reactive, computed } from 'vue'
import { MAPS, SCENES, CN, getGraph } from './live/maps'
import { rt, subscribe } from './live/realtime'
import { nowIso } from './live/data'

export const app = reactive({
  siteId: 'site-sh-01',
  mapId: '',
  sceneId: '',
  floorId: 1,
  specOpen: false,
  toasts: [],
  taskKeyword: '',
  restoreMap: null,
  alarmFocusId: null
})

const fallbackMap = { id: '', code: '—', name: '加载中', floors: 1, sceneIds: [] }
export const currentMap = computed(() => MAPS.find(m => m.id === app.mapId) || MAPS[0] || fallbackMap)
export const currentScene = computed(() => SCENES.find(s => s.id === app.sceneId) || SCENES[0] || { id: '', code: '—', name: '加载中' })
export const floors = computed(() => Array.from({ length: currentMap.value.floors || 1 }, (_, i) => ({ floorId: i + 1, name: `${i + 1}F` })))

export function pushToast ({ kind = 'info', title, message = '', meta = '', timeout = 5200 }) {
  const id = 't' + Math.random().toString(36).slice(2)
  app.toasts.push({ id, kind, title, message, meta })
  if (timeout) setTimeout(() => dismissToast(id), timeout)
  return id
}
export function dismissToast (id) {
  const i = app.toasts.findIndex(t => t.id === id)
  if (i >= 0) app.toasts.splice(i, 1)
}

export function switchMap (id) {
  const map = MAPS.find(m => m.id === id)
  if (!map) return
  app.mapId = id
  if (!(map.sceneIds || []).includes(app.sceneId)) app.sceneId = (map.sceneIds || [])[0] || app.sceneId
  if (app.floorId > map.floors) app.floorId = map.floors || 1
  subscribe(id)
  getGraph(id)
  pushToast({ kind: 'ok', title: '地图已切换', message: `${map.name} · 数据已重新订阅（UI-001 ≤1s）`, meta: `mapId=${id} · ws subscribe`, timeout: 3000 })
}

export function switchScene (id) { app.sceneId = id }

export function switchFloor (f) {
  app.floorId = Number(f)
}

/* ---------- 时间格式化（统一 Asia/Shanghai，NFR-021） ---------- */
export function fmt (v, withDate = true) {
  if (!v) return '—'
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return String(v)
  const off = new Date(d.getTime() + 8 * 3600e3)
  const date = off.toISOString().slice(5, 10)
  const time = off.toISOString().slice(11, 19)
  return withDate ? `${date} ${time}` : time
}
export function fmtMs (v) {
  if (!v) return '—'
  const d = new Date(v)
  const off = new Date(d.getTime() + 8 * 3600e3)
  return `${off.toISOString().slice(5, 10)} ${off.toISOString().slice(11, 23)}`
}
export function ago (v) {
  if (!v) return '—'
  const diff = Date.now() - new Date(v).getTime()
  if (Number.isNaN(diff)) return '—'
  if (diff < 0) return '刚刚'
  if (diff < 60e3) return `${Math.max(1, Math.round(diff / 1000))}s 前`
  if (diff < 3600e3) return `${Math.round(diff / 60e3)}min 前`
  if (diff < 86400e3) return `${Math.round(diff / 3600e3)}h 前`
  return `${Math.round(diff / 86400e3)}d 前`
}
export function dayStart (daysAgo = 0) {
  const d = new Date(Date.now() - daysAgo * 86400e3 + 8 * 3600e3)
  d.setUTCHours(0, 0, 0, 0)
  return d.toISOString().slice(0, 19) + '+08:00'
}
export const cn = (group, key) => CN[group]?.[key] || key

export function csvDownload (filename, rows) {
  const text = rows.map(r => r.map(cell => {
    const s = cell == null ? '' : String(cell)
    return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s
  }).join(',')).join('\r\n')
  const blob = new Blob(['\uFEFF' + text], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
  return rows.length - 1
}

export { rt, nowIso }
