#!/bin/sh
# install-node.sh — turn a bare machine into a uci_hub compute node.
#
# Placeholders are intentional; fill them in or export them first:
#   ENGINE_URL   download URL for the engine binary (pikafish/stockfish/...)
#   NNUE_URL     download URL for the NNUE weights (optional)
#   ENGINE_PATH  where the engine binary will live (e.g. /opt/uci_hub/pikafish)
#   ENGINE_NAME  engine type label reported to the Gateway (default: pikafish)
#   HUB_BIN      local uci_hub binary to install (skips release download)
#   HUB_URL      download URL for a uci_hub release (optional)
#   LISTEN       node listen address (default: 0.0.0.0:1717)
#   TOKEN        shared bearer token (optional)
#   THREADS      engine Threads option (default: 8)
#   HASH         engine Hash option (default: 1024)
#   MAX_SESSIONS max concurrent sessions (default: 4)
#
# Usage: ENGINE_URL=... NNUE_URL=... ENGINE_PATH=... sh scripts/install-node.sh

set -eu

ENGINE_URL="${ENGINE_URL:-}"
NNUE_URL="${NNUE_URL:-}"
ENGINE_PATH="${ENGINE_PATH:-/opt/uci_hub/engine}"
ENGINE_NAME="${ENGINE_NAME:-pikafish}"
HUB_BIN="${HUB_BIN:-}"
HUB_URL="${HUB_URL:-}"
LISTEN="${LISTEN:-0.0.0.0:1717}"
TOKEN="${TOKEN:-}"
THREADS="${THREADS:-8}"
HASH="${HASH:-1024}"
MAX_SESSIONS="${MAX_SESSIONS:-4}"
CONF_DIR="${CONF_DIR:-/etc/uci_hub}"
LOG_DIR="${LOG_DIR:-/var/log/uci_hub}"
BIN_DIR="${BIN_DIR:-/usr/local/bin}"

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" = "0" ] || die "run as root (sudo) so the node can install and register a service"

mkdir -p "$CONF_DIR" "$LOG_DIR" "$(dirname "$ENGINE_PATH")" "$BIN_DIR"

# 1. uci_hub runtime ---------------------------------------------------------
if [ -n "$HUB_BIN" ]; then
    say "installing uci_hub from $HUB_BIN"
    install -m 0755 "$HUB_BIN" "$BIN_DIR/uci_hub"
elif [ -n "$HUB_URL" ]; then
    say "downloading uci_hub from $HUB_URL"
    tmp="$(mktemp)"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$HUB_URL" -o "$tmp"
    else
        wget -qO "$tmp" "$HUB_URL"
    fi
    install -m 0755 "$tmp" "$BIN_DIR/uci_hub"
    rm -f "$tmp"
elif command -v uci_hub >/dev/null 2>&1; then
    say "using existing uci_hub at $(command -v uci_hub)"
else
    die "set HUB_BIN or HUB_URL (or build with: go build -o /usr/local/bin/uci_hub ./cmd/uci_hub)"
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

# 3. node.toml ---------------------------------------------------------------
say "writing $CONF_DIR/node.toml"
{
    printf 'role = "node"\n'
    printf 'listen = "%s"\n' "$LISTEN"
    printf 'token = "%s"\n' "$TOKEN"
    printf 'engine_path = "%s"\n' "$ENGINE_PATH"
    printf 'engine_type = "%s"\n' "$ENGINE_NAME"
    printf 'max_sessions = %s\n' "$MAX_SESSIONS"
    printf 'queueing = false\n\n'
    printf '[options]\n'
    printf 'Threads = "%s"\n' "$THREADS"
    printf 'Hash = "%s"\n' "$HASH"
    if [ -n "$NNUE_PATH" ]; then
        printf 'EvalFile = "%s"\n' "$NNUE_PATH"
    fi
} > "$CONF_DIR/node.toml"

# 4. service -----------------------------------------------------------------
install_systemd() {
    cat > /etc/systemd/system/uci_hub-node.service <<EOF
[Unit]
Description=uci_hub compute node
After=network-online.target

[Service]
ExecStart=$BIN_DIR/uci_hub node --config $CONF_DIR/node.toml
Restart=always
RestartSec=2
LimitNOFILE=65536
StandardOutput=append:$LOG_DIR/node.log
StandardError=append:$LOG_DIR/node.log

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable --now uci_hub-node
}

install_launchd() {
    plist=/Library/LaunchDaemons/io.ucihub.node.plist
    cat > "$plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>io.ucihub.node</string>
  <key>ProgramArguments</key>
  <array>
    <string>$BIN_DIR/uci_hub</string>
    <string>node</string>
    <string>--config</string>
    <string>$CONF_DIR/node.toml</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>$LOG_DIR/node.log</string>
  <key>StandardErrorPath</key><string>$LOG_DIR/node.log</string>
</dict>
</plist>
EOF
    launchctl bootout system/io.ucihub.node >/dev/null 2>&1 || true
    launchctl bootstrap system "$plist"
}

if command -v systemctl >/dev/null 2>&1; then
    install_systemd
elif command -v launchctl >/dev/null 2>&1; then
    install_launchd
else
    say "no systemd/launchd; starting in background with nohup"
    nohup "$BIN_DIR/uci_hub" node --config "$CONF_DIR/node.toml" >> "$LOG_DIR/node.log" 2>&1 &
    printf '%s\n' "$!" > "$LOG_DIR/node.pid"
fi

# 5. gateway onboarding hint --------------------------------------------------
addr="$(printf '%s' "$LISTEN" | sed 's/^0\.0\.0\.0://; s/^\[::\]://')"
host="$(hostname 2>/dev/null || printf 'THIS_HOST')"
say "node is up. add this to gateway.toml:"
printf '\n[[backends]]\naddr = "%s:%s"\nengine_type = "%s"\nweight = 1\nmax_sessions = %s\n' "$host" "$addr" "$ENGINE_NAME" "$MAX_SESSIONS"
[ -n "$TOKEN" ] && printf 'token = "%s"\n' "$TOKEN"
