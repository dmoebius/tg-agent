package provision

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestMoveHome runs move-home.sh as root in a private mount namespace against
// a loop device: copying a home onto an empty data disk, running again,
// keeping the homes already on a data disk, and failing without harm. It
// needs root via sudo, so it only runs with TG_AGENT_ROOT_TESTS=1.
func TestMoveHome(t *testing.T) {
	if os.Getenv("TG_AGENT_ROOT_TESTS") == "" {
		t.Skip("set TG_AGENT_ROOT_TESTS=1 to run (needs sudo, unshare, losetup, mkfs.ext4, rsync)")
	}
	script, err := filepath.Abs("move-home.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sudo", "-n", "unshare", "--mount", "--propagation", "private", "bash", "-c", moveHomeScenario, "scenario", script)
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
}

// moveHomeScenario is the test, run as root; $1 is move-home.sh.
const moveHomeScenario = `
set -euo pipefail
mh=$1
fail() { echo "FAIL: $*"; exit 1; }
dir=$(mktemp -d)
img=$dir/data.img
dev=
cleanup() {
  umount -q "$dir/home" 2>/dev/null || true
  [ -n "$dev" ] && losetup -d "$dev" 2>/dev/null || true
  rm -rf "$dir"
}
trap cleanup EXIT
export TG_HOME=$dir/home TG_BACKUPS=$dir/backups TG_FSTAB=$dir/fstab
touch "$TG_FSTAB"

# A home like the VM's, with an owner, modes and a symlink to preserve.
mkdir -p "$TG_HOME/agent/work/proj" "$TG_HOME/agent/.ssh"
echo key >"$TG_HOME/agent/.ssh/authorized_keys"
chmod 700 "$TG_HOME/agent/.ssh"
echo code >"$TG_HOME/agent/work/proj/main.go"
ln -s work/proj "$TG_HOME/agent/link"
chown -R 1000:1000 "$TG_HOME/agent"

truncate -s 64M "$img"
mkfs.ext4 -q -L tg-agent-data "$img"
dev=$(losetup --find --show "$img")
export TG_DATA_DEV=$dev

echo "== 1: empty data disk: copy and mount"
bash "$mh"
[ "$(findmnt -rno SOURCE --mountpoint "$TG_HOME")" = "$dev" ] || fail "home not mounted"
[ "$(cat "$TG_HOME/agent/work/proj/main.go")" = code ] || fail "file not copied"
[ "$(stat -c %u:%a "$TG_HOME/agent/.ssh")" = 1000:700 ] || fail "owner/mode lost"
[ -L "$TG_HOME/agent/link" ] || fail "symlink lost"
ls -d "$TG_BACKUPS"/tg-agent-home-* >/dev/null || fail "no backup"
[ "$(grep -c '^LABEL=tg-agent-data ' "$TG_FSTAB")" = 1 ] || fail "fstab"

echo "== 2: again: nothing to do"
bash "$mh"
[ "$(grep -c '^LABEL=tg-agent-data ' "$TG_FSTAB")" = 1 ] || fail "fstab twice"
[ "$(ls -d "$TG_BACKUPS"/tg-agent-home-* | wc -l)" = 1 ] || fail "second backup"

echo "== 3: new system disk, data disk with homes: keep them, discard the new home"
umount "$TG_HOME"
rm -rf "$TG_HOME" "$TG_BACKUPS"
: >"$TG_FSTAB"
mkdir -p "$TG_HOME/agent"
echo fresh >"$TG_HOME/agent/fresh"
bash "$mh" discard
[ "$(cat "$TG_HOME/agent/work/proj/main.go")" = code ] || fail "homes on the data disk lost"
[ ! -e "$TG_HOME/agent/fresh" ] || fail "fresh home copied over the data disk"
[ ! -d "$TG_BACKUPS" ] || [ -z "$(ls -A "$TG_BACKUPS")" ] || fail "backup not discarded"

echo "== 4: no data disk: fail, home unchanged"
umount "$TG_HOME"
rm -rf "$TG_HOME"
mkdir -p "$TG_HOME/agent"
echo mine >"$TG_HOME/agent/mine"
if TG_DATA_DEV=$dir/missing bash "$mh" 2>/dev/null; then fail "did not fail"; fi
[ "$(cat "$TG_HOME/agent/mine")" = mine ] || fail "home changed"
! findmnt -rno SOURCE --mountpoint "$TG_HOME" >/dev/null || fail "mounted anyway"
echo "all move-home scenarios passed"
`
