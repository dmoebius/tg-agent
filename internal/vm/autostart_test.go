package vm

import "testing"

func TestInfoField(t *testing.T) {
	dominfo := `Id:             3
Name:           tg-agent
UUID:           0b6c1f0e-0000-4000-8000-000000000000
OS Type:        hvm
State:          running
CPU(s):         8
Persistent:     yes
Autostart:      enable
Managed save:   no
`
	if v, err := infoField(dominfo, "Autostart"); err != nil || v != "enable" {
		t.Errorf("dominfo: got %q, %v", v, err)
	}
	netinfo := "Name:           default\nActive:         yes\nPersistent:     yes\nAutostart:      no\nBridge:         virbr0\n"
	if v, err := infoField(netinfo, "Autostart"); err != nil || v != "no" {
		t.Errorf("net-info: got %q, %v", v, err)
	}
	if _, err := infoField("Name: x\n", "Autostart"); err == nil {
		t.Error("missing field: expected error")
	}
}
