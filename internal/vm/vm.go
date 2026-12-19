// Package vm manages the single tg-agent libvirt domain by shelling out to
// virsh / virt-install / qemu-img.
package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dmoebius/tg-agent/internal/config"
	"github.com/dmoebius/tg-agent/internal/provision"
	"github.com/dmoebius/tg-agent/internal/ssh"
)

type State string

const (
	Missing State = "missing"
	Running State = "running"
	Stopped State = "shut off"
)

type Manager struct {
	Cfg *config.Config
	Out io.Writer
}

func (m *Manager) dir() string        { return m.Cfg.VM.DataDir }
func (m *Manager) baseImg() string    { return filepath.Join(m.dir(), "base.img") }
func (m *Manager) disk() string       { return filepath.Join(m.dir(), "disk.qcow2") }
func (m *Manager) keyPath() string    { return filepath.Join(m.dir(), "id_ed25519") }
func (m *Manager) knownHosts() string { return filepath.Join(m.dir(), "known_hosts") }

func (m *Manager) run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// Output is parsed (e.g. virsh domstate prints "läuft" in German), so
	// force untranslated messages. LC_ALL overrides LANG and LC_*.
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

func (m *Manager) virsh(ctx context.Context, args ...string) (string, error) {
	return m.run(ctx, "virsh", append([]string{"-c", m.Cfg.VM.LibvirtURI}, args...)...)
}

func (m *Manager) State(ctx context.Context) (State, error) {
	// Ask for the list of domains instead of matching virsh's error text,
	// which is localized.
	names, err := m.virsh(ctx, "list", "--all", "--name")
	if err != nil {
		return "", err
	}
	if !hasDomain(names, config.VMName) {
		return Missing, nil
	}
	ds, err := m.domstate(ctx)
	if err != nil {
		return "", err
	}
	if ds == string(Running) {
		return Running, nil
	}
	return Stopped, nil
}

func hasDomain(names, name string) bool {
	for _, n := range strings.Split(names, "\n") {
		if strings.TrimSpace(n) == name {
			return true
		}
	}
	return false
}

// EnsureRunning creates the VM on first use, starts it if it is shut off and
// does nothing if it already runs. It does not wait for the VM to boot; see
// Connect.
func (m *Manager) EnsureRunning(ctx context.Context) error {
	st, err := m.State(ctx)
	if err != nil {
		return err
	}
	switch st {
	case Missing:
		return m.create(ctx)
	case Stopped:
		_, err := m.virsh(ctx, "start", config.VMName)
		return err
	default:
		fmt.Fprintln(m.Out, "VM already running")
		return nil
	}
}

// Connect returns a connection into the running VM, retrying for up to
// timeout while the VM boots (0: try once).
func (m *Manager) Connect(ctx context.Context, timeout time.Duration) (*Conn, error) {
	deadline := time.Now().Add(timeout)
	for {
		c, err := m.dial(ctx)
		if err == nil {
			return c, nil
		}
		if !time.Now().Before(deadline) {
			if timeout > 0 {
				return nil, fmt.Errorf("timed out waiting for SSH: %w", err)
			}
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

func (m *Manager) dial(ctx context.Context) (*Conn, error) {
	ip, err := m.ip(ctx)
	if err != nil {
		return nil, err
	}
	r := ssh.Client{Host: ip, Key: m.keyPath(), KnownHosts: m.knownHosts()}
	if _, err := r.Output(ctx, "true"); err != nil {
		return nil, fmt.Errorf("ssh %s: %w", ip, err)
	}
	return &Conn{Host: ip, r: r, out: m.Out}, nil
}

// create downloads the image, prepares the disk (unless one exists already)
// and defines + starts the VM.
func (m *Manager) create(ctx context.Context) error {
	for _, bin := range []string{"virsh", "virt-install", "qemu-img", "ssh", "ssh-keygen", "setfacl"} {
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("required tool %q not found in PATH", bin)
		}
	}
	if err := os.MkdirAll(m.dir(), 0o700); err != nil {
		return err
	}
	if err := m.grantHypervisorAccess(ctx); err != nil {
		return err
	}
	if _, err := os.Stat(m.keyPath()); errors.Is(err, os.ErrNotExist) {
		if _, err := m.run(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "tg-agent", "-f", m.keyPath()); err != nil {
			return err
		}
	}
	// The VM is persistent: existing disks (e.g. after the domain was
	// undefined) are reused, never wiped, so the Workspace survives.
	if _, err := os.Stat(m.disk()); err == nil {
		fmt.Fprintf(m.Out, "Reusing existing disk %s\n", m.disk())
		gb, err := m.DiskImageGB(ctx, SystemDisk)
		if err != nil {
			return err
		}
		if gb < m.Cfg.VM.SystemDiskGB {
			fmt.Fprintf(m.Out, "Growing it from %d to %d GiB\n", gb, m.Cfg.VM.SystemDiskGB)
			if err := m.GrowDisk(ctx, SystemDisk, m.Cfg.VM.SystemDiskGB); err != nil {
				return err
			}
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(m.baseImg()); errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(m.Out, "Downloading %s ...\n", m.Cfg.VM.ImageURL)
			if err := download(ctx, m.Cfg.VM.ImageURL, m.baseImg()); err != nil {
				return err
			}
		}
		if _, err := m.run(ctx, "qemu-img", "create", "-f", "qcow2", "-F", "qcow2",
			"-b", m.baseImg(), m.disk(), fmt.Sprintf("%dG", m.Cfg.VM.SystemDiskGB)); err != nil {
			return err
		}
	} else {
		return err
	}
	// The data disk holds /home. A system disk from before data disks
	// existed still has /home on it: the next update moves it over.
	if err := m.ensureDataDiskImage(ctx, m.Cfg.VM.DiskGB); err != nil {
		return err
	}
	pub, err := os.ReadFile(m.keyPath() + ".pub")
	if err != nil {
		return err
	}
	ud := filepath.Join(m.dir(), "user-data")
	md := filepath.Join(m.dir(), "meta-data")
	userData, err := provision.UserData(m.Cfg, string(pub))
	if err != nil {
		return err
	}
	if err := os.WriteFile(ud, []byte(userData), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(md, []byte("instance-id: "+config.VMName+"\n"), 0o600); err != nil {
		return err
	}
	if m.Cfg.VM.GPU == config.GPUVirgl {
		if err := CheckGPUHost(); err != nil {
			return err
		}
	}
	osVariant := m.osVariant(ctx)
	fmt.Fprintln(m.Out, "Creating VM ...")
	args := []string{
		"--connect", m.Cfg.VM.LibvirtURI,
		"--name", config.VMName,
		"--vcpus", fmt.Sprint(m.Cfg.VM.CPUs),
		"--memory", fmt.Sprint(m.Cfg.VM.MemoryMB),
		"--disk", "path=" + m.disk() + ",bus=virtio",
		"--disk", "path=" + m.diskPath(DataDisk) + ",bus=virtio,serial=" + dataDiskSerial,
		"--import",
		"--os-variant", osVariant,
		"--network", "network=" + m.Cfg.VM.Network,
		"--noautoconsole",
		"--cloud-init", "user-data=" + ud + ",meta-data=" + md,
	}
	_, err = m.run(ctx, "virt-install", append(args, gpuArgs(m.Cfg.VM.GPU)...)...)
	return err
}

// osVariant returns the configured os_variant, or FallbackOSVariant if it is
// the default but the host's osinfo-db does not know it yet. A non-default
// value is passed on as is, so virt-install reports a typo.
func (m *Manager) osVariant(ctx context.Context) string {
	v := m.Cfg.VM.OSVariant
	if v != config.DefaultOSVariant {
		return v
	}
	out, err := m.run(ctx, "virt-install", "--os-variant", "list")
	if err != nil || knowsOSVariant(out, v) {
		return v
	}
	fmt.Fprintf(m.Out, "virt-install does not know %s (old osinfo-db), using %s\n", v, config.FallbackOSVariant)
	return config.FallbackOSVariant
}

// knowsOSVariant reports whether the output of `virt-install --os-variant
// list` (one OS per line, aliases comma separated) contains v.
func knowsOSVariant(list, v string) bool {
	for _, line := range strings.Split(list, "\n") {
		for _, name := range strings.Split(line, ",") {
			if strings.TrimSpace(name) == v {
				return true
			}
		}
	}
	return false
}

// Stop shuts the VM down gracefully, forcing it off after 60 seconds.
func (m *Manager) Stop(ctx context.Context) error {
	_, err := m.shutdown(ctx, 60*time.Second)
	return err
}

// shutdown shuts the running VM down gracefully and forces it off if it is
// still not shut off after timeout. forced reports whether it had to.
func (m *Manager) shutdown(ctx context.Context, timeout time.Duration) (forced bool, err error) {
	if _, err := m.virsh(ctx, "shutdown", config.VMName); err != nil {
		return false, err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(time.Second):
		}
		// Wait for "shut off", not just "not running": a guest that is
		// shutting down reports "in shutdown".
		if ds, err := m.domstate(ctx); err != nil || ds == "shut off" {
			return false, err
		}
	}
	if _, err := m.virsh(ctx, "destroy", config.VMName); err != nil {
		// It may have shut off just in time.
		if ds, err2 := m.domstate(ctx); err2 == nil && ds == "shut off" {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// domstate returns the domain's raw state ("running", "shut off", "paused",
// "in shutdown", ...).
func (m *Manager) domstate(ctx context.Context) (string, error) {
	out, err := m.virsh(ctx, "domstate", config.VMName)
	return strings.TrimSpace(out), err
}

var ipRe = regexp.MustCompile(`(\d+\.\d+\.\d+\.\d+)/\d+`)

// ip returns the VM's IPv4 address from the DHCP lease.
func (m *Manager) ip(ctx context.Context) (string, error) {
	out, err := m.virsh(ctx, "domifaddr", config.VMName, "--source", "lease")
	if err != nil {
		return "", err
	}
	return parseIP(out)
}

func parseIP(out string) (string, error) {
	if mm := ipRe.FindStringSubmatch(out); mm != nil {
		return mm[1], nil
	}
	return "", errors.New("no IP address (yet)")
}

func download(ctx context.Context, url, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
