package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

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
	// Connect first: the disk lines show how full the disks are.
	var c *vm.Conn
	var connErr error
	var usage map[string]vm.FSUsage
	if st == vm.Running {
		if c, connErr = m.Connect(ctx, 0); connErr == nil {
			usage, _ = c.DiskUsage(ctx)
		}
	}
	if st != vm.Missing {
		printResources(ctx, m, field, usage)
		field("Autostart", describeAutostart(ctx, m))
		if next, now, err := m.GPU(ctx); err != nil {
			field("GPU", "unknown: "+err.Error())
		} else {
			renderer := ""
			if c != nil && now {
				renderer = c.GPURenderer(ctx)
			}
			field("GPU", describeGPU(m.Cfg.VM.GPU, next, now, renderer))
		}
	}
	if w := firewallWarning(ctx, m); w != "" {
		field("Firewall", w)
	}
	if st != vm.Running {
		return nil
	}
	if connErr != nil {
		field("SSH", "unreachable: "+connErr.Error())
		return nil
	}
	field("IP", c.Host)
	printHome(ctx, c, field)
	field("Takopi", c.TakopiStatus(ctx))
	if a, err := c.ClaudeAuth(ctx); err != nil {
		field("Claude", "unknown: "+err.Error())
	} else {
		s := describeClaudeAuth(a)
		if w := claudeAuthWarning(a, time.Now()); w != "" {
			s += "; warning: " + w
		}
		field("Claude", s)
	}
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
func printResources(ctx context.Context, m *vm.Manager, field func(string, any), usage map[string]vm.FSUsage) {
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
	home, homeMounted := usage["/home"]
	if next.DiskGB == 0 {
		field("Data disk", "none, /home is on the system disk (run `tg-agent update` to move it to a data disk)")
	} else {
		hint := update
		if want.DiskGB < next.DiskGB {
			hint = "the disk cannot shrink"
		}
		s := describeResource(disk(current.DiskGB), disk(next.DiskGB), disk(want.DiskGB), hint)
		if homeMounted {
			s += ", " + describeUsage(home)
		}
		field("Data disk", s)
	}
	// The system disk only grows to the Config's size; a bigger one is fine.
	sys := disk(next.SystemDiskGB)
	if want.SystemDiskGB > next.SystemDiskGB {
		sys += fmt.Sprintf(" (config: %s, %s)", disk(want.SystemDiskGB), update)
	}
	if root, ok := usage["/"]; ok {
		sys += ", " + describeUsage(root)
		if !homeMounted {
			sys += " (incl. /home)"
		}
	}
	field("System disk", sys)
}

// describeUsage formats how full a filesystem is, e.g. "12.3 GiB used,
// 45.0 GiB free (21 %)", and warns when it is nearly full.
func describeUsage(u vm.FSUsage) string {
	gib := func(b int64) string { return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30)) }
	pct := 0
	if u.Used+u.Avail > 0 {
		// Like df: the share of the space available to users.
		pct = int((u.Used*100 + u.Used + u.Avail - 1) / (u.Used + u.Avail))
	}
	s := fmt.Sprintf("%s used, %s free (%d %%)", gib(u.Used), gib(u.Avail), pct)
	if pct >= 90 {
		s += ", nearly full"
	}
	return s
}

// describeGPU formats the VM's GPU: what it runs with, what it gets at the
// next boot, what the Config says and the renderer the VM sees.
func describeGPU(cfg string, next, now bool, renderer string) string {
	name := func(virgl bool) string {
		if virgl {
			return config.GPUVirgl
		}
		return config.GPUNone
	}
	s := name(now)
	if !now {
		s += " (software rendering)"
	}
	if next != now {
		s += fmt.Sprintf(" (%s pending restart)", name(next))
	}
	if cfg != name(next) {
		s += fmt.Sprintf(" (config: %s, run `tg-agent update`)", cfg)
	}
	if renderer != "" {
		s += ", renderer: " + renderer
		if now && !strings.HasPrefix(renderer, "virgl") {
			s += "; warning: the VM does not use the host's GPU"
		}
	}
	return s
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
