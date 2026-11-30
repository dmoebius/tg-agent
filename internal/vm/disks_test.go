package vm

import (
	"strings"
	"testing"
)

const blockList = ` Type   Device   Target   Source
------------------------------------------------------------------------
 file   disk     vda      /home/u/.local/share/tg-agent/disk.qcow2
 file   cdrom    sda      -
`

func TestParseBlockList(t *testing.T) {
	devs := parseBlockList(blockList)
	if len(devs) != 2 || devs[0].Target != "vda" || devs[0].Source != "/home/u/.local/share/tg-agent/disk.qcow2" || devs[1].Device != "cdrom" {
		t.Fatalf("%+v", devs)
	}
	withData := blockList + " file   disk     vdb      /home/u/my vms/data.qcow2\n"
	devs = parseBlockList(withData)
	if len(devs) != 3 || devs[2].Source != "/home/u/my vms/data.qcow2" {
		t.Fatalf("source with a space: %+v", devs)
	}
}

func TestFreeVirtioTarget(t *testing.T) {
	if got, err := freeVirtioTarget(parseBlockList(blockList)); err != nil || got != "vdb" {
		t.Errorf("got %q, %v; want vdb", got, err)
	}
	if got, _ := freeVirtioTarget(nil); got != "vda" {
		t.Errorf("no disks: got %q", got)
	}
}

func TestParseHomeLayout(t *testing.T) {
	for name, tc := range map[string]struct {
		out  string
		want HomeLayout
	}{
		"single disk": {"---\n---\n", HomeLayout{}},
		"pending":     {"---\npending\n---\n", HomeLayout{Pending: true}},
		"moved":       {"tg-agent-data\n---\n---\n/var/backups/tg-agent-home-20261130-120000\n", HomeLayout{OnDataDisk: true, Backups: []string{"/var/backups/tg-agent-home-20261130-120000"}}},
	} {
		got := parseHomeLayout(tc.out)
		if got.OnDataDisk != tc.want.OnDataDisk || got.Pending != tc.want.Pending || strings.Join(got.Backups, ",") != strings.Join(tc.want.Backups, ",") {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
	}
}
