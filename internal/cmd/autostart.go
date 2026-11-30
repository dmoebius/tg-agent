package cmd

import (
	"context"
	"fmt"

	"github.com/dmoebius/tg-agent/internal/vm"
)

// applyAutostart sets whether libvirt starts the VM when the Host boots, as
// the Config says, and warns if the VM's network would not start then.
func applyAutostart(ctx context.Context, m *vm.Manager) error {
	want := m.Cfg.VM.Autostart
	current, err := m.Autostart(ctx)
	if err != nil {
		return err
	}
	if current != want {
		if err := m.SetAutostart(ctx, want); err != nil {
			return err
		}
		if want {
			fmt.Println("The VM now starts automatically when the host boots.")
		} else {
			fmt.Println("The VM no longer starts automatically when the host boots.")
		}
	}
	if want {
		if ok, err := m.NetworkAutostart(ctx); err == nil && !ok {
			fmt.Println("warning:", networkAutostartHint(m))
		}
	}
	return nil
}

// networkAutostartHint explains that the VM cannot start on boot because its
// network does not.
func networkAutostartHint(m *vm.Manager) string {
	return fmt.Sprintf("network %q does not start when the host boots, so the VM cannot either; run `virsh -c %s net-autostart %s`",
		m.Cfg.VM.Network, m.Cfg.VM.LibvirtURI, m.Cfg.VM.Network)
}

// describeAutostart formats the VM's autostart setting for status.
func describeAutostart(ctx context.Context, m *vm.Manager) string {
	current, err := m.Autostart(ctx)
	if err != nil {
		return "unknown: " + err.Error()
	}
	s := onOff(current)
	if want := m.Cfg.VM.Autostart; current != want {
		s += fmt.Sprintf(" (config: %s, run `tg-agent update`)", onOff(want))
	}
	if current {
		if ok, err := m.NetworkAutostart(ctx); err == nil && !ok {
			s += " (" + networkAutostartHint(m) + ")"
		}
	}
	return s
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
