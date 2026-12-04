#!/bin/sh
# install-compute.sh — turn this machine into compute for a hub.
#
# It installs (or expects) a UCI engine, writes shell.toml in server mode, and
# registers a systemd service running `uci_shell --mode server`.
#
#   GW_URL=ws://192.168.145.125:11717/uci_net TOKEN=secret \
#   ENGINE_URL=https://example.com/pikafish NNUE_URL=https://example.com/net.nnue \
#     sh scripts/install-compute.sh
#
# Placeholders:
#   GW_URL         gateway ws endpoint (required)
#   TOKEN          shared token, when the gateway has one
#   SHELL_BIN      local uci_shell binary (skips download)
#   SHELL_URL      download URL for uci_shell
#   ENGINE_URL     download URL for the engine binary
#   NNUE_URL       download URL for the NNUE weights (optional)
#   ENGINE_PATH    where the engine lives (default /opt/uci_hub/engine)
#   SLOTS          parked links / concurrent sessions (default 4)
#   THREADS/HASH   engine options
#   NODE_ID        stable identity (default derived from host + address)

set -eu

GW_URL="${GW_URL:-}"
TOKEN="${TOKEN:-}"
SHELL_BIN="${SHELL_BIN:-}"
SHELL_URL="${SHELL_URL:-}"
ENGINE_URL="${ENGINE_URL:-}"
NNUE_URL="${NNUE_URL:-}"
ENGINE_PATH="${ENGINE_PATH:-/opt/uci_hub/engine}"
SLOTS="${SLOTS:-4}"
THREADS="${THREADS:-8}"
HASH="${HASH:-512}"
NODE_ID="${NODE_ID:-}"
CONF_DIR="${CONF_DIR:-/etc/uci_hub}"
BIN_DIR="${BIN_DIR:-/usr/local/bin}"

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
fetch() {
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$1" -o "$2"
    else
        wget -qO "$2" "$1"
    fi
}

[ "$(id -u)" = "0" ] || die "run as root (sudo): this installs a systemd unit"
[ -n "$GW_URL" ] || die "set GW_URL=ws://HOST:PORT/uci_net"

mkdir -p "$CONF_DIR" "$BIN_DIR" "$(dirname "$ENGINE_PATH")"

if [ -n "$SHELL_BIN" ]; then
    say "installing uci_shell from $SHELL_BIN"
    install -m 0755 "$SHELL_BIN" "$BIN_DIR/uci_shell"
else
    [ -n "$SHELL_URL" ] || die "set SHELL_BIN or SHELL_URL"
    say "downloading uci_shell"
    tmp="$(mktemp)"
    fetch "$SHELL_URL" "$tmp"
    install -m 0755 "$tmp" "$BIN_DIR/uci_shell"
    rm -f "$tmp"
fi

if [ ! -x "$ENGINE_PATH" ]; then
    [ -n "$ENGINE_URL" ] || die "engine not found at $ENGINE_PATH and ENGINE_URL is empty"
    say "downloading engine"
    fetch "$ENGINE_URL" "$ENGINE_PATH"
    chmod 0755 "$ENGINE_PATH"
fi

if [ -n "$NNUE_URL" ]; then
    say "downloading NNUE weights"
    fetch "$NNUE_URL" "$(dirname "$ENGINE_PATH")/net.nnue"
fi

set -- --addr "$GW_URL" --mode server --engine-path "$ENGINE_PATH" --max-sessions "$SLOTS"
[ -n "$TOKEN" ] && set -- "$@" --token "$TOKEN"
[ -n "$NODE_ID" ] && set -- "$@" --node-id "$NODE_ID"
"$BIN_DIR/uci_shell" init --config "$CONF_DIR/shell.toml" "$@"

cat >>"$CONF_DIR/shell.toml" <<EOF

[engine.options]
Threads = "$THREADS"
Hash = "$HASH"
EOF

cat >/etc/systemd/system/uci_shell_compute.service <<EOF
[Unit]
Description=uci_shell compute endpoint (ws-ucinet provider)
After=network-online.target

[Service]
ExecStart=$BIN_DIR/uci_shell --config $CONF_DIR/shell.toml
Restart=always
RestartSec=2

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now uci_shell_compute.service

say "compute attached to $GW_URL with $SLOTS sessions"
say "engine: $ENGINE_PATH"
