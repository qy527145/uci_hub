// The console can be mounted under a reverse-proxy prefix (nginx
// `location /uci_gateway/`, for instance). Everything the page touches — the
// admin API, the uci_net WebSocket, the download links — lives under that same
// prefix, so it is derived from the address the page was actually loaded from
// instead of assuming the site root.

/** Strips a trailing slash or an explicit index.html from a mount path. */
function trimMount(path: string): string {
  return path.replace(/\/index\.html?$/i, '').replace(/\/+$/, '')
}

/** The prefix the console is served under, e.g. "" or "/uci_gateway". */
export function basePath(): string {
  if (typeof location === 'undefined') return ''
  return trimMount(location.pathname)
}

/** Resolves an absolute app path against the console's mount prefix. */
export function appPath(path: string): string {
  return basePath() + path
}

function wsScheme(): string {
  if (typeof location !== 'undefined' && location.protocol === 'https:') return 'wss:'
  return 'ws:'
}

/**
 * Rebases a server-built `ws://host/path` address onto the one in the browser
 * bar: host, scheme and mount prefix all come from the page, so a gateway
 * behind TLS termination or a path prefix still hands out a reachable URL.
 * `raw` only contributes the endpoint path; without one `defaultPath` is used.
 */
export function rebaseWS(raw?: string, defaultPath = '/uci_net'): string {
  if (typeof location === 'undefined') return raw ?? `ws://HOST${defaultPath}`
  let endpoint = defaultPath
  if (raw && /^wss?:\/\//i.test(raw)) {
    try {
      const pathname = new URL(raw).pathname
      if (pathname && pathname !== '/') endpoint = pathname
    } catch {
      // Malformed: keep the default endpoint.
    }
  }
  return `${wsScheme()}//${location.host}${basePath()}${endpoint}`
}

/** Swaps a server-built address inside a command string for the rebased one. */
export function rebaseText(text: string, from: string | undefined, to: string): string {
  return from && from !== to ? text.split(from).join(to) : text
}
