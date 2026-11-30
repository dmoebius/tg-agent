package cmd

import (
	"testing"

	"github.com/dmoebius/tg-agent/internal/config"
)

func TestUpdateFlagsApply(t *testing.T) {
	v := config.VM{CPUs: 4, MemoryMB: 8192, DiskGB: 60, Network: "default"}
	got, err := UpdateFlags{}.apply(v)
	if err != nil || got != v {
		t.Fatalf("no flags changed the Config: %+v %v", got, err)
	}
	got, err = UpdateFlags{CPUs: 6, Memory: "16G", DataDisk: "100", SystemDisk: "40G"}.apply(v)
	want := config.VM{CPUs: 6, MemoryMB: 16384, DiskGB: 100, SystemDiskGB: 40, Network: "default"}
	if err != nil || got != want {
		t.Fatalf("got %+v %v, want %+v", got, err, want)
	}
	off := false
	got, err = UpdateFlags{Autostart: &off}.apply(config.VM{Autostart: true})
	if err != nil || got.Autostart {
		t.Fatalf("--autostart=false not applied: %+v %v", got, err)
	}
	if got, _ := (UpdateFlags{}).apply(config.VM{Autostart: true}); !got.Autostart {
		t.Fatal("no --autostart changed the Config")
	}
	if _, err := (UpdateFlags{Memory: "lots"}).apply(v); err == nil {
		t.Fatal("invalid --memory: expected error")
	}
}

func TestDescribeResource(t *testing.T) {
	for _, tc := range []struct{ current, next, cfg, want string }{
		{"4", "4", "4", "4"},
		{"4", "8", "8", "4 (8 pending restart)"},
		{"4", "4", "8", "4 (config: 8, hint)"},
		{"4", "6", "8", "4 (6 pending restart) (config: 8, hint)"},
	} {
		if got := describeResource(tc.current, tc.next, tc.cfg, "hint"); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
