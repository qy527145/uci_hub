export interface SessionStatus {
  id: string
  engine_type: string
  attached: boolean
  go_count: number
  last_active: string
}

export interface BackendStatus {
  addr: string
  engine_type: string
  sessions: number
  available: boolean
}

export interface Status {
  addr: string
  version: string
  uptime_sec: number
  sessions: SessionStatus[]
  backends: BackendStatus[]
}

export interface BackendConfig {
  addr: string
  engine_type?: string
  token?: string
  weight?: number
  max_sessions?: number
}

export interface Policy {
  lifecycle: string
  allocation: string
  scheduler: string
  resume_window: number
  queue_timeout: number
  shell_path: string
}

export interface Guide {
  ws_url: string
  tcp_addr: string
  auth: boolean
  shell_cmds: Record<string, string>
  version: string
  init_cmd?: string
  downloads?: string[]
}

export interface BillingInfo {
  enabled: boolean
  metering: string
  ledger: unknown
  plans: unknown
}

export interface TenantsInfo {
  enabled: boolean
  tenants: unknown[]
  quota: unknown
}
