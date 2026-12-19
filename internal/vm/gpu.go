package vm

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dmoebius/tg-agent/internal/config"
)

// The VM's GPU: with config.GPUVirgl it gets a virtio-gpu whose OpenGL calls
// virglrenderer runs on the Host's GPU (VirGL); the Host keeps using its GPU
// as before. egl-headless renders without any display, the VM has none.
var (
	virglVideo    = "model.type=virtio,model.acceleration.accel3d=yes"
	virglGraphics = "egl-headless"
)

// gpuArgs are the virt-install arguments for the GPU setting gpu.
func gpuArgs(gpu string) []string {
	if gpu == config.GPUVirgl {
		return []string{"--video", virglVideo, "--graphics", virglGraphics}
	}
	return []string{"--graphics", "none"}
}

// gpuState is what a domain XML says about the GPU.
type gpuState struct {
	Video, Graphics bool // any video device, any graphics
	Virgl           bool // virtio video with 3D acceleration and egl-headless
}

func parseGPUState(domXML string) (gpuState, error) {
	var d struct {
		Devices struct {
			Video []struct {
				Model struct {
					Type         string `xml:"type,attr"`
					Acceleration struct {
						Accel3D string `xml:"accel3d,attr"`
					} `xml:"acceleration"`
				} `xml:"model"`
			} `xml:"video"`
			Graphics []struct {
				Type string `xml:"type,attr"`
			} `xml:"graphics"`
		} `xml:"devices"`
	}
	if err := xml.Unmarshal([]byte(domXML), &d); err != nil {
		return gpuState{}, fmt.Errorf("parse domain XML: %w", err)
	}
	var s gpuState
	var accel, egl bool
	for _, v := range d.Devices.Video {
		if v.Model.Type == "none" {
			continue
		}
		s.Video = true
		accel = accel || (v.Model.Type == "virtio" && v.Model.Acceleration.Accel3D == "yes")
	}
	for _, g := range d.Devices.Graphics {
		s.Graphics = true
		egl = egl || g.Type == "egl-headless"
	}
	s.Virgl = accel && egl
	return s, nil
}

// gpuEdits returns the virt-xml operations (one change each) that turn a
// domain in state s into one with the GPU setting gpu, nil if it already is.
func gpuEdits(s gpuState, gpu string) [][]string {
	want := gpu == config.GPUVirgl
	if s.Virgl == want && (want || (!s.Video && !s.Graphics)) {
		return nil
	}
	var ops [][]string
	if s.Graphics {
		ops = append(ops, []string{"--remove-device", "--graphics", "all"})
	}
	if s.Video {
		ops = append(ops, []string{"--remove-device", "--video", "all"})
	}
	if want {
		ops = append(ops,
			[]string{"--add-device", "--video", virglVideo},
			[]string{"--add-device", "--graphics", virglGraphics})
	}
	return ops
}

// GPU reports whether the VM boots with the VirGL GPU (its persistent
// definition) and whether it runs with it now.
func (m *Manager) GPU(ctx context.Context) (next, current bool, err error) {
	x, err := m.virsh(ctx, "dumpxml", "--inactive", config.VMName)
	if err != nil {
		return false, false, err
	}
	s, err := parseGPUState(x)
	if err != nil {
		return false, false, err
	}
	next, current = s.Virgl, s.Virgl
	if st, err := m.State(ctx); err == nil && st == Running {
		x, err := m.virsh(ctx, "dumpxml", config.VMName)
		if err != nil {
			return next, current, err
		}
		if s, err = parseGPUState(x); err != nil {
			return next, current, err
		}
		current = s.Virgl
	}
	return next, current, nil
}

// SetGPU changes the VM's definition to the GPU setting gpu; it takes effect
// on the next boot. It reports whether it changed anything.
func (m *Manager) SetGPU(ctx context.Context, gpu string) (bool, error) {
	x, err := m.virsh(ctx, "dumpxml", "--inactive", config.VMName)
	if err != nil {
		return false, err
	}
	s, err := parseGPUState(x)
	if err != nil {
		return false, err
	}
	ops := gpuEdits(s, gpu)
	for _, op := range ops {
		args := append([]string{"--connect", m.Cfg.VM.LibvirtURI, config.VMName}, op...)
		if _, err := m.run(ctx, "virt-xml", args...); err != nil {
			return false, err
		}
	}
	return len(ops) > 0, nil
}

// qemuModuleDirs are where distributions put QEMU's loadable modules.
var qemuModuleDirs = []string{"/usr/lib/*/qemu", "/usr/lib64/qemu", "/usr/lib/qemu"}

// CheckGPUHost checks that the Host can give the VM a VirGL GPU: a GPU
// render node and QEMU's OpenGL modules.
func CheckGPUHost() error {
	nodes, _ := filepath.Glob("/dev/dri/renderD*")
	if len(nodes) == 0 {
		return errors.New("gpu = \"virgl\": the host has no GPU render node (/dev/dri/renderD*)")
	}
	return checkQEMUGLModule(qemuModuleDirs)
}

// checkQEMUGLModule fails if QEMU uses loadable modules but the one for
// virtio-gpu with OpenGL is missing (on Debian/Ubuntu it comes with
// qemu-system-modules-opengl). A QEMU without module dirs has it built in.
func checkQEMUGLModule(dirPatterns []string) error {
	var dirs []string
	for _, p := range dirPatterns {
		m, _ := filepath.Glob(p)
		dirs = append(dirs, m...)
	}
	if len(dirs) == 0 {
		return nil
	}
	for _, d := range dirs {
		if m, _ := filepath.Glob(filepath.Join(d, "hw-display-virtio-gpu-*gl.so")); len(m) > 0 {
			return nil
		}
	}
	return fmt.Errorf("gpu = \"virgl\": QEMU's OpenGL modules are missing in %s; install them, e.g. `sudo apt install qemu-system-modules-opengl`",
		strings.Join(dirs, ", "))
}
