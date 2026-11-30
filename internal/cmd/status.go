package cmd

import (
	"context"
	"fmt"

	"github.com/dmoebius/tg-agent/internal/config"
	"github.com/dmoebius/tg-agent/internal/telegram"
	"github.com/dmoebius/tg-agent/internal/vm"
)

// Status prints the config paths, the Forum link, the VM state and resources,
// a warning about Docker's firewall if needed and, if the VM runs, its IP,
// the Takopi service state and the SSH command.
func Status(ctx context.Context) error {
	m, err := setup(ctx)
	if err != nil {
		return err
	}
	st, err := m.State(ctx)
	if err != nil {
		return err
	}
	field := func(label string, v any) { fmt.Printf("%-13s%v\n", label+":", v) }
	field("Config", config.Path())
	field("data_dir", m.Cfg.VM.DataDir)
	field("Forum", telegram.ForumWebLink(m.Cfg.Telegram.ChatID))
	field("VM", st)
	if st != vm.Missing {
		printResources(ctx, m, field)
		field("Autostart", describeAutostart(ctx, m))
	}
	if w := firewallWarning(ctx, m); w != "" {
		field("Firewall", w)
	}
	if st != vm.Running {
		return nil
	}
	c, err := m.Connect(ctx, 0)
	if err != nil {
		field("SSH", "unreachable: "+err.Error())
		return nil
	}
	field("IP", c.Host)
	printHome(ctx, c, field)
	field("Takopi", c.TakopiStatus(ctx))
	field("SSH", c.SSHCommand())
	return nil
}

// firewallWarning returns a warning if Docker runs on the host while libvirt
// keeps its firewall rules in nftables: Docker's iptables FORWARD policy then
// drops the VM's traffic. Empty if there is nothing to warn about.
func firewallWarning(ctx context.Context, m *vm.Manager) string {
	if m.Cfg.VM.LibvirtURI != "qemu:///system" || !vm.DockerRunning(ctx) {
		return ""
	}
	backend, ok := vm.FirewallBackend()
	if !ok || backend == "iptables" {
		return ""
	}
	return `warning: Docker runs on the host, but libvirt does not use its iptables
             firewall, so Docker may drop the VM's traffic (no internet). Set
             firewall_backend = "iptables" in /etc/libvirt/network.conf and reboot
             the host; until then "tg-agent doctor --fix" works around it.`
}

// printResources prints the VM's CPUs, memory and disk size, flagging values
// that wait for a restart or differ from the Config.
func printResources(ctx context.Context, m *vm.Manager, field func(string, any)) {
	current, next, err := m.Resources(ctx)
	if err != nil {
		field("Resources", "unknown: "+err.Error())
		return
	}
	want := vm.Wanted(m.Cfg.VM)
	const update = "run `tg-agent update`"
	field("CPUs", describeResource(fmt.Sprint(current.CPUs), fmt.Sprint(next.CPUs), fmt.Sprint(want.CPUs), update))
	field("Memory", describeResource(config.FormatMB(current.MemoryMB), config.FormatMB(next.MemoryMB), config.FormatMB(want.MemoryMB), update))
	disk := func(gb int) string { return fmt.Sprintf("%d GiB", gb) }
	if next.DiskGB == 0 {
		field("Data disk", "none, /home is on the system disk (run `tg-agent update` to move it to a data disk)")
	} else {
		hint := update
		if want.DiskGB < next.DiskGB {
			hint = "the disk cannot shrink"
		}
		field("Data disk", describeResource(disk(current.DiskGB), disk(next.DiskGB), disk(want.DiskGB), hint))
	}
	// The system disk only grows to the Config's size; a bigger one is fine.
	sys := disk(next.SystemDiskGB)
	if want.SystemDiskGB > next.SystemDiskGB {
		sys += fmt.Sprintf(" (config: %s, %s)", disk(want.SystemDiskGB), update)
	}
	field("System disk", sys)
}

// printHome tells where /home is when it is not simply on the data disk:
// waiting to move there, or with a backup of the old /home left.
func printHome(ctx context.Context, c *vm.Conn, field func(string, any)) {
	l, err := c.HomeLayout(ctx)
	if err != nil {
		return
	}
	if l.Pending {
		field("Home", "moves to the data disk when the VM restarts (`tg-agent restart`)")
	}
	for _, b := range l.Backups {
		field("Backup", fmt.Sprintf("old /home in %s; once everything works: tg-agent sh sudo rm -rf %s", b, b))
	}
}
