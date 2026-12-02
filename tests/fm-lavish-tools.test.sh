#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd -P)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/home"
cat >"$tmp/bin/lavish-axi" <<'EOF'
#!/usr/bin/env bash
printf 'status: feedback\nfeedback: FULL_RESPONSE_SENTINEL\n'
EOF
chmod +x "$tmp/bin/lavish-axi"
printf '<html></html>\n' >"$tmp/board.html"
out=$(PATH="$tmp/bin:$PATH" FM_HOME="$tmp/home" "$ROOT/bin/fm-lavish-capture.sh" "$tmp/board.html")
file=$(printf '%s\n' "$out" | awk '/Captured full Lavish response:/{print $NF}')
grep -q FULL_RESPONSE_SENTINEL "$file"
[ "$(stat -c %a "$file" 2>/dev/null || stat -f %Lp "$file")" = 600 ]
echo 'ok - poll output is durably captured before its path is reported'
# Health classification follows the actual owning process, not lsof's command label.
cat >"$tmp/bin/route" <<'EOF'
#!/usr/bin/env bash
echo 'interface: en0'
EOF
cat >"$tmp/bin/ipconfig" <<'EOF'
#!/usr/bin/env bash
echo 192.0.2.10
EOF
cat >"$tmp/bin/curl" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
cat >"$tmp/bin/lsof" <<'EOF'
#!/usr/bin/env bash
echo 7910
EOF
cat >"$tmp/bin/ps" <<'EOF'
#!/usr/bin/env bash
echo "${FAKE_PS_ARGS:-node /opt/lavish-axi/server.js}"
EOF
chmod +x "$tmp/bin/"*
: >"$tmp/server.log"
out=$(PATH="$tmp/bin:$PATH" FAKE_PS_ARGS='node /opt/lavish-axi/server.js' LAVISH_AXI_PORT=4387 LAVISH_AXI_LOG="$tmp/server.log" "$ROOT/bin/fm-lavish-health.sh")
grep -q 'Lavish server health: OK' <<<"$out"
if PATH="$tmp/bin:$PATH" FAKE_PS_ARGS='python unrelated.py' LAVISH_AXI_PORT=4387 LAVISH_AXI_LOG="$tmp/server.log" "$ROOT/bin/fm-lavish-health.sh" >"$tmp/health"; then
  echo 'expected foreign listener to be unhealthy' >&2; exit 1
fi
grep -q 'another process holds LAN port' "$tmp/health"
echo 'ok - health check distinguishes Lavish-owned and foreign LAN listeners'
# The health command must return actionable plain language when its endpoint is unavailable.
if LAVISH_AXI_PORT=1 LAVISH_AXI_LOG="$tmp/missing.log" "$ROOT/bin/fm-lavish-health.sh" >"$tmp/health"; then
  echo 'expected unhealthy result' >&2; exit 1
fi
grep -q LAVISH_AXI_HOST "$tmp/health"
echo 'ok - unhealthy server report names the restart environment'

# config/lavish-axi-allowed-hosts: shared reader, normalization, refusals, and inheritance.
# shellcheck source=bin/fm-lavish-env-lib.sh
. "$ROOT/bin/fm-lavish-env-lib.sh"
# shellcheck source=bin/fm-config-inherit-lib.sh
. "$ROOT/bin/fm-config-inherit-lib.sh"
case " $FM_INHERITABLE_CONFIG " in
  *" lavish-axi-allowed-hosts "*) ;;
  *) echo 'expected lavish-axi-allowed-hosts in FM_INHERITABLE_CONFIG' >&2; exit 1 ;;
esac

mkdir -p "$tmp/cfg" "$tmp/other-home"
check_allowed_hosts_ambient() {
  local LAVISH_AXI_ALLOWED_HOSTS='ambient.ts.net'
  export LAVISH_AXI_ALLOWED_HOSTS
  fm_lavish_allowed_hosts_export "$tmp/cfg"
  [ "$FM_LAVISH_ALLOWED_HOSTS_PRESENT" = 0 ]
  [ "$LAVISH_AXI_ALLOWED_HOSTS" = 'ambient.ts.net' ]
}
check_allowed_hosts_ambient
printf '  mac.ts.net \n\tmac.ts.net:4387  \n' > "$tmp/cfg/lavish-axi-allowed-hosts"
check_allowed_hosts_exported() {
  local LAVISH_AXI_ALLOWED_HOSTS=
  unset LAVISH_AXI_ALLOWED_HOSTS
  fm_lavish_allowed_hosts_export "$tmp/cfg"
  [ "$FM_LAVISH_ALLOWED_HOSTS_PRESENT" = 1 ]
  [ "$LAVISH_AXI_ALLOWED_HOSTS" = 'mac.ts.net mac.ts.net:4387' ]
}
check_allowed_hosts_exported
printf '   \n\t\n' > "$tmp/empty-cfg"
mkdir -p "$tmp/bad-empty-cfg" "$tmp/bad-dir-cfg/lavish-axi-allowed-hosts"
mv "$tmp/empty-cfg" "$tmp/bad-empty-cfg/lavish-axi-allowed-hosts"
if fm_lavish_allowed_hosts_read "$tmp/bad-empty-cfg" 2>/dev/null; then
  echo 'expected empty config/lavish-axi-allowed-hosts to fail closed' >&2; exit 1
fi
if fm_lavish_allowed_hosts_read "$tmp/bad-dir-cfg" 2>/dev/null; then
  echo 'expected directory config/lavish-axi-allowed-hosts to fail closed' >&2; exit 1
fi
echo 'ok - lavish-axi-allowed-hosts reader normalizes whitespace and fails closed on invalid config'

# Capture and procevent-lavish export config/lavish-axi-allowed-hosts even under a different HOME.
mkdir -p "$tmp/home2/config" "$tmp/home2/state" "$tmp/home2/data"
printf 'mac.ts.net\nmac.ts.net:4387\n' > "$tmp/home2/config/lavish-axi-allowed-hosts"
cat > "$tmp/bin/lavish-axi" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "${LAVISH_AXI_ALLOWED_HOSTS-unset}" > "$FM_TEST_SEEN_ALLOWED"
printf 'status: session_ended\n'
EOF
chmod +x "$tmp/bin/lavish-axi"
(
  unset LAVISH_AXI_ALLOWED_HOSTS
  HOME="$tmp/other-home" PATH="$tmp/bin:$PATH" FM_HOME="$tmp/home2" \
    FM_TEST_SEEN_ALLOWED="$tmp/seen-capture" \
    "$ROOT/bin/fm-lavish-capture.sh" "$tmp/board.html" >/dev/null
)
[ "$(cat "$tmp/seen-capture")" = 'mac.ts.net mac.ts.net:4387' ]
mkdir -p "$tmp/other-home/.lavish-axi"
cat > "$tmp/other-home/.lavish-axi/state.json" <<EOF
{"sessions":{"s1":{"file":"$(cd "$tmp" && pwd -P)/board.html","url":"http://127.0.0.1:24389/session/0123456789abcdef"}}}
EOF
(
  unset LAVISH_AXI_ALLOWED_HOSTS
  HOME="$tmp/other-home" PATH="$tmp/bin:$PATH" FM_HOME="$tmp/home2" \
    FM_TEST_SEEN_ALLOWED="$tmp/seen-procevent" \
    "$ROOT/bin/fm-procevent-lavish.sh" poll "$tmp/board.html" >/dev/null
)
[ "$(cat "$tmp/seen-procevent")" = 'mac.ts.net mac.ts.net:4387' ]
echo 'ok - lavish capture and procevent-lavish export config/lavish-axi-allowed-hosts under a different HOME'
