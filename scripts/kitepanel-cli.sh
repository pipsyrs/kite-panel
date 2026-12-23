#!/usr/bin/env bash
# kitepanel-cli: KitePanel server command, installed by kite-agent as /usr/local/bin/kitepanel
# (short name: kp). Local changes are overwritten when the agent starts.
# It manages the services and runs the panel's recovery commands as the panel user, so it
# keeps working when the web panel is down or locks you out.
set -uo pipefail

BIN=/opt/kitepanel/panel/kitepanel
AGENT=/opt/kitepanel/bin/kite-agent
ENV_FILE=/etc/kitepanel/env
AGENT_CFG=/etc/kite-agent/agent.json
DATA=/var/lib/kitepanel
REPO="${KITEPANEL_REPO:-pipsyrs/kite-panel}"

c_ok=$'\033[1;32m'; c_err=$'\033[1;31m'; c_hi=$'\033[1;35m'; c_dim=$'\033[2m'; c_off=$'\033[0m'
[ -t 1 ] || { c_ok=; c_err=; c_hi=; c_dim=; c_off=; }
say()  { printf '%s==>%s %s\n' "$c_hi" "$c_off" "$*"; }
ok()   { printf '  %s✔%s %s\n' "$c_ok" "$c_off" "$*"; }
bad()  { printf '  %s✘%s %s\n' "$c_err" "$c_off" "$*"; }
die()  { printf '%serror:%s %s\n' "$c_err" "$c_off" "$*" >&2; exit 1; }

need_root() { [ "$(id -u)" -eq 0 ] || die "run as root: sudo kitepanel $*"; }

confirm() {
  local a
  [ "${KP_YES:-}" = 1 ] && return 0
  read -r -p "$1 [y/N] " a </dev/tty || return 1
  case "$a" in y|Y|yes|YES) return 0 ;; *) return 1 ;; esac
}

# panel runs a panel subcommand as the panel user (never as root: its binary is writable
# by that user) with the variables from the env file.
panel() {
  [ -x "$BIN" ] || die "$BIN is missing: reinstall with 'kitepanel update'"
  local vars=()
  if [ -r "$ENV_FILE" ]; then
    mapfile -t vars < <(grep -E '^KITEPANEL_[A-Z_]+=' "$ENV_FILE")
  fi
  (cd / && runuser -u kitepanel -- env "${vars[@]}" "$BIN" "$@")
}

panel_port() { sed -n 's/^KITEPANEL_ADDR=.*:\([0-9][0-9]*\)$/\1/p' "$ENV_FILE" 2>/dev/null | tail -n1; }

# healthy: the panel answers HTTP at all (an IP allow-list may answer 404 to localhost).
healthy() {
  local port code s; port="$(panel_port)"
  [ -n "$port" ] || return 1
  for s in https http; do
    code="$(curl -sk -o /dev/null -w '%{http_code}' --max-time 3 "$s://127.0.0.1:$port/api/health" 2>/dev/null)"
    [ -n "$code" ] && [ "$code" != 000 ] && return 0
  done
  return 1
}

# panel_version runs the binary as the panel user: it is writable by that user.
panel_version() { runuser -u kitepanel -- "${1:-$BIN}" version 2>/dev/null || echo missing; }

# restart_panel restarts the panel (if it is installed) and waits until it answers.
restart_panel() {
  say "Restarting the panel"
  systemctl restart kitepanel || { bad "restart failed"; journalctl -u kitepanel -n 20 --no-pager; return 1; }
  for _ in $(seq 1 15); do
    if healthy; then ok "panel is up"; return 0; fi
    sleep 1
  done
  bad "the panel does not answer yet: see 'kitepanel logs'"
  return 1
}

unit_of() {
  case "${1:-all}" in
    panel|kitepanel) echo kitepanel ;;
    agent|kite-agent) echo kite-agent ;;
    all|'') echo "kitepanel kite-agent" ;;
    *) die "unknown service '$1' (panel, agent or all)" ;;
  esac
}

cmd_status() {
  local port u; port="$(panel_port)"
  say "Services"
  for u in kitepanel kite-agent; do
    if systemctl is-active --quiet "$u"; then ok "$u: running"; else bad "$u: $(systemctl is-active "$u" 2>/dev/null)"; fi
  done
  say "Panel"
  if [ -z "$port" ]; then bad "no port in $ENV_FILE"
  elif ss -Hltn "sport = :$port" 2>/dev/null | grep -q .; then ok "listening on port $port"
  else bad "nothing listens on port $port"; fi
  if healthy; then ok "answers on 127.0.0.1:$port"; else bad "does not answer on port $port"; fi
  if command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q "Status: active"; then
    if ufw status | grep -qE "^$port(/tcp)?[[:space:]]+ALLOW"; then ok "UFW allows port $port"; else bad "UFW does not allow port $port (fix: ufw allow $port/tcp)"; fi
  fi
  say "Disk and memory"
  df -h "$DATA" 2>/dev/null | awk 'NR==2 {printf "  disk %s: %s used of %s (%s free)\n", $6, $3, $2, $4}'
  free -h 2>/dev/null | awk '/^Mem:/ {printf "  memory: %s used of %s\n", $3, $2}'
  if ! systemctl is-active --quiet kitepanel; then
    say "Last panel log lines"
    journalctl -u kitepanel -n 15 --no-pager 2>/dev/null
  fi
  echo
  echo "${c_dim}Fix a stopped service: kitepanel restart · details: kitepanel logs${c_off}"
}

cmd_info() {
  panel info || return
  local pub port entry
  pub="$(curl -fsS -4 --max-time 3 https://api.ipify.org 2>/dev/null || true)"
  port="$(panel_port)"
  entry="$(panel entrance show 2>/dev/null | sed -n 's/^Entrance path: //p')"
  if [ -n "$pub" ] && [ -n "$port" ]; then
    echo
    echo "  Public URL:      https://$pub:$port${entry:-/}"
  fi
  echo
  echo "${c_dim}Forgot the password? kitepanel reset-password <username>${c_off}"
}

cmd_port() {
  local new="${1:-}" cur
  case "$new" in ''|*[!0-9]*) die "usage: kitepanel port <1-65535>" ;; esac
  [ "$new" -ge 1 ] && [ "$new" -le 65535 ] || die "the port must be 1-65535"
  cur="$(panel_port)"
  [ "$new" = "$cur" ] && { echo "The panel already uses port $new."; return 0; }
  case "$new" in 21|22|25|53|80|443|888|3306|5432|6379|11211) die "port $new is used by other software" ;; esac
  if ss -Hltn "sport = :$new" 2>/dev/null | grep -q .; then die "port $new is already in use"; fi
  confirm "Move the panel from port ${cur:-?} to $new?" || return 1
  sed -i -E "s/^(KITEPANEL_ADDR=.*:)[0-9]+$/\1$new/" "$ENV_FILE"
  grep -q '^KITEPANEL_ADDR=' "$ENV_FILE" || printf 'KITEPANEL_ADDR=:%s\n' "$new" >> "$ENV_FILE"
  # The local agent connects to the panel by its port.
  if [ -f "$AGENT_CFG" ] && [ -n "$cur" ]; then
    sed -i -E "s#(\"url\"[[:space:]]*:[[:space:]]*\"https?://(127\.0\.0\.1|localhost|\[::1\])):$cur\"#\1:$new\"#" "$AGENT_CFG"
  fi
  if command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q "Status: active"; then
    ufw allow "$new/tcp" >/dev/null && ok "UFW: port $new allowed"
  fi
  restart_panel
  systemctl restart kite-agent || true
  echo "Open port $new/tcp in your cloud provider's firewall too, if it has one."
  [ -n "$cur" ] && echo "The old port $cur stays open in UFW; remove it later with: ufw delete allow $cur/tcp"
}

cmd_rollback() {
  [ -f "$BIN.bak" ] || die "no previous version to roll back to"
  local cur prev
  cur="$(panel_version)"
  prev="$(panel_version "$BIN.bak")"
  confirm "Roll the panel back from $cur to $prev?" || return 1
  mv -f "$BIN.bak" "$BIN"
  restart_panel
}

cmd_update() {
  local v="${1:-latest}"
  case "$v" in latest|[0-9]*.[0-9]*.[0-9]*) ;; *) die "usage: kitepanel update [latest|X.Y.Z]" ;; esac
  echo "This downloads the installer of $REPO and installs KitePanel $v."
  echo "Your data, websites and settings are kept; it also repairs missing or damaged panel files."
  confirm "Continue?" || return 1
  local tmp; tmp="$(mktemp)"
  trap 'rm -f "$tmp"' RETURN
  curl -fsSL --retry 3 -o "$tmp" "https://raw.githubusercontent.com/$REPO/main/scripts/install.sh" || die "download failed"
  KITEPANEL_VERSION="$v" KITEPANEL_REPO="$REPO" bash "$tmp"
}

usage() {
  cat <<EOF
${c_hi}KitePanel server command${c_off} (run as root; short name: kp)

  kitepanel                      menu
  kitepanel info                 panel URL, port, entrance path, users
  kitepanel status               check services, port, firewall and disk
  kitepanel start|stop|restart [panel|agent|all]
  kitepanel logs [panel|agent] [-f]
                                 last log lines (-f: follow)

Sign-in problems
  kitepanel reset-password <user>  new random password (also turns off 2FA)
  kitepanel 2fa-off <user>         turn off two-factor sign-in for a user
  kitepanel enable-user <user>     re-activate a disabled user
  kitepanel users                  list the panel users
  kitepanel entrance [show|new|off]  show, renew or remove the secret path
  kitepanel ip-allow-off           clear the IP allow-list
  kitepanel recaptcha-off          turn off reCAPTCHA on the sign-in page
  kitepanel port <number>          move the panel to another port

Repair
  kitepanel rollback               go back to the version before the last update
  kitepanel update [X.Y.Z]         reinstall/update with the installer (data is kept)
  kitepanel restore <file>         restore a panel backup
  kitepanel rotate-key             encrypt stored passwords and tokens with a new key
  kitepanel version                panel and agent versions

Set KP_YES=1 to skip the confirmation questions.
EOF
}

menu() {
  local items=(
    "Show panel info (URL, users)" "Check status" "Restart panel and agent" "Show panel logs"
    "Reset a user's password" "Turn off 2FA for a user" "New entrance path" "Remove entrance path"
    "Clear the IP allow-list" "Turn off reCAPTCHA" "Change the panel port" "Roll back the last update"
    "Reinstall / update" "Quit"
  )
  local i n u
  echo "${c_hi}KitePanel${c_off} $(panel_version)"
  for i in "${!items[@]}"; do printf '  %2d) %s\n' $((i + 1)) "${items[$i]}"; done
  read -r -p "Choose [1-${#items[@]}]: " n </dev/tty || return 0
  echo
  ask_user() { read -r -p "Username: " u </dev/tty && [ -n "$u" ] || die "a username is required"; }
  case "$n" in
    1) cmd_info ;;
    2) cmd_status ;;
    3) run restart all ;;
    4) run logs panel ;;
    5) ask_user; panel users; panel reset-password "$u" ;;
    6) ask_user; panel 2fa-off "$u" ;;
    7) run entrance new ;;
    8) run entrance off ;;
    9) run ip-allow-off ;;
    10) run recaptcha-off ;;
    11) read -r -p "New port: " u </dev/tty; cmd_port "$u" ;;
    12) cmd_rollback ;;
    13) cmd_update ;;
    *) return 0 ;;
  esac
}

run() {
  local cmd="${1:-}"; shift || true
  case "$cmd" in
    help|-h|--help) usage; return ;;
    ''|info|status|start|stop|restart|logs|users|reset-password|2fa-off|enable-user|entrance|ip-allow-off) ;;
    recaptcha-off|port|rollback|update|reinstall|repair|restore|rotate-key|version) ;;
    *) printf '%serror:%s unknown command "%s"\n\n' "$c_err" "$c_off" "$cmd" >&2; usage >&2; return 2 ;;
  esac
  need_root "$cmd"
  case "$cmd" in
    '') if [ -t 0 ]; then menu; else usage; fi ;;
    info) cmd_info ;;
    status) cmd_status ;;
    start|stop) systemctl "$cmd" $(unit_of "${1:-all}") && ok "$cmd: $(unit_of "${1:-all}")" ;;
    restart)
      local units rc=0; units="$(unit_of "${1:-all}")"
      case " $units " in *" kitepanel "*) restart_panel || rc=1 ;; esac
      case " $units " in *" kite-agent "*) if systemctl restart kite-agent; then ok "agent restarted"; else bad "agent restart failed"; rc=1; fi ;; esac
      return $rc ;;
    logs)
      local unit=kitepanel follow=()
      for a in "$@"; do case "$a" in -f|--follow) follow=(-f) ;; *) unit="$(unit_of "$a")" ;; esac; done
      [ "$unit" = "kitepanel kite-agent" ] && unit=kitepanel
      journalctl -u "$unit" -n 100 --no-pager "${follow[@]}" ;;
    users|reset-password|2fa-off|enable-user) panel "$cmd" "$@" ;;
    entrance)
      panel entrance "$@" | grep -v '^Restart the panel' || return
      [ "${1:-show}" = show ] || restart_panel ;;
    ip-allow-off) panel ip-allow-off | grep -v '^Restart the panel' && restart_panel ;;
    recaptcha-off) panel recaptcha-off ;;
    port) cmd_port "$@" ;;
    rollback) cmd_rollback ;;
    rotate-key)
      confirm "Stop the panel for a moment and change its encryption key?" || return 1
      local rc
      systemctl stop kitepanel
      panel rotate-key; rc=$?
      restart_panel
      return $rc ;;
    update|reinstall|repair) cmd_update "$@" ;;
    restore)
      [ -n "${1:-}" ] || die "usage: kitepanel restore <panel backup file>"
      [ -r "$1" ] || die "cannot read $1"
      confirm "Stop the panel and restore $1? The current data is kept as *.before-restore-*." || return 1
      # Copy into a root-owned folder: never write as root where the panel user can swap files.
      local dir file rc; dir="$(mktemp -d)"
      chmod 0711 "$dir"
      file="$dir/$(basename -- "$1")"
      case "$(basename -- "$1")" in
        server_*.tar.gz|server_*.tar)
          # A full backup can be many GB: take only the panel's part out of it.
          local member; member="$(tar -tf "$1" 2>/dev/null | grep -m1 -E '^(\./)?panel/panel_[0-9]{8}-[0-9]{6}\.tar\.gz$')" || true
          [ -n "$member" ] || { rm -rf -- "$dir"; die "no panel data in $1"; }
          file="$dir/$(basename -- "$member")"
          (umask 077; tar -xOf "$1" -- "$member" >"$file") && chown kitepanel:kitepanel "$file" || { rm -rf -- "$dir"; die "cannot read $1"; } ;;
        *) install -o kitepanel -g kitepanel -m 0600 -- "$1" "$file" || { rm -rf -- "$dir"; die "cannot copy $1"; } ;;
      esac
      # The restore runs as the panel's user, who cannot read the agent's identity: it works on
      # a copy, from which only a valid server id is taken back.
      local agent=/etc/kite-agent/agent.json id=""
      if [ -f "$agent" ]; then
        install -d -o kitepanel -g kitepanel -m 0700 -- "$dir/agent"
        install -o kitepanel -g kitepanel -m 0600 -- "$agent" "$dir/agent/agent.json"
      fi
      systemctl stop kitepanel
      KITE_AGENT_CONFIG="$dir/agent/agent.json" panel restore "$file"; rc=$?
      if [ $rc = 0 ] && [ -f "$agent" ]; then
        id="$(head -c 65536 -- "$dir/agent/agent.json" | sed -nE 's/.*"server_id": *"([0-9a-f-]{36})".*/\1/p' | head -n1)"
        if [ -n "$id" ] && ! grep -qF -- "\"$id\"" "$agent"; then
          cp -p -- "$agent" "$agent.before-restore"
          sed -i -E "s/(\"server_id\": *\")[^\"]*\"/\1$id\"/" "$agent"
        fi
      fi
      rm -rf -- "$dir"
      restart_panel
      [ $rc = 0 ] && systemctl restart kite-agent
      return $rc ;;
    version) echo "panel $(panel_version) · agent $("$AGENT" version 2>/dev/null || echo missing)" ;;
  esac
}

run "$@"
