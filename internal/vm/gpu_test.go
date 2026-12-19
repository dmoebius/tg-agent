package vm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dmoebius/tg-agent/internal/config"
)

// plainDomain is a domain as virt-install --graphics none defines it: no
// video device, no graphics.
const plainDomain = `<domain type="kvm">
  <name>t</name>
  <memory>1048576</memory>
  <vcpu>1</vcpu>
  <os><type arch="x86_64" machine="pc">hvm</type></os>
  <devices>
    <console type="pty"/>
  </devices>
</domain>`

func TestParseGPUState(t *testing.T) {
	s, err := parseGPUState(plainDomain)
	if err != nil || s != (gpuState{}) {
		t.Fatalf("plain: %+v %v", s, err)
	}
	virgl := `<domain><devices><graphics type="egl-headless"/><video><model type="virtio"><acceleration accel3d="yes"/></model></video></devices></domain>`
	if s, _ := parseGPUState(virgl); !s.Virgl || !s.Video || !s.Graphics {
		t.Errorf("virgl: %+v", s)
	}
	noAccel := `<domain><devices><graphics type="egl-headless"/><video><model type="virtio"/></video></devices></domain>`
	if s, _ := parseGPUState(noAccel); s.Virgl {
		t.Errorf("virtio without accel3d counted as virgl: %+v", s)
	}
	vnc := `<domain><devices><graphics type="vnc"/><video><model type="virtio"><acceleration accel3d="yes"/></model></video></devices></domain>`
	if s, _ := parseGPUState(vnc); s.Virgl {
		t.Errorf("accel3d without egl-headless counted as virgl: %+v", s)
	}
	if _, err := parseGPUState("<domain"); err == nil {
		t.Error("broken XML: expected error")
	}
}

func TestGPUArgs(t *testing.T) {
	if got := strings.Join(gpuArgs(config.GPUNone), " "); got != "--graphics none" {
		t.Errorf("none: %q", got)
	}
	if got := strings.Join(gpuArgs(config.GPUVirgl), " "); !strings.Contains(got, "accel3d=yes") || !strings.Contains(got, "egl-headless") {
		t.Errorf("virgl: %q", got)
	}
}

// TestGPUEditsWithVirtXML applies the edits with the real virt-xml against
// libvirt's test driver and checks the result: on, on again (nothing to do),
// off, off again.
func TestGPUEditsWithVirtXML(t *testing.T) {
	if _, err := exec.LookPath("virt-xml"); err != nil {
		t.Skip("virt-xml not installed")
	}
	apply := func(domXML string, ops [][]string) string {
		t.Helper()
		for _, op := range ops {
			cmd := exec.Command("virt-xml", append([]string{"--connect", "test:///default"}, op...)...)
			cmd.Stdin = strings.NewReader(domXML)
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("virt-xml %v: %v", op, err)
			}
			domXML = string(out)
		}
		return domXML
	}
	state := func(domXML string) gpuState {
		t.Helper()
		s, err := parseGPUState(domXML)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	on := apply(plainDomain, gpuEdits(state(plainDomain), config.GPUVirgl))
	if s := state(on); !s.Virgl {
		t.Fatalf("not virgl after enabling: %+v\n%s", s, on)
	}
	if ops := gpuEdits(state(on), config.GPUVirgl); ops != nil {
		t.Errorf("enabling twice changes something: %v", ops)
	}
	off := apply(on, gpuEdits(state(on), config.GPUNone))
	if s := state(off); s != (gpuState{}) {
		t.Fatalf("video or graphics left after disabling: %+v\n%s", s, off)
	}
	if ops := gpuEdits(state(off), config.GPUNone); ops != nil {
		t.Errorf("disabling twice changes something: %v", ops)
	}
	// A VNC display someone added by hand is replaced, not kept beside.
	vnc := apply(plainDomain, [][]string{{"--add-device", "--graphics", "vnc"}})
	if s := state(apply(vnc, gpuEdits(state(vnc), config.GPUVirgl))); !s.Virgl {
		t.Errorf("not virgl after enabling over vnc: %+v", s)
	}
}

func TestCheckQEMUGLModule(t *testing.T) {
	root := t.TempDir()
	if err := checkQEMUGLModule([]string{filepath.Join(root, "none", "*")}); err != nil {
		t.Errorf("no module dirs (built-in QEMU): %v", err)
	}
	dir := filepath.Join(root, "x86_64-linux-gnu", "qemu")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pattern := []string{filepath.Join(root, "*", "qemu")}
	if err := checkQEMUGLModule(pattern); err == nil || !strings.Contains(err.Error(), "qemu-system-modules-opengl") {
		t.Errorf("module missing: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hw-display-virtio-gpu-pci-gl.so"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkQEMUGLModule(pattern); err != nil {
		t.Errorf("module present: %v", err)
	}
}

func TestParseEGLRenderer(t *testing.T) {
	// eglinfo -B of a VM without GPU (only the surfaceless platform works).
	out := "GBM platform:\nWayland platform:\nX11 platform:\nSurfaceless platform:\n" +
		"OpenGL core profile renderer: llvmpipe (LLVM 22.1.2, 256 bits)\n" +
		"OpenGL core profile version: 4.6 (Core Profile) Mesa 26.2.4-1ubuntu1~26.04.1\n" +
		"OpenGL compatibility profile renderer: llvmpipe (LLVM 22.1.2, 256 bits)\n"
	if got := parseEGLRenderer(out); got != "llvmpipe (LLVM 22.1.2, 256 bits)" {
		t.Errorf("got %q", got)
	}
	if got := parseEGLRenderer(""); got != "" {
		t.Errorf("empty: %q", got)
	}
}
