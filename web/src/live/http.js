// 真实 BFF 访问层：JWT 自动登录/刷新 + 统一信封解包。
const BASE = '/api/v1'
const STORAGE_KEY = 'rcs.tokens.v1'

let tokens = null
try {
  tokens = JSON.parse(localStorage.getItem(STORAGE_KEY) || 'null')
} catch { tokens = null }

let loginPromise = null
const listeners = new Set()

export function onAuthChange (fn) { listeners.add(fn) }

function saveTokens (t) {
  tokens = t
  if (t) localStorage.setItem(STORAGE_KEY, JSON.stringify(t))
  else localStorage.removeItem(STORAGE_KEY)
  listeners.forEach(fn => fn(t))
}

export function currentUser () { return tokens?.user || null }
export function accessToken () { return tokens?.accessToken || null }

async function login (username = 'ops.wang', password = 'Rcs@12345') {
  const resp = await fetch(`${BASE}/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username, password })
  })
  const body = await resp.json().catch(() => ({}))
  if (!resp.ok || body.code !== 'OK') {
    const err = new Error(body.message || '登录失败')
    err.code = body.code
    throw err
  }
  saveTokens(body.data)
  return body.data
}

async function ensureLogin () {
  if (tokens?.accessToken) return
  if (!loginPromise) {
    loginPromise = login().catch(err => {
      console.warn('[rcs] 自动登录失败，请确认后端与演示账号已就绪', err)
      throw err
    }).finally(() => { loginPromise = null })
  }
  await loginPromise
}

let refreshPromise = null
async function refresh () {
  if (!tokens?.refreshToken) return ensureLogin()
  if (!refreshPromise) {
    refreshPromise = fetch(`${BASE}/auth/refresh`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ refreshToken: tokens.refreshToken })
    }).then(async resp => {
      const body = await resp.json().catch(() => ({}))
      if (!resp.ok || body.code !== 'OK') throw new Error(body.message || 'refresh failed')
      saveTokens(body.data)
    }).finally(() => { refreshPromise = null })
  }
  return refreshPromise
}

function qs (query) {
  if (!query) return ''
  const parts = []
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null || v === '') continue
    if (Array.isArray(v)) {
      if (!v.length) continue
      parts.push(`${encodeURIComponent(k)}=${encodeURIComponent(v.join(','))}`)
    } else {
      parts.push(`${encodeURIComponent(k)}=${encodeURIComponent(v)}`)
    }
  }
  return parts.length ? `?${parts.join('&')}` : ''
}

export async function request (path, { method = 'GET', body, query, auth = true, retry = true } = {}) {
  if (auth) await ensureLogin()
  const headers = { Accept: 'application/json' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (auth && tokens?.accessToken) headers.Authorization = `Bearer ${tokens.accessToken}`
  const resp = await fetch(BASE + path + qs(query), {
    method, headers, body: body === undefined ? undefined : JSON.stringify(body)
  })
  if (resp.status === 401 && auth && retry) {
    try { await refresh() } catch { saveTokens(null); await login() }
    return request(path, { method, body, query, auth, retry: false })
  }
  const payload = await resp.json().catch(() => ({ code: 'RCS-9001', message: '响应解析失败' }))
  if (!resp.ok || payload.code !== 'OK') {
    const err = new Error(payload.message || `HTTP ${resp.status}`)
    err.code = payload.code
    err.status = resp.status
    err.traceId = payload.traceId
    throw err
  }
  return { code: payload.code, data: payload.data, page: payload.page, traceId: payload.traceId }
}

export async function wsTicket () {
  return (await request('/realtime/ticket')).data
}

export { BASE }
