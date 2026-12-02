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
  local?: boolean
  dynamic?: boolean
  healthy?: boolean
  last_probe?: string
  last_error?: string
}

export interface EngineConfig {
  path: string
  type?: string
  args?: string[]
  env?: string[]
  options?: Record<string, string>
  max_sessions?: number
  ready_timeout?: number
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
  auth: boolean
  engine_path?: string
  engine_type?: string
  shell_cmds: Record<string, string>
  version: string
  init_cmd?: string
  downloads?: string[]
}

export interface ServerGuide {
  ws_url: string
  register_url: string
  auth: boolean
  init_cmd: string
  run_cmd: string
  config_toml: string
  curl_cmd: string
  install_cmd: string
  health_sec: number
  version: string
  downloads: string[]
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
