package cmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dmoebius/tg-agent/internal/config"
	"github.com/dmoebius/tg-agent/internal/prompt"
	"github.com/dmoebius/tg-agent/internal/vm"
)

// UpdateFlags are update's flags for the VM's resources and autostart. Zero
// values are not set and keep the Config's value.
type UpdateFlags struct {
	CPUs       int
	Memory     string // e.g. "16G"; a plain number means GiB
	DataDisk   string // e.g. "100G"; a plain number means GiB
	SystemDisk string // e.g. "40G"; a plain number means GiB
	Autostart  *bool  // nil: not set
	GPU        string // config.GPUNone or config.GPUVirgl; "" keeps the Config's
}

// apply returns v with the flags set in f.
func (f UpdateFlags) apply(v config.VM) (config.VM, error) {
	var err error
	if f.CPUs != 0 {
		v.CPUs = f.CPUs
	}
	if f.Memory != "" {
		if v.MemoryMB, err = config.ParseMemory(f.Memory); err != nil {
			return v, fmt.Errorf("--memory: %w", err)
		}
	}
	if f.DataDisk != "" {
		if v.DiskGB, err = config.ParseDisk(f.DataDisk); err != nil {
			return v, fmt.Errorf("--data-disk: %w", err)
		}
	}
	if f.SystemDisk != "" {
		if v.SystemDiskGB, err = config.ParseDisk(f.SystemDisk); err != nil {
			return v, fmt.Errorf("--system-disk: %w", err)
		}
	}
	if f.Autostart != nil {
		v.Autostart = *f.Autostart
	}
	if f.GPU != "" {
		v.GPU = f.GPU
	}
	return v, nil
}

// checkResources validates v's resources against the Host and prints
// warnings. minDiskGB is the size of an existing disk (0 if none).
func checkResources(v config.VM, minDiskGB int) error {
	warnings, err := v.CheckResources(config.ThisHost(), minDiskGB)
	if err != nil {
		return fmt.Errorf("VM resources: %w", err)
	}
	for _, w := range warnings {
		fmt.Println("warning:", w)
	}
	return nil
}

// chooseResources settles the resources of a VM about to be created:
// interactively it asks for them, offering the Config's values, and saves the
// answers to the Config; without a terminal it takes the Config's values.
func chooseResources(ctx context.Context, m *vm.Manager) error {
	existing, err := m.DiskImageGB(ctx, vm.DataDisk)
	if err != nil {
		return err
	}
	if !prompt.Interactive() {
		return checkResources(m.Cfg.VM, existing)
	}
	h := config.ThisHost()
	fmt.Printf("Resources of the VM (the host has %d CPUs and %s of memory", h.CPUs, config.FormatMB(h.MemoryMB))
	if existing > 0 {
		fmt.Printf("; the existing data disk has %d GiB and can only grow", existing)
	}
	fmt.Println("):")
	v := m.Cfg.VM
	for {
		cpus, err := prompt.Int64("  CPUs", int64(v.CPUs))
		if err != nil {
			return err
		}
		v.CPUs = int(cpus)
		if v.MemoryMB, err = askSize("  Memory (e.g. 16G)", config.FormatMB(v.MemoryMB), config.ParseMemory); err != nil {
			return err
		}
		if v.DiskGB, err = askSize("  Data disk for /home: workspace, logins, sessions (e.g. 100G)", fmt.Sprintf("%d GiB", max(v.DiskGB, existing)), config.ParseDisk); err != nil {
			return err
		}
		err = checkResources(v, existing)
		if err == nil {
			break
		}
		fmt.Println(" ", err)
	}
	if v == m.Cfg.VM {
		return nil
	}
	m.Cfg.VM = v
	if err := m.Cfg.Save(); err != nil {
		return err
	}
	fmt.Println("Saved", config.Path())
	return nil
}

// askSize asks until parse accepts the answer.
func askSize(label, def string, parse func(string) (int, error)) (int, error) {
	for {
		s, err := prompt.String(label, def)
		if err != nil {
			return 0, err
		}
		n, err := parse(s)
		if err == nil {
			return n, nil
		}
		fmt.Println(" ", err)
	}
}

// restartAfterUpdate restarts the VM, after confirmation, so that what update
// prepared for its next boot takes effect: new CPUs and memory, and moving
// /home to the data disk (moveHome). Without a terminal it refuses, because a
// restart interrupts running sessions.
func restartAfterUpdate(ctx context.Context, m *vm.Manager, current, want vm.Resources, moveHome bool, gpu string) error {
	fmt.Println("\nThe VM must restart to complete the update:")
	if current.CPUs != want.CPUs {
		fmt.Printf("  CPUs:   %d -> %d\n", current.CPUs, want.CPUs)
	}
	if current.MemoryMB != want.MemoryMB {
		fmt.Printf("  Memory: %s -> %s\n", config.FormatMB(current.MemoryMB), config.FormatMB(want.MemoryMB))
	}
	if gpu != "" {
		fmt.Printf("  GPU:    -> %s\n", gpu)
	}
	if moveHome {
		fmt.Println(`  /home moves to the data disk: it is copied there while the VM boots,
  which takes the longer the bigger the workspace is. The old /home stays on
  the system disk as a backup.`)
	}
	const later = "`tg-agent restart`"
	if !prompt.Interactive() {
		return fmt.Errorf("a restart interrupts running sessions and needs confirmation in a terminal; restart the VM with %s or run `tg-agent update` in a terminal", later)
	}
	ok, err := prompt.Confirm("Restart the VM now? Running sessions are interrupted")
	if err != nil {
		return err
	}
	if !ok {
		fmt.Printf("Not restarted. The change takes effect when the VM restarts: %s\n", later)
		return nil
	}
	fmt.Println("Shutting the VM down ...")
	if err := m.Stop(ctx); err != nil {
		return err
	}
	fmt.Println("Starting the VM ...")
	if err := m.EnsureRunning(ctx); err != nil {
		return err
	}
	c, err := m.Connect(ctx, bootTimeout(moveHome))
	if err != nil {
		return err
	}
	fmt.Println("VM restarted.")
	if moveHome {
		return reportHomeMove(ctx, c)
	}
	return nil
}

// bootTimeout is how long to wait for SSH after starting the VM. Moving
// /home to the data disk copies the whole workspace during the boot.
func bootTimeout(moveHome bool) time.Duration {
	if moveHome {
		return time.Hour
	}
	return 5 * time.Minute
}

// reportHomeMove tells the user whether /home made it to the data disk.
func reportHomeMove(ctx context.Context, c *vm.Conn) error {
	l, err := c.HomeLayout(ctx)
	if err != nil {
		return err
	}
	if !l.OnDataDisk {
		return errors.New("/home is still on the system disk; the move failed, see `tg-agent sh sudo journalctl -b -u tg-agent-move-home`; it is retried at the next boot")
	}
	fmt.Println("/home is on the data disk now.")
	for _, b := range l.Backups {
		fmt.Printf("The old /home is kept in %s on the system disk. Once everything works, free the space: tg-agent sh sudo rm -rf %s\n", b, b)
	}
	return nil
}

// describeResource formats a resource for status: its current value, the
// value pending a restart and the Config's value, if they differ.
func describeResource(current, next, cfg, hint string) string {
	s := current
	if next != current {
		s += fmt.Sprintf(" (%s pending restart)", next)
	}
	if cfg != next {
		s += fmt.Sprintf(" (config: %s, %s)", cfg, hint)
	}
	return s
}
