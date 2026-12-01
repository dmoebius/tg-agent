package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dmoebius/tg-agent/internal/config"
)

// Disk is one of the VM's two disks.
type Disk int

const (
	// SystemDisk holds the OS and the installed tools; it can be replaced
	// by a new image.
	SystemDisk Disk = iota
	// DataDisk holds /home: the Workspace, logins and Sessions.
	DataDisk
)

func (d Disk) String() string {
	if d == DataDisk {
		return "data disk"
	}
	return "system disk"
}

// dataDiskSerial is the data disk's serial number; the VM finds it as
// /dev/disk/by-id/virtio-tg-agent-data (see provision.sh).
const dataDiskSerial = "tg-agent-data"

func (m *Manager) diskPath(d Disk) string {
	if d == DataDisk {
		return filepath.Join(m.dir(), "data.qcow2")
	}
	return m.disk()
}

// blockDev is a disk of the domain as `virsh domblklist --details` lists it.
type blockDev struct {
	Device, Target, Source string
}

// attachedDisks returns the domain's disks by source path.
func (m *Manager) attachedDisks(ctx context.Context) (map[string]blockDev, error) {
	out, err := m.virsh(ctx, "domblklist", "--details", config.VMName)
	if err != nil {
		return nil, err
	}
	devs := map[string]blockDev{}
	for _, b := range parseBlockList(out) {
		devs[b.Source] = b
	}
	return devs, nil
}

// parseBlockList parses `virsh domblklist --details`:
//
//	Type   Device   Target   Source
//	-------------------------------------------------
//	file   disk     vda      /data/disk.qcow2
//	file   cdrom    sda      -
func parseBlockList(out string) []blockDev {
	var devs []blockDev
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || f[0] == "Type" || strings.HasPrefix(f[0], "-") {
			continue
		}
		devs = append(devs, blockDev{Device: f[1], Target: f[2], Source: strings.Join(f[3:], " ")})
	}
	return devs
}

// freeVirtioTarget returns the first virtio target name (vda, vdb, ...) no
// disk uses.
func freeVirtioTarget(devs []blockDev) (string, error) {
	used := map[string]bool{}
	for _, d := range devs {
		used[d.Target] = true
	}
	for c := 'a'; c <= 'z'; c++ {
		if t := "vd" + string(c); !used[t] {
			return t, nil
		}
	}
	return "", errors.New("no free virtio disk target")
}

// HasDataDisk reports whether the VM has its data disk attached. VMs created
// before the data disk existed have only the system disk until an update.
func (m *Manager) HasDataDisk(ctx context.Context) (bool, error) {
	devs, err := m.attachedDisks(ctx)
	if err != nil {
		return false, err
	}
	_, ok := devs[m.diskPath(DataDisk)]
	return ok, nil
}

// ensureDataDiskImage creates the data disk's image with gb GiB, or grows an
// existing one (e.g. kept by `tg-agent delete`) to gb.
func (m *Manager) ensureDataDiskImage(ctx context.Context, gb int) error {
	p := m.diskPath(DataDisk)
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		_, err := m.run(ctx, "qemu-img", "create", "-f", "qcow2", p, fmt.Sprintf("%dG", gb))
		return err
	} else if err != nil {
		return err
	}
	fmt.Fprintf(m.Out, "Reusing existing data disk %s\n", p)
	have, err := m.DiskImageGB(ctx, DataDisk)
	if err != nil || have >= gb {
		return err
	}
	fmt.Fprintf(m.Out, "Growing it from %d to %d GiB\n", have, gb)
	_, err = m.run(ctx, "qemu-img", "resize", p, fmt.Sprintf("%dG", gb))
	return err
}

// AttachDataDisk creates the data disk with gb GiB (or reuses one kept from
// before) and attaches it to the VM for good, at once if the VM runs. The
// VM's Provisioning then formats it and moves /home onto it.
func (m *Manager) AttachDataDisk(ctx context.Context, gb int) error {
	if err := m.ensureDataDiskImage(ctx, gb); err != nil {
		return err
	}
	out, err := m.virsh(ctx, "domblklist", "--details", config.VMName)
	if err != nil {
		return err
	}
	target, err := freeVirtioTarget(parseBlockList(out))
	if err != nil {
		return err
	}
	st, err := m.State(ctx)
	if err != nil {
		return err
	}
	scope := "--config"
	if st == Running {
		scope = "--persistent" // attach now and keep it in the definition
	}
	_, err = m.virsh(ctx, "attach-disk", config.VMName, m.diskPath(DataDisk), target,
		"--targetbus", "virtio", "--driver", "qemu", "--subdriver", "qcow2",
		"--serial", dataDiskSerial, scope)
	return err
}

// GrowDisk grows disk d to gb GiB: online if the VM runs, otherwise the image
// file. The filesystem inside the VM grows on its next boot, or at once with
// Conn.GrowRootFS or Conn.GrowHomeFS.
func (m *Manager) GrowDisk(ctx context.Context, d Disk, gb int) error {
	size := fmt.Sprintf("%dG", gb)
	if st, err := m.State(ctx); err != nil {
		return err
	} else if st == Running {
		_, err := m.virsh(ctx, "blockresize", config.VMName, m.diskPath(d), size)
		return err
	}
	_, err := m.run(ctx, "qemu-img", "resize", m.diskPath(d), size)
	return err
}

// DiskImageGB returns the size of disk d's image file in GiB, or 0 if it does
// not exist. Use it while no VM is defined; see Resources otherwise.
func (m *Manager) DiskImageGB(ctx context.Context, d Disk) (int, error) {
	p := m.diskPath(d)
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	out, err := m.run(ctx, "qemu-img", "info", "--output=json", "-U", p)
	if err != nil {
		return 0, err
	}
	var info struct {
		VirtualSize int64 `json:"virtual-size"`
	}
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		return 0, fmt.Errorf("qemu-img info %s: %w", p, err)
	}
	return int(info.VirtualSize >> 30), nil
}
