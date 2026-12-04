#!/bin/sh
# install-gateway.sh — install the hub on this machine.
#
#   LISTEN=0.0.0.0:11717 TOKEN=secret ENGINE_PATH=/opt/pikafish \
#     sh scripts/install-gateway.sh
#
# Placeholders, all optional except GATEWAY_BIN/GATEWAY_URL:
#   GATEWAY_BIN    local uci_gateway binary (skips download)
#   GATEWAY_URL    download URL for uci_gateway
#   LISTEN         listen address (default 0.0.0.0:11717)
#   TOKEN          shared token for ws-ucinet peers and the admin API
#   ENGINE_PATH    local UCI engine (omit for a pure scheduler)
#   ENGINE_NAME    display name (default pikafish)
#   THREADS/HASH   engine options when ENGINE_PATH is set
#   MAX_SESSIONS   local engine concurrency (default 4)

set -eu

GATEWAY_BIN="${GATEWAY_BIN:-}"
GATEWAY_URL="${GATEWAY_URL:-}"
LISTEN="${LISTEN:-0.0.0.0:11717}"
TOKEN="${TOKEN:-}"
ENGINE_PATH="${ENGINE_PATH:-}"
ENGINE_NAME="${ENGINE_NAME:-pikafish}"
THREADS="${THREADS:-8}"
HASH="${HASH:-1024}"
MAX_SESSIONS="${MAX_SESSIONS:-4}"
CONF_DIR="${CONF_DIR:-/etc/uci_hub}"
BIN_DIR="${BIN_DIR:-/usr/local/bin}"
HOST="$(printf '%s' "$LISTEN" | sed 's/:[0-9]*$//')"
PORT="$(printf '%s' "$LISTEN" | sed 's/.*://')"

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" = "0" ] || die "run as root (sudo): this installs a systemd unit"

mkdir -p "$CONF_DIR" "$BIN_DIR"

if [ -n "$GATEWAY_BIN" ]; then
    say "installing uci_gateway from $GATEWAY_BIN"
    install -m 0755 "$GATEWAY_BIN" "$BIN_DIR/uci_gateway"
else
    [ -n "$GATEWAY_URL" ] || die "set GATEWAY_BIN or GATEWAY_URL"
    say "downloading uci_gateway"
    tmp="$(mktemp)"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$GATEWAY_URL" -o "$tmp"
    else
        wget -qO "$tmp" "$GATEWAY_URL"
    fi
    install -m 0755 "$tmp" "$BIN_DIR/uci_gateway"
    rm -f "$tmp"
fi

set -- --host "$HOST" --port "$PORT"
[ -n "$TOKEN" ] && set -- "$@" --token "$TOKEN"
[ -n "$ENGINE_PATH" ] && set -- "$@" --engine-path "$ENGINE_PATH" --engine-max-sessions "$MAX_SESSIONS"
"$BIN_DIR/uci_gateway" init --config "$CONF_DIR/gateway.toml" "$@"

# Engine options and a display name are file-only.
if [ -n "$ENGINE_PATH" ]; then
    cat >>"$CONF_DIR/gateway.toml" <<EOF

[engine.options]
Threads = "$THREADS"
Hash = "$HASH"
EOF
fi

cat >/etc/systemd/system/uci_gateway.service <<EOF
[Unit]
Description=uci_gateway (ws-ucinet hub)
After=network-online.target

[Service]
ExecStart=$BIN_DIR/uci_gateway --config $CONF_DIR/gateway.toml
Restart=always
RestartSec=2

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now uci_gateway.service

say "gateway listening on $LISTEN"
say "console: http://127.0.0.1:$PORT/"
if [ -n "$TOKEN" ]; then
    say "token: $TOKEN"
fi
if [ -z "$ENGINE_PATH" ]; then
    say "no local engine: attach compute with scripts/install-compute.sh"
fi
