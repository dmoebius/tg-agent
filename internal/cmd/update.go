package cmd

import (
	"context"
	"fmt"

	"github.com/dmoebius/tg-agent/internal/config"
	"github.com/dmoebius/tg-agent/internal/vm"
)

// Update writes the flags f to the Config, then brings the VM in line with
// the Config: it attaches the data disk if the VM has none yet (VMs from
// before data disks), grows the disks, sets CPUs and memory and whether the
// VM starts with the Host, pushes the Telegram settings into Takopi's config,
// re-runs the provisioning (which formats a new data disk and prepares moving
// /home onto it), restarts Takopi and, after confirmation, restarts the VM if
// CPUs or memory changed or /home has to move. The VM must be running.
func Update(ctx context.Context, f UpdateFlags) error {
	m, err := setup(ctx)
	if err != nil {
		return err
	}
	if st, err := m.State(ctx); err != nil || st != vm.Running {
		return fmt.Errorf("VM must be running (state=%v, err=%v); run `tg-agent start`", st, err)
	}
	current, next, err := m.Resources(ctx)
	if err != nil {
		return err
	}
	v, err := f.apply(m.Cfg.VM)
	if err != nil {
		return err
	}
	// Check before saving, so a bad flag does not end up in the Config.
	if err := checkResources(v, next.DiskGB); err != nil {
		return err
	}
	if err := v.CheckGPU(); err != nil {
		return err
	}
	if v.GPU == config.GPUVirgl {
		if err := vm.CheckGPUHost(); err != nil {
			return err
		}
	}
	// A Config value below the system disk's size is fine (e.g. the single
	// disk of an older VM), but asking for it explicitly is a mistake.
	if f.SystemDisk != "" && v.SystemDiskGB < next.SystemDiskGB {
		return fmt.Errorf("--system-disk %d GiB: the system disk already has %d GiB and cannot shrink", v.SystemDiskGB, next.SystemDiskGB)
	}
	if v != m.Cfg.VM {
		m.Cfg.VM = v
		if err := m.Cfg.Save(); err != nil {
			return err
		}
		fmt.Println("Saved", config.Path())
	}
	if _, err := checkForum(ctx, m.Cfg.Telegram); err != nil {
		return err
	}
	c, err := m.Connect(ctx, 0)
	if err != nil {
		return err
	}
	want := vm.Wanted(v)
	if next.DiskGB == 0 {
		fmt.Printf("==> attach a data disk of %d GiB for /home\n", want.DiskGB)
		if err := m.AttachDataDisk(ctx, want.DiskGB); err != nil {
			return err
		}
		current.DiskGB, next.DiskGB = want.DiskGB, want.DiskGB
	} else if want.DiskGB > next.DiskGB {
		fmt.Printf("==> grow the data disk from %d to %d GiB\n", next.DiskGB, want.DiskGB)
		if err := m.GrowDisk(ctx, vm.DataDisk, want.DiskGB); err != nil {
			return err
		}
		if err := c.GrowHomeFS(ctx); err != nil {
			return err
		}
	}
	// The system disk only grows; one bigger than the Config (e.g. the
	// single disk of an older VM) is fine.
	if want.SystemDiskGB > next.SystemDiskGB {
		fmt.Printf("==> grow the system disk from %d to %d GiB\n", next.SystemDiskGB, want.SystemDiskGB)
		if err := m.GrowDisk(ctx, vm.SystemDisk, want.SystemDiskGB); err != nil {
			return err
		}
		if err := c.GrowRootFS(ctx); err != nil {
			return err
		}
	}
	if !want.SameCPUsMemory(next) {
		fmt.Printf("==> set CPUs to %d and memory to %s for the next boot\n", want.CPUs, config.FormatMB(want.MemoryMB))
		if err := m.SetCPUsMemory(ctx, next, want); err != nil {
			return err
		}
	}
	if err := applyAutostart(ctx, m); err != nil {
		return err
	}
	gpuNext, gpuNow, err := m.GPU(ctx)
	if err != nil {
		return err
	}
	if changed, err := m.SetGPU(ctx, v.GPU); err != nil {
		return err
	} else if changed {
		fmt.Printf("==> set the GPU to %s for the next boot\n", v.GPU)
		gpuNext = v.GPU == config.GPUVirgl
	}
	gpuChange := ""
	if gpuNow != gpuNext {
		gpuChange = v.GPU
	}
	if err := c.Update(ctx, m.Cfg.Telegram); err != nil {
		return err
	}
	home, err := c.HomeLayout(ctx)
	if err != nil {
		return err
	}
	if !want.SameCPUsMemory(current) || home.Pending || gpuChange != "" {
		return restartAfterUpdate(ctx, m, current, want, home.Pending, gpuChange)
	}
	return nil
}
