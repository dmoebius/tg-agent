#!/bin/bash
# Runs Provisioning as the systemd unit tg-agent-provision and shows its
# output until it ends. Run that way, it goes on when the SSH connection to
# the host breaks (e.g. Ctrl-C in `tg-agent update`) instead of dying at its
# next output line, possibly halfway through apt.
#   wait   only wait for a provisioning that is still running, showing it
#   start  wait for a running one, then start a new one and show it
# Exits with failure if the started provisioning fails. Runs as root, fed
# to `bash -s` over SSH. TG_UNIT and TG_CMD override the unit and command
# for tests.
set -euo pipefail
unit=${TG_UNIT:-tg-agent-provision}.service
cmd=${TG_CMD:-bash /opt/tg-agent/provision.sh}

running() {
  case $(systemctl show -p ActiveState --value "$unit") in
    activating | active | deactivating | reloading) return 0 ;;
  esac
  return 1
}

# show prints the unit's output matching $1 (a journal field match) after
# the position in cursor file $2 until the unit no longer runs, then the rest.
show() {
  while running; do
    journalctl -q -o cat --no-pager "$1" --cursor-file="$2" || true
    sleep 1
  done
  journalctl -q -o cat --no-pager "$1" --cursor-file="$2" || true
}

cf=$(mktemp)
trap 'rm -f "$cf"' EXIT
if running; then
  echo "A provisioning is still running in the VM; waiting for it to end ..."
  # All of that run's output, from its start.
  show "_SYSTEMD_INVOCATION_ID=$(systemctl show -p InvocationID --value "$unit")" "$cf"
fi
[ "${1:-}" = start ] || exit 0

systemctl reset-failed "$unit" 2>/dev/null || true
# Remember where the journal ends now; show the new run's output from there.
: >"$cf"
journalctl -q -n 1 -o cat --no-pager --cursor-file="$cf" >/dev/null || true
# shellcheck disable=SC2086 # $cmd is a command line on purpose
systemd-run --quiet --unit="$unit" --description="tg-agent provisioning" \
  --property=Type=exec --property=TimeoutStartSec=infinity $cmd
show "_SYSTEMD_UNIT=$unit" "$cf"
# A unit that succeeded is gone at once; a failed one stays until reset.
if [ "$(systemctl show -p ActiveState --value "$unit")" = failed ]; then
  echo "Provisioning failed (exit status $(systemctl show -p ExecMainStatus --value "$unit"))." >&2
  exit 1
fi
