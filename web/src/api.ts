import { appPath } from './base'
import type { BackendConfig, BackendStatus, BillingInfo, EngineConfig, Guide, Policy, ServerGuide, Status, TenantsInfo } from './types'

const token = new URLSearchParams(location.search).get('token') ?? ''

function url(path: string): string {
  const full = appPath(path)
  return token ? `${full}${full.includes('?') ? '&' : '?'}token=${encodeURIComponent(token)}` : full
}

const REQUEST_TIMEOUT_MS = 8000

async function request<T>(path: string, init?: RequestInit, signal?: AbortSignal): Promise<T> {
  const ctrl = new AbortController()
  const timer = setTimeout(() => ctrl.abort(new DOMException('Request timeout', 'TimeoutError')), REQUEST_TIMEOUT_MS)
  // Chain external signal into the internal controller.
  const onExternalAbort = () => ctrl.abort(signal!.reason)
  signal?.addEventListener('abort', onExternalAbort)

  try {
    const res = await fetch(url(path), {
      ...init,
      signal: ctrl.signal,
      headers: {
        ...(init?.body ? { 'Content-Type': 'application/json' } : {}),
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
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
  backends: {
    list: (signal?: AbortSignal) => request<BackendStatus[]>('/api/backends', undefined, signal),
    add: (cfg: BackendConfig) =>
      request<BackendConfig>('/api/backends', { method: 'POST', body: JSON.stringify(cfg) }),
    remove: (addr: string) =>
      request<{ removed: string }>(`/api/backends?addr=${encodeURIComponent(addr)}`, { method: 'DELETE' }),
    probe: (addr: string) =>
      request<{ probed: string }>(`/api/backends/probe?addr=${encodeURIComponent(addr)}`, { method: 'POST' }),
    setDisabled: (addr: string, disabled: boolean) =>
      request<{ addr: string; disabled: boolean }>(`/api/backends?addr=${encodeURIComponent(addr)}`, {
        method: 'PATCH',
        body: JSON.stringify({ disabled }),
      }),
  },
  engine: {
    get: (signal?: AbortSignal) => request<EngineConfig>('/api/engine', undefined, signal),
    set: (e: EngineConfig) => request<EngineConfig>('/api/engine', { method: 'PUT', body: JSON.stringify(e) }),
  },
  policy: {
    get: (signal?: AbortSignal) => request<Policy>('/api/policy', undefined, signal),
    set: (p: Policy) => request<Policy>('/api/policy', { method: 'PUT', body: JSON.stringify(p) }),
  },
  guide: (signal?: AbortSignal) => request<Guide>('/api/guide', undefined, signal),
  serverGuide: (signal?: AbortSignal) => request<ServerGuide>('/api/server-guide', undefined, signal),
  billing: (signal?: AbortSignal) => request<BillingInfo>('/api/billing', undefined, signal),
  tenants: (signal?: AbortSignal) => request<TenantsInfo>('/api/tenants', undefined, signal),
}

