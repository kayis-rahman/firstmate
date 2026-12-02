# shellcheck shell=bash
# Shared reader/exporter for config/lavish-axi-allowed-hosts.
#
# Usage:
#   . "$SCRIPT_DIR/fm-lavish-env-lib.sh"
#   fm_lavish_allowed_hosts_read "$CONFIG"
#   fm_lavish_allowed_hosts_export "$CONFIG"
#
# When <config_dir>/lavish-axi-allowed-hosts exists, it must be a readable
# regular file containing one or more whitespace-separated host entries (for
# example, a Tailscale MagicDNS hostname with and without :port, or *).
# Whitespace (including newlines) is normalized to single spaces. Absent config
# leaves LAVISH_AXI_ALLOWED_HOSTS untouched so ambient values still apply;
# present malformed or unreadable config fails closed.

fm_lavish_allowed_hosts_read() {  # <config_dir>
  local config_dir=${1-} file present raw normalized
  FM_LAVISH_ALLOWED_HOSTS_PRESENT=0
  FM_LAVISH_ALLOWED_HOSTS=
  [ -n "$config_dir" ] || {
    echo "error: config directory is required for lavish-axi-allowed-hosts" >&2
    return 1
  }
  file="$config_dir/lavish-axi-allowed-hosts"
  if ! present=$(perl -MErrno=ENOENT -e '
    if (lstat $ARGV[0]) { print 1 }
    elsif ($! == ENOENT) { print 0 }
    else { die "error: cannot inspect configuration source at $ARGV[0]: $!\n" }
  ' -- "$file"); then
    return 1
  fi
  if [ "$present" != 1 ]; then
    return 0
  fi
  if [ ! -f "$file" ] || [ ! -r "$file" ]; then
    echo "error: config/lavish-axi-allowed-hosts must be a readable regular file" >&2
    return 1
  fi
  raw=$(cat -- "$file") || return 1
  if printf '%s' "$raw" | LC_ALL=C grep -q $'[\001-\010\013\014\016-\037\177]'; then
    echo "error: config/lavish-axi-allowed-hosts contains unsupported control characters" >&2
    return 1
  fi
  normalized=$(printf '%s' "$raw" | tr -s '[:space:]' ' ' | sed 's/^ //; s/ $//')
  if [ -z "$normalized" ]; then
    echo "error: config/lavish-axi-allowed-hosts must contain at least one non-empty host" >&2
    return 1
  fi
  FM_LAVISH_ALLOWED_HOSTS_PRESENT=1
  FM_LAVISH_ALLOWED_HOSTS=$normalized
  return 0
}

fm_lavish_allowed_hosts_export() {  # <config_dir>
  fm_lavish_allowed_hosts_read "${1-}" || return 1
  if [ "$FM_LAVISH_ALLOWED_HOSTS_PRESENT" = 1 ]; then
    export LAVISH_AXI_ALLOWED_HOSTS="$FM_LAVISH_ALLOWED_HOSTS"
  fi
  return 0
}
