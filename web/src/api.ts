import type { BackendConfig, BackendStatus, BillingInfo, Guide, Policy, Status, TenantsInfo } from './types'

const token = new URLSearchParams(location.search).get('token') ?? ''

function url(path: string): string {
  return token ? `${path}${path.includes('?') ? '&' : '?'}token=${encodeURIComponent(token)}` : path
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url(path), {
    ...init,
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
}

export const api = {
  status: () => request<Status>('/api/status'),
  backends: {
    list: () => request<BackendStatus[]>('/api/backends'),
    add: (cfg: BackendConfig) =>
      request<BackendConfig>('/api/backends', { method: 'POST', body: JSON.stringify(cfg) }),
    remove: (addr: string) =>
      request<{ removed: string }>(`/api/backends?addr=${encodeURIComponent(addr)}`, { method: 'DELETE' }),
  },
  policy: {
    get: () => request<Policy>('/api/policy'),
    set: (p: Policy) => request<Policy>('/api/policy', { method: 'PUT', body: JSON.stringify(p) }),
  },
  guide: () => request<Guide>('/api/guide'),
  billing: () => request<BillingInfo>('/api/billing'),
  tenants: () => request<TenantsInfo>('/api/tenants'),
}

