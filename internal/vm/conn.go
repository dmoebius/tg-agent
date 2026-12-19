package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/dmoebius/tg-agent/internal/config"
	"github.com/dmoebius/tg-agent/internal/provision"
)

// runner executes shell commands in the VM. ssh.Client is the real adapter;
// tests use a fake.
type runner interface {
	Run(ctx context.Context, out io.Writer, stdin io.Reader, cmd string) error
	Output(ctx context.Context, cmd string) (string, error)
	Interactive(ctx context.Context, cmd string) error
	Exec(ctx context.Context, tty bool, cmd string) error
	Command() string
}

// Conn is a connection into the running VM. It knows what tg-agent does
// inside the VM: waiting for Provisioning, logging Claude in, Updates and
// Takopi's service status.
type Conn struct {
	Host string
	r    runner
	out  io.Writer
}

const (
	restartTakopi = "sudo systemctl restart takopi"
)

// SSHCommand returns the ssh command line users can paste to log in.
func (c *Conn) SSHCommand() string { return c.r.Command() }

// ExitError reports the non-zero exit status of a command run by Shell.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// Shell opens a login shell in the VM (no args) or runs args there in a
// login shell, so it sees the same PATH as an interactive login. args are
// passed verbatim: each one is shell-quoted. tty requests a TTY; use it only
// when stdin is a terminal. A non-zero exit status is returned as
// *ExitError.
func (c *Conn) Shell(ctx context.Context, tty bool, args []string) error {
	cmd := ""
	if len(args) > 0 {
		q := make([]string, len(args))
		for i, a := range args {
			q[i] = shellQuote(a)
		}
		cmd = "bash -lc " + shellQuote(strings.Join(q, " "))
	}
	err := c.r.Exec(ctx, tty, cmd)
	var ee interface{ ExitCode() int }
	if errors.As(err, &ee) && ee.ExitCode() > 0 {
		return &ExitError{Code: ee.ExitCode()}
	}
	return err
}

// shellSafe are the characters a word may consist of to need no quoting.
const shellSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./=:,+@%-"

// shellQuote quotes s for a POSIX shell, leaving harmless words readable.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, shellSafe) == "" { // only safe characters
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// WaitProvisioned blocks until the initial Provisioning (cloud-init) of a
// new VM has finished; it returns at once on later boots. It prints only a
// progress line, plus cloud-init's detailed status if Provisioning failed.
func (c *Conn) WaitProvisioned(ctx context.Context) error {
	if err := c.r.Run(ctx, c.out, nil, "cloud-init status --wait"); err != nil {
		_ = c.r.Run(ctx, c.out, nil, "cloud-init status --long")
		return fmt.Errorf("provisioning failed, see /var/log/cloud-init-output.log in the VM: %w", err)
	}
	return nil
}

// TakopiStatus returns the state of the Takopi service, e.g. "active (for
// 2h5m0s)". A crashing service is "active" for a few seconds between
// restarts, so it only counts as healthy once it has been up for a while;
// otherwise the number of restarts is included.
func (c *Conn) TakopiStatus(ctx context.Context) string {
	out, _ := c.r.Output(ctx, "systemctl show takopi -p ActiveState -p NRestarts -p ActiveEnterTimestampMonotonic; cat /proc/uptime")
	return takopiStatus(out)
}

func takopiStatus(out string) string {
	props := map[string]string{}
	var uptime float64
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if k, v, ok := strings.Cut(l, "="); ok {
			props[k] = v
		} else if f := strings.Fields(l); len(f) == 2 {
			uptime, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	state := props["ActiveState"]
	if state == "" {
		return "unknown"
	}
	enteredUS, _ := strconv.ParseFloat(props["ActiveEnterTimestampMonotonic"], 64)
	up := time.Duration(uptime-enteredUS/1e6) * time.Second
	if state == "active" && enteredUS > 0 && up >= 30*time.Second {
		return fmt.Sprintf("active (for %s)", up)
	}
	if n := props["NRestarts"]; n != "" && n != "0" {
		state += fmt.Sprintf(" (restarted %s times, see `sudo journalctl -u takopi`)", n)
	}
	return state
}

// Update pushes tg into the VM's takopi.toml (keeping everything Takopi
// owns), re-runs Provisioning (which upgrades the system packages and
// installs or upgrades every tool) and restarts Takopi. It tells the user
// when the VM needs a reboot afterwards.
func (c *Conn) Update(ctx context.Context, tg config.Telegram) error {
	current, err := c.r.Output(ctx, "cat ~/.takopi/takopi.toml 2>/dev/null || true")
	if err != nil {
		return fmt.Errorf("read takopi.toml: %w", err)
	}
	files, err := provision.Files(tg, current)
	if err != nil {
		return err
	}
	type step struct{ desc, cmd, stdin string }
	// A provisioning still running (e.g. from an Update interrupted with
	// Ctrl-C) must end before its files are replaced.
	steps := []step{{"wait for a running provisioning", "sudo bash -s wait", provision.RunDetached}}
	for _, f := range files {
		steps = append(steps, step{"upload " + f.Path, upload(f), f.Content})
	}
	steps = append(steps,
		step{"provision", "sudo bash -s start", provision.RunDetached},
		step{"restart Takopi", restartTakopi, ""},
	)
	for _, s := range steps {
		fmt.Fprintf(c.out, "==> %s\n", s.desc)
		var in io.Reader
		if s.stdin != "" {
			in = strings.NewReader(s.stdin)
		}
		if err := c.r.Run(ctx, c.out, in, s.cmd); err != nil {
			if ctx.Err() != nil && s.desc == "provision" {
				return fmt.Errorf("interrupted; the provisioning goes on in the VM. Follow it with "+
					"`tg-agent sh sudo journalctl -fu %s`, or run `tg-agent update` again, which waits for it first", provision.Unit)
			}
			return fmt.Errorf("%s: %w", s.desc, err)
		}
	}
	fmt.Fprintln(c.out, "\nUpdate complete.")
	if _, err := c.r.Output(ctx, "test -e /var/run/reboot-required"); err == nil {
		fmt.Fprintln(c.out, "The VM needs a reboot to complete the update (e.g. a new kernel): run `tg-agent restart`.")
	}
	return nil
}

// growRootFS grows the partition holding / to the end of its disk and the
// filesystem on it. growpart exits with 1 if there is nothing to grow.
const growRootFS = `set -e
src=$(findmnt -no SOURCE /)
disk=/dev/$(lsblk -no PKNAME "$src")
part=$(cat /sys/class/block/$(basename "$src")/partition)
sudo growpart "$disk" "$part" || [ $? -eq 1 ]
case $(findmnt -no FSTYPE /) in
  xfs) sudo xfs_growfs / ;;
  *) sudo resize2fs "$src" ;;
esac
df -h /`

// GrowRootFS makes the VM use a grown disk at once: it grows the root
// partition and filesystem, as cloud-init otherwise does on the next boot.
func (c *Conn) GrowRootFS(ctx context.Context) error {
	if err := c.r.Run(ctx, c.out, nil, "bash -c "+shellQuote(growRootFS)); err != nil {
		return fmt.Errorf("grow the root filesystem in the VM: %w", err)
	}
	return nil
}

// GrowHomeFS makes the VM use a grown data disk at once by growing the
// filesystem on /home. If /home is not on the data disk yet, move-home grows
// it when it moves /home there.
func (c *Conn) GrowHomeFS(ctx context.Context) error {
	cmd := `src=$(findmnt -rno SOURCE --mountpoint /home) && [ "$(findmnt -rno LABEL --mountpoint /home)" = tg-agent-data ] && sudo resize2fs "$src" && df -h /home || true`
	if err := c.r.Run(ctx, c.out, nil, "bash -c "+shellQuote(cmd)); err != nil {
		return fmt.Errorf("grow the data disk's filesystem in the VM: %w", err)
	}
	return nil
}

// FSUsage is the size and use of a filesystem in the VM, in bytes.
type FSUsage struct {
	Size, Used, Avail int64
}

// DiskUsage returns the usage of the filesystems on / and /home in the VM,
// by mount point. Without a "/home" entry, /home is on the system disk.
func (c *Conn) DiskUsage(ctx context.Context) (map[string]FSUsage, error) {
	out, err := c.r.Output(ctx, "df -B1 --output=target,size,used,avail / /home")
	if err != nil {
		return nil, fmt.Errorf("df in the VM: %w", err)
	}
	return parseDF(out), nil
}

func parseDF(out string) map[string]FSUsage {
	u := map[string]FSUsage{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) != 4 {
			continue
		}
		size, err1 := strconv.ParseInt(f[1], 10, 64)
		used, err2 := strconv.ParseInt(f[2], 10, 64)
		avail, err3 := strconv.ParseInt(f[3], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			continue // header
		}
		u[f[0]] = FSUsage{Size: size, Used: used, Avail: avail}
	}
	return u
}

// HomeLayout tells where /home lives in the VM.
type HomeLayout struct {
	OnDataDisk bool     // /home is mounted from the data disk
	Pending    bool     // /home moves to the data disk at the next boot
	Backups    []string // old /home copies kept on the system disk
}

const homeLayoutCmd = `findmnt -rno LABEL --mountpoint /home || true; echo ---; ` +
	`test -e /var/lib/tg-agent/move-home-pending && echo pending || true; echo ---; ` +
	`ls -d /var/backups/tg-agent-home-* 2>/dev/null || true`

// HomeLayout reports whether /home is on the data disk, waits to be moved
// there, and which backups of the old /home exist.
func (c *Conn) HomeLayout(ctx context.Context) (HomeLayout, error) {
	out, err := c.r.Output(ctx, homeLayoutCmd)
	if err != nil {
		return HomeLayout{}, fmt.Errorf("check /home in the VM: %w", err)
	}
	return parseHomeLayout(out), nil
}

func parseHomeLayout(out string) HomeLayout {
	parts := strings.SplitN(out, "---\n", 3)
	for len(parts) < 3 {
		parts = append(parts, "")
	}
	l := HomeLayout{
		OnDataDisk: strings.TrimSpace(parts[0]) == "tg-agent-data",
		Pending:    strings.TrimSpace(parts[1]) == "pending",
	}
	for _, b := range strings.Split(parts[2], "\n") {
		if b = strings.TrimSpace(b); b != "" {
			l.Backups = append(l.Backups, b)
		}
	}
	return l
}

// upload returns a command that writes stdin to f.Path with f.Mode, without
// the content ever being readable by others. It writes a new file and
// renames it, so a bash still running the old script keeps reading that.
func upload(f provision.File) string {
	return fmt.Sprintf("sudo install -d -m 700 %[1]s && sudo sh -c 'umask 077 && cat > %[2]s.new && chmod %#[3]o %[2]s.new && mv %[2]s.new %[2]s'",
		provision.Dir, f.Path, f.Mode)
}

// GPURenderer returns the OpenGL renderer the VM gets without a display
// (eglinfo's surfaceless platform), e.g. "virgl (...)" with the Host's GPU or
// "llvmpipe (...)" for software rendering; empty if unknown.
func (c *Conn) GPURenderer(ctx context.Context) string {
	out, _ := c.r.Output(ctx, "eglinfo -B 2>/dev/null")
	return parseEGLRenderer(out)
}

func parseEGLRenderer(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(k) == "OpenGL core profile renderer" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
