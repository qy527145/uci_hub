import { appPath } from './base'
import type { EngineConfig, Guide, Status } from './types'

const token = new URLSearchParams(location.search).get('token') ?? ''
const ADMIN_KEY = 'uci_hub_admin_token'

/** The admin token lives in localStorage; it is only ever sent as a header. */
export function adminToken(): string {
  try {
    return localStorage.getItem(ADMIN_KEY) ?? ''
  } catch {
    return ''
  }
}

export function setAdminToken(value: string) {
  try {
    localStorage.setItem(ADMIN_KEY, value)
  } catch {
    // Private mode: the token then lasts for this page only.
  }
}

export function clearAdminToken() {
  try {
    localStorage.removeItem(ADMIN_KEY)
  } catch {
    // ignore
  }
}

function url(path: string): string {
  const full = appPath(path)
  return token ? `${full}${full.includes('?') ? '&' : '?'}token=${encodeURIComponent(token)}` : full
}

const REQUEST_TIMEOUT_MS = 8000

async function request<T>(path: string, init?: RequestInit, signal?: AbortSignal): Promise<T> {
  const ctrl = new AbortController()
  const timer = setTimeout(() => ctrl.abort(new DOMException('Request timeout', 'TimeoutError')), REQUEST_TIMEOUT_MS)
  const onExternalAbort = () => ctrl.abort(signal!.reason)
  signal?.addEventListener('abort', onExternalAbort)

  try {
    const res = await fetch(url(path), {
      ...init,
      signal: ctrl.signal,
      headers: {
        ...(init?.body ? { 'Content-Type': 'application/json' } : {}),
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
        ...(adminToken() ? { 'X-Admin-Token': adminToken() } : {}),
        ...init?.headers,
      },
    })
    if (!res.ok) {
      const body = await res.text()
      throw new Error(body || `HTTP ${res.status}`)
    }
    if (res.status === 204) return undefined as T
    return (await res.json()) as T
  } finally {
    clearTimeout(timer)
    signal?.removeEventListener('abort', onExternalAbort)
  }
}

export const api = {
  status: (signal?: AbortSignal) => request<Status>('/api/status', undefined, signal),
  engines: {
    list: (signal?: AbortSignal) => request<EngineConfig[]>('/api/engines', undefined, signal),
    set: (list: EngineConfig[]) => request<EngineConfig[]>('/api/engines', { method: 'PUT', body: JSON.stringify(list) }),
  },
  providers: {
    setDisabled: (node: string, disabled: boolean) =>
      request<{ node: string; disabled: boolean }>(`/api/providers?node=${encodeURIComponent(node)}`, {
        method: 'PATCH',
        body: JSON.stringify({ disabled }),
      }),
  },
  guide: (signal?: AbortSignal) => request<Guide>('/api/guide', undefined, signal),
  admin: {
    // Verifies a candidate token without storing it first.
    check: (candidate: string) =>
      request<EngineConfig[]>('/api/engines', { headers: { 'X-Admin-Token': candidate } }),
  },
}
