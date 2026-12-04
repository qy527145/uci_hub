export interface SessionStatus {
  id: string
  commands: number
  go_count: number
  last_active: string
  backend?: string
}

export interface SourceStatus {
  kind: 'engine' | 'provider'
  id: string
  name: string
  capacity: number
  load: number
  parked?: number
  enabled: boolean
  available: boolean
}

export interface Status {
  addr: string
  version: string
  uptime_sec: number
  sessions: SessionStatus[]
  sources: SourceStatus[]
}

export interface EngineConfig {
  id?: string
  name?: string
  path: string
  disabled?: boolean
  args?: string[]
  env?: string[]
  options?: Record<string, string>
  max_sessions?: number
  ready_timeout?: number
}

export interface DownloadInfo {
  name: string
  os: string
  arch: string
  size: number
}

export interface Guide {
  ws_url: string
  auth: boolean
  version: string
  engines: number
  admin: boolean
  downloads: DownloadInfo[]
  client_cmd: string
  client_init: string
  compute_cmd: string
  compute_init: string
}
