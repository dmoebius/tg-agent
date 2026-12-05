package provision

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestRunDetached runs run-detached.sh as root against real systemd with a
// stand-in for provision.sh: success, failure, the SSH connection dropping
// halfway (the unit must go on) and waiting for a running provisioning. It
// needs root via sudo, so it only runs with TG_AGENT_ROOT_TESTS=1.
func TestRunDetached(t *testing.T) {
	if os.Getenv("TG_AGENT_ROOT_TESTS") == "" {
		t.Skip("set TG_AGENT_ROOT_TESTS=1 to run (needs sudo and systemd)")
	}
	script, err := filepath.Abs("run-detached.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sudo", "-n", "bash", "-c", runDetachedScenario, "scenario", script)
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
}

// runDetachedScenario is the test, run as root; $1 is run-detached.sh.
const runDetachedScenario = `
set -uo pipefail
rd=$1
fail() { echo "FAIL: $*"; exit 1; }
dir=$(mktemp -d)
unit=tgtest-provision-$$
cleanup() { systemctl stop "$unit.service" 2>/dev/null; systemctl reset-failed "$unit.service" 2>/dev/null; rm -rf "$dir"; }
trap cleanup EXIT
export TG_UNIT=$unit

echo "== 1: success, output shown"
printf 'echo step one\nsleep 2\necho step two\n' >"$dir/ok.sh"
out=$(TG_CMD="bash $dir/ok.sh" bash "$rd" start 2>&1) || fail "exit $?: $out"
[[ $out == *"step one"*"step two"* ]] || fail "output: $out"
[ "$(systemctl show -p LoadState --value $unit.service)" = not-found ] || fail "unit left behind"

echo "== 2: failure reported"
printf 'echo before\nexit 3\n' >"$dir/bad.sh"
if out=$(TG_CMD="bash $dir/bad.sh" bash "$rd" start 2>&1); then fail "no failure: $out"; fi
[[ $out == *before*"exit status 3"* ]] || fail "output: $out"

echo "== 3: connection drops halfway: provisioning goes on"
printf 'echo started\nsleep 3\ntouch %s/done\n' "$dir" >"$dir/long.sh"
TG_CMD="bash $dir/long.sh" bash "$rd" start >"$dir/out3" 2>&1 &
sleep 1.5
kill -9 $!                     # like ssh going away
[ ! -e "$dir/done" ] || fail "finished too early to tell"
sleep 3
[ -e "$dir/done" ] || fail "provisioning died with the connection"

echo "== 4: wait for a running provisioning"
printf 'echo long one\nsleep 3\necho long done\n' >"$dir/long2.sh"
TG_CMD="bash $dir/long2.sh" bash "$rd" start >/dev/null 2>&1 &
sleep 1
start=$(date +%s)
out=$(bash "$rd" wait 2>&1) || fail "wait exit $?"
[[ $out == *"still running"*"long done"* ]] || fail "output: $out"
[ $(( $(date +%s) - start )) -ge 1 ] || fail "did not wait"
wait
echo "== 5: wait with nothing running returns at once"
out=$(bash "$rd" wait 2>&1) || fail "exit $?"
[ -z "$out" ] || fail "output: $out"
echo "all run-detached scenarios passed"
`
