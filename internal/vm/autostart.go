package vm

import (
	"context"
	"fmt"
	"strings"

	"github.com/dmoebius/tg-agent/internal/config"
)

// Autostart reports whether libvirt starts the VM when the Host boots.
func (m *Manager) Autostart(ctx context.Context) (bool, error) {
	out, err := m.virsh(ctx, "dominfo", config.VMName)
	if err != nil {
		return false, err
	}
	v, err := infoField(out, "Autostart")
	if err != nil {
		return false, err
	}
	return v == "enable", nil
}

// SetAutostart makes libvirt start the VM when the Host boots, or not.
func (m *Manager) SetAutostart(ctx context.Context, on bool) error {
	args := []string{"autostart", config.VMName}
	if !on {
		args = append(args, "--disable")
	}
	_, err := m.virsh(ctx, args...)
	return err
}

// NetworkAutostart reports whether libvirt starts the VM's network when the
// Host boots. Without it the VM cannot start on boot either.
func (m *Manager) NetworkAutostart(ctx context.Context) (bool, error) {
	out, err := m.virsh(ctx, "net-info", m.Cfg.VM.Network)
	if err != nil {
		return false, err
	}
	v, err := infoField(out, "Autostart")
	if err != nil {
		return false, err
	}
	return v == "yes", nil
}

// infoField returns the value of a "Key:   value" line in the output of
// `virsh dominfo` or `virsh net-info`.
func infoField(out, key string) (string, error) {
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("no %q in virsh output: %q", key, out)
}
