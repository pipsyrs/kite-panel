#!/usr/bin/env bash
# KitePanel installer for Ubuntu 22.04/24.04/26.04 and Debian 12/13 (amd64, arm64).
#   curl -fsSL https://raw.githubusercontent.com/pipsyrs/kite-panel/main/scripts/install.sh | sudo bash
# Options (env): KITEPANEL_PORT=<port> (default: a random free port)  KITEPANEL_VERSION=latest  KITEPANEL_REPO=pipsyrs/kite-panel
#                KITEPANEL_TARBALL=/path/to/kitepanel_linux_<arch>.tar.gz (offline / local build)
set -euo pipefail

REPO="${KITEPANEL_REPO:-pipsyrs/kite-panel}"
RELEASE_KEY="MCowBQYDK2VwAyEA/Gl8oxQCdeq1Bbr2vdzcuqgVV9XXTPev1r8fVfAiU/I="  # ed25519, the same as in the panel
KP_VERSION="${KITEPANEL_VERSION:-latest}"
PORT="${KITEPANEL_PORT:-}"

say() { printf '\033[1;35m==>\033[0m %s\n' "$*"; }
die() { printf '\033[1;31merror:\033[0m %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" -eq 0 ] || die "run as root (sudo)"
# Read os-release in a subshell: it defines VERSION, NAME, ... that would clobber ours.
OS_ID="$(. /etc/os-release && echo "${ID:-}:${VERSION_ID:-}")"
OS_NAME="$(. /etc/os-release && echo "${PRETTY_NAME:-unknown}")"
case "$OS_ID" in
  ubuntu:22.04|ubuntu:24.04|ubuntu:26.04|debian:12|debian:13) ;;
  *) die "unsupported OS $OS_NAME. Supported: Ubuntu 22.04/24.04/26.04, Debian 12/13" ;;
esac
case "$(uname -m)" in
  x86_64) ARCH=amd64 ;; aarch64|arm64) ARCH=arm64 ;; *) die "unsupported architecture $(uname -m)" ;;
esac
command -v systemctl >/dev/null || die "systemd is required"

say "Installing prerequisites"
apt-get update -qq
DEBIAN_FRONTEND=noninteractive apt-get install -y -qq ca-certificates curl openssl tar logrotate >/dev/null

TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
if [ -n "${KITEPANEL_TARBALL:-}" ]; then
  cp "$KITEPANEL_TARBALL" "$TMP/kp.tar.gz"
else
  if [ "$KP_VERSION" = latest ]; then
    URL="https://github.com/$REPO/releases/latest/download/kitepanel_linux_$ARCH.tar.gz"
  else
    URL="https://github.com/$REPO/releases/download/v$KP_VERSION/kitepanel_linux_$ARCH.tar.gz"
  fi
  say "Downloading $URL"
  curl -fsSL --retry 3 -o "$TMP/kp.tar.gz" "$URL"
  curl -fsSL --retry 3 -o "$TMP/kp.tar.gz.sha256" "$URL.sha256"
  (cd "$TMP" && echo "$(cut -d' ' -f1 kp.tar.gz.sha256)  kp.tar.gz" | sha256sum -c --quiet) || die "checksum mismatch"
  # The checksum comes from the same place as the file: only the signature proves who made it.
  if [ "$REPO" = pipsyrs/kite-panel ]; then
    curl -fsSL --retry 3 -o "$TMP/kp.sig" "$URL.sig"
    printf -- '-----BEGIN PUBLIC KEY-----\n%s\n-----END PUBLIC KEY-----\n' "$RELEASE_KEY" > "$TMP/key.pem"
    base64 -d "$TMP/kp.sig" > "$TMP/kp.sig.bin" 2>/dev/null &&
      openssl pkeyutl -verify -pubin -inkey "$TMP/key.pem" -rawin -in "$TMP/kp.tar.gz" -sigfile "$TMP/kp.sig.bin" >/dev/null 2>&1 ||
      die "the signature of this release is not valid: nothing was installed"
  fi
fi
tar -C "$TMP" -xzf "$TMP/kp.tar.gz"

say "Creating user and directories"
id kitepanel >/dev/null 2>&1 || useradd --system --home /var/lib/kitepanel --shell /usr/sbin/nologin kitepanel
install -d -o kitepanel -g kitepanel -m 0750 /var/lib/kitepanel
# Root-owned: the root agent executes from /opt/kitepanel/bin, so the panel user must not write there.
install -d -o root -g root -m 0755 /opt/kitepanel /opt/kitepanel/bin
# The panel binary lives in its own directory so self-update can replace it.
install -d -o kitepanel -g kitepanel -m 0755 /opt/kitepanel/panel
# Passable, not listable: website users start their apps from /etc/kitepanel/apps.
install -d -m 0751 -g kitepanel /etc/kitepanel
PANEL=/opt/kitepanel/panel/kitepanel
# Keep the version before for "roll back", and for the panel itself when it cannot update its database.
# Its folder belongs to the panel's user: rename, so no link in there is followed.
if [ -x "$PANEL" ] && ! cmp -s "$PANEL" "$TMP/kitepanel" && runuser -u kitepanel -- "$PANEL" version >/dev/null 2>&1; then
  mv -fT "$PANEL" "$PANEL.bak"
fi
install -T -o kitepanel -g kitepanel -m 0755 "$TMP/kitepanel" "$PANEL"
install -o root -g root -m 0755 "$TMP/kite-agent-linux-$ARCH" /opt/kitepanel/bin/kite-agent
rm -f /opt/kitepanel/bin/kitepanel /opt/kitepanel/bin/kite-agent-linux-*  # layout of v0.1

# Port: kept from a previous install > explicit > random free port (harder to find by scanners).
if [ -f /etc/kitepanel/env ]; then
  CUR="$(sed -n 's/^KITEPANEL_ADDR=.*:\([0-9]*\)$/\1/p' /etc/kitepanel/env)"
  if [ -n "$CUR" ]; then
    if [ -n "$PORT" ] && [ "$PORT" != "$CUR" ]; then
      say "The panel keeps port $CUR (KITEPANEL_PORT=$PORT is only used by a new install)"
    fi
    PORT="$CUR"
  fi
fi
if [ -z "$PORT" ]; then
  for _ in $(seq 1 50); do
    p=$(( 20000 + $(od -An -N2 -tu2 /dev/urandom | tr -d ' ') % 40000 ))
    if ! ss -Hltn "sport = :$p" 2>/dev/null | grep -q .; then PORT=$p; break; fi
  done
fi
case "$PORT" in ''|*[!0-9]*) die "could not choose a port; set KITEPANEL_PORT" ;; esac

if [ ! -f /etc/kitepanel/env ]; then
  printf 'KITEPANEL_ADDR=:%s\nKITEPANEL_DATA=/var/lib/kitepanel\n' "$PORT" > /etc/kitepanel/env
  chmod 0640 /etc/kitepanel/env; chgrp kitepanel /etc/kitepanel/env
fi

say "Installing systemd services"
cat > /etc/systemd/system/kitepanel.service <<'UNIT'
[Unit]
Description=KitePanel controller
After=network-online.target
Wants=network-online.target

[Service]
User=kitepanel
Group=kitepanel
EnvironmentFile=-/etc/kitepanel/env
ExecStart=/opt/kitepanel/panel/kitepanel serve
Restart=always
RestartSec=3
UMask=0077
# Hardening: the controller never needs root; privileged work is done by kite-agent.
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
ProtectKernelLogs=true
ProtectClock=true
ProtectHostname=true
ProtectProc=invisible
RestrictNamespaces=true
RestrictRealtime=true
MemoryDenyWriteExecute=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallErrorNumber=EPERM
ReadWritePaths=/var/lib/kitepanel /opt/kitepanel/panel
AmbientCapabilities=CAP_NET_BIND_SERVICE
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable kitepanel
systemctl restart kitepanel  # a re-run of the installer must start the new binary
sleep 2

# Connect the root agent that applies changes on this host.
if [ ! -f /etc/kite-agent/agent.json ]; then
  say "Connecting the local agent"
  OUT="$(sudo -u kitepanel env $(cat /etc/kitepanel/env | xargs) /opt/kitepanel/panel/kitepanel add-server "$(hostname)")"
  TOKEN="$(echo "$OUT" | sed -n 's/^token=//p')"; FP="$(echo "$OUT" | sed -n 's/^fingerprint=//p')"
  install -d -m 0700 /etc/kite-agent
  /opt/kitepanel/bin/kite-agent enroll --url "https://127.0.0.1:$PORT" --token "$TOKEN" --fingerprint "$FP"
  cat > /etc/systemd/system/kite-agent.service <<'UNIT'
[Unit]
Description=KitePanel Agent
After=network-online.target kitepanel.service
Wants=network-online.target

[Service]
ExecStart=/opt/kitepanel/bin/kite-agent run
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable --now kite-agent
else
  systemctl restart kite-agent || say "kite-agent did not restart: check 'systemctl status kite-agent'"  # load the new binary
fi

if command -v ufw >/dev/null && ufw status | grep -q "Status: active"; then ufw allow "$PORT/tcp" >/dev/null; fi

IP="$(curl -fsS -4 --max-time 5 https://api.ipify.org 2>/dev/null || hostname -I | awk '{print $1}')"
CRED=/var/lib/kitepanel/initial-credentials
for _ in $(seq 1 10); do [ -f "$CRED" ] && break; sleep 1; done
ENTRY="$(sed -n 's/^entrance: //p' "$CRED" 2>/dev/null || true)"
OWNER="$(sed -n 's/^username: //p' "$CRED" 2>/dev/null || true)"
PASS="$(sed -n 's/^password: //p' "$CRED" 2>/dev/null || true)"
echo
say "KitePanel is running"
echo "  =================================================================="
echo "  Panel URL:  https://$IP:$PORT$ENTRY"
if [ -n "$OWNER" ]; then
  echo "  Username:   $OWNER"
  echo "  Password:   $PASS"
fi
echo "  =================================================================="
echo "  The certificate is self-signed: accept it in your browser."
echo "  Open port $PORT/tcp in your cloud provider's firewall if it has one."
if [ -f "$CRED" ]; then echo "  These details are also in $CRED: delete it after your first login."; fi
for _ in $(seq 1 5); do [ -x /usr/local/bin/kitepanel ] && break; sleep 1; done  # written by kite-agent
if [ -x /usr/local/bin/kitepanel ]; then
  echo "  Server command (when the panel is down or you are locked out):  sudo kitepanel"
else
  echo "  Reset a password:  sudo -u kitepanel /opt/kitepanel/panel/kitepanel reset-password ${OWNER:-<username>} -data /var/lib/kitepanel"
fi
