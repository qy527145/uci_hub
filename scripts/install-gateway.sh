#!/bin/sh
# install-gateway.sh — turn a bare machine into a uci_hub compute gateway.
#
# A Gateway with engine.path set spawns one engine per session; leave it empty
# to install a pure router. Optionally register the machine as compute of an
# upstream Gateway.
#
# Placeholders are intentional; fill them in or export them first:
#   ENGINE_URL     download URL for the engine binary (pikafish/stockfish/...)
#   NNUE_URL       download URL for the NNUE weights (optional)
#   ENGINE_PATH    where the engine binary will live (default: /opt/uci_hub/engine)
#   ENGINE_NAME    engine type label reported upstream (default: pikafish)
#   GATEWAY_BIN    local uci_gateway binary to install (skips release download)
#   GATEWAY_URL    download URL for a uci_gateway release (optional)
#   LISTEN         listen address (default: 0.0.0.0:11717)
#   TOKEN          shared bearer token (optional)
#   UPSTREAM_URL   upstream gateway to dial as compute (optional)
#   UPSTREAM_MODE  provider (default) or off
#   UPSTREAM_TOKEN token presented to the upstream (optional)
#   THREADS        engine Threads option (default: 8)
#   HASH           engine Hash option (default: 1024)
#   MAX_SESSIONS   max concurrent sessions (default: 4)
#
# Usage: ENGINE_URL=... UPSTREAM_URL=... sh scripts/install-gateway.sh

set -eu

ENGINE_URL="${ENGINE_URL:-}"
NNUE_URL="${NNUE_URL:-}"
ENGINE_PATH="${ENGINE_PATH:-/opt/uci_hub/engine}"
ENGINE_NAME="${ENGINE_NAME:-pikafish}"
GATEWAY_BIN="${GATEWAY_BIN:-}"
GATEWAY_URL="${GATEWAY_URL:-}"
LISTEN="${LISTEN:-0.0.0.0:11717}"
TOKEN="${TOKEN:-}"
UPSTREAM_URL="${UPSTREAM_URL:-}"
UPSTREAM_TOKEN="${UPSTREAM_TOKEN:-}"
UPSTREAM_MODE="${UPSTREAM_MODE:-provider}"
THREADS="${THREADS:-8}"
HASH="${HASH:-1024}"
MAX_SESSIONS="${MAX_SESSIONS:-4}"
CONF_DIR="${CONF_DIR:-/etc/uci_hub}"
LOG_DIR="${LOG_DIR:-/var/log/uci_hub}"
BIN_DIR="${BIN_DIR:-/usr/local/bin}"

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" = "0" ] || die "run as root (sudo) so the gateway can install and register a service"

mkdir -p "$CONF_DIR" "$LOG_DIR" "$(dirname "$ENGINE_PATH")" "$BIN_DIR"

# 1. runtime -----------------------------------------------------------------
if [ -n "$GATEWAY_BIN" ]; then
    say "installing uci_gateway from $GATEWAY_BIN"
    install -m 0755 "$GATEWAY_BIN" "$BIN_DIR/uci_gateway"
elif [ -n "$GATEWAY_URL" ]; then
    say "downloading uci_gateway from $GATEWAY_URL"
    tmp="$(mktemp)"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$GATEWAY_URL" -o "$tmp"
    else
        wget -qO "$tmp" "$GATEWAY_URL"
    fi
    install -m 0755 "$tmp" "$BIN_DIR/uci_gateway"
    rm -f "$tmp"
elif command -v uci_gateway >/dev/null 2>&1; then
    say "using existing uci_gateway at $(command -v uci_gateway)"
else
    die "set GATEWAY_BIN or GATEWAY_URL (or build with: go build -o /usr/local/bin/uci_gateway ./cmd/uci_gateway)"
fi

# 2. engine + NNUE -----------------------------------------------------------
fetch() {
    url="$1"; dest="$2"
    say "fetching $url -> $dest"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$url" -o "$dest"
    else
        wget -qO "$dest" "$url"
    fi
}

if [ -n "$ENGINE_URL" ]; then
    fetch "$ENGINE_URL" "$ENGINE_PATH"
else
    [ -x "$ENGINE_PATH" ] || die "set ENGINE_URL or place an executable engine at $ENGINE_PATH"
fi
chmod 0755 "$ENGINE_PATH"

NNUE_PATH=""
if [ -n "$NNUE_URL" ]; then
    NNUE_PATH="$(dirname "$ENGINE_PATH")/engine.nnue"
    fetch "$NNUE_URL" "$NNUE_PATH"
fi

# 3. gateway.toml ------------------------------------------------------------
say "writing $CONF_DIR/gateway.toml"
{
    printf 'role = "gateway"\n'
    printf 'listen = "%s"\n' "$LISTEN"
    printf 'token = "%s"\n\n' "$TOKEN"
    printf '[engine]\n'
    printf 'path = "%s"\n' "$ENGINE_PATH"
    printf 'type = "%s"\n' "$ENGINE_NAME"
    printf 'max_sessions = %s\n\n' "$MAX_SESSIONS"
    printf '[engine.options]\n'
    printf 'Threads = "%s"\n' "$THREADS"
    printf 'Hash = "%s"\n' "$HASH"
    if [ -n "$NNUE_PATH" ]; then
        printf 'EvalFile = "%s"\n' "$NNUE_PATH"
    fi
    if [ -n "$UPSTREAM_URL" ]; then
        printf '\n[upstream]\n'
        printf 'url = "%s"\n' "$UPSTREAM_URL"
        printf 'token = "%s"\n' "$UPSTREAM_TOKEN"
        printf 'mode = "%s"\n' "$UPSTREAM_MODE"
    fi
} > "$CONF_DIR/gateway.toml"
chmod 0600 "$CONF_DIR/gateway.toml"

# 4. service -----------------------------------------------------------------
install_systemd() {
    cat > /etc/systemd/system/uci_hub-gateway.service <<EOF
[Unit]
Description=uci_hub gateway
After=network-online.target

[Service]
ExecStart=$BIN_DIR/uci_gateway --config $CONF_DIR/gateway.toml
Restart=always
RestartSec=2
LimitNOFILE=65536
StandardOutput=append:$LOG_DIR/gateway.log
StandardError=append:$LOG_DIR/gateway.log

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable --now uci_hub-gateway
}

install_launchd() {
    plist=/Library/LaunchDaemons/io.ucihub.gateway.plist
    cat > "$plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList 1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>io.ucihub.gateway</string>
  <key>ProgramArguments</key>
  <array>
    <string>$BIN_DIR/uci_gateway</string>
    <string>--config</string>
    <string>$CONF_DIR/gateway.toml</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>$LOG_DIR/gateway.log</string>
  <key>StandardErrorPath</key><string>$LOG_DIR/gateway.log</string>
</dict>
</plist>
EOF
    launchctl bootout system/io.ucihub.gateway >/dev/null 2>&1 || true
    launchctl bootstrap system "$plist"
}

if command -v systemctl >/dev/null 2>&1; then
    install_systemd
elif command -v launchctl >/dev/null 2>&1; then
    install_launchd
else
    say "no systemd/launchd; starting in background with nohup"
    nohup "$BIN_DIR/uci_gateway" --config "$CONF_DIR/gateway.toml" >> "$LOG_DIR/gateway.log" 2>&1 &
    printf '%s\n' "$!" > "$LOG_DIR/gateway.pid"
fi

# 5. onboarding hint ---------------------------------------------------------
addr="$(printf '%s' "$LISTEN" | sed 's/^0\.0\.0\.0://; s/^\[::\]://')"
host="$(hostname 2>/dev/null || printf 'THIS_HOST')"
say "gateway is up at ws://%s:%s/ucinet" "$host" "$addr"
if [ -z "$UPSTREAM_URL" ]; then
    say "to let another gateway use this compute, dial it instead:"
    printf '  UPSTREAM_URL=ws://UPSTREAM_HOST:11717 sh scripts/install-gateway.sh\n'
    say "or add to this gateway.toml and restart:"
    printf '\n[upstream]\nurl = "ws://UPSTREAM_HOST:11717"\nmode = "provider"\n' 
    [ -n "$TOKEN" ] && printf 'token = "%s"\n' "$TOKEN"
fi
