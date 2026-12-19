package cmd

import (
	"strings"
	"testing"

	"github.com/dmoebius/tg-agent/internal/config"
	"github.com/dmoebius/tg-agent/internal/vm"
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

func TestDescribeUsage(t *testing.T) {
	// The VM's single disk as df reports it.
	got := describeUsage(vm.FSUsage{Size: 61255049216, Used: 8985104384, Avail: 52253167616})
	if got != "8.4 GiB used, 48.7 GiB free (15 %)" {
		t.Errorf("got %q", got)
	}
	if got := describeUsage(vm.FSUsage{Size: 100 << 30, Used: 95 << 30, Avail: 5 << 30}); !strings.HasSuffix(got, "(95 %), nearly full") {
		t.Errorf("got %q", got)
	}
}

func TestDescribeGPU(t *testing.T) {
	for _, tc := range []struct {
		cfg       string
		next, now bool
		renderer  string
		want      string
	}{
		{"none", false, false, "", "none (software rendering)"},
		{"virgl", true, true, "virgl (Mesa Intel(R) Arc(tm) Graphics (MTL))", "virgl, renderer: virgl (Mesa Intel(R) Arc(tm) Graphics (MTL))"},
		{"virgl", true, false, "", "none (software rendering) (virgl pending restart)"},
		{"virgl", false, false, "", "none (software rendering) (config: virgl, run `tg-agent update`)"},
	} {
		if got := describeGPU(tc.cfg, tc.next, tc.now, tc.renderer); got != tc.want {
			t.Errorf("got  %q\nwant %q", got, tc.want)
		}
	}
	if got := describeGPU("virgl", true, true, "llvmpipe (LLVM 22.1.2, 256 bits)"); !strings.Contains(got, "does not use the host's GPU") {
		t.Errorf("software renderer with virgl not flagged: %q", got)
	}
}

func TestUpdateFlagsGPU(t *testing.T) {
	v, err := UpdateFlags{GPU: "virgl"}.apply(config.VM{GPU: "none"})
	if err != nil || v.GPU != "virgl" {
		t.Fatalf("%+v %v", v, err)
	}
	if v, _ := (UpdateFlags{}).apply(config.VM{GPU: "virgl"}); v.GPU != "virgl" {
		t.Errorf("no --gpu changed the config: %+v", v)
	}
}
