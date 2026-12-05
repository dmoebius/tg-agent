// Package provision defines the Provisioning payload for the VM and renders
// it as cloud-init user-data.
package provision

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/dmoebius/tg-agent/internal/config"
	"github.com/dmoebius/tg-agent/internal/takopi"
)

//go:embed provision.sh
var script string

//go:embed move-home.sh
var moveHome string

// RunDetached runs Provisioning in the VM as a systemd unit and shows its
// output, so it goes on if the connection to the host breaks. Feed it to
// `sudo bash -s wait|start` (see run-detached.sh).
//
//go:embed run-detached.sh
var RunDetached string

// Unit is the systemd unit Provisioning runs as during an Update.
const Unit = "tg-agent-provision"

// Dir is where the payload lives in the VM.
const Dir = "/opt/tg-agent"

// Command runs Provisioning in the VM (as root) once the payload is in place.
var Command = "bash " + path.Join(Dir, "provision.sh")

// File is one file of the payload, to be written into the VM.
type File struct {
	Path    string
	Mode    os.FileMode
	Content string
}

// Files returns the payload: takopi.toml (tg merged into currentTakopi, the
// VM's current ~/.takopi/takopi.toml, empty if none), provision.sh and
// move-home.sh, which provision.sh installs.
func Files(tg config.Telegram, currentTakopi string) ([]File, error) {
	tk, err := takopi.Merge(currentTakopi, tg)
	if err != nil {
		return nil, err
	}
	return []File{
		{Path: path.Join(Dir, "takopi.toml"), Mode: 0o600, Content: tk},
		{Path: path.Join(Dir, "provision.sh"), Mode: 0o700, Content: script},
		{Path: path.Join(Dir, "move-home.sh"), Mode: 0o700, Content: moveHome},
	}, nil
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// UserData renders cloud-init user-data for a new VM. The heavy lifting is
// done by provision.sh.
func UserData(c *config.Config, sshPubKey string) (string, error) {
	files, err := Files(c.Telegram, "")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, `#cloud-config
hostname: %s
users:
  - name: agent
    shell: /bin/bash
    sudo: ALL=(ALL) NOPASSWD:ALL
    ssh_authorized_keys:
      - %s
write_files:
`, config.VMName, strings.TrimSpace(sshPubKey))
	for _, f := range files {
		fmt.Fprintf(&b, `  - path: %s
    permissions: "%#o"
    encoding: b64
    content: %s
`, f.Path, f.Mode, b64(f.Content))
	}
	fmt.Fprintf(&b, "runcmd:\n  - %s\n", Command)
	return b.String(), nil
}

// ClaudeTokenFile holds the long-lived token from `claude setup-token` in the
// VM. It is on the data disk, so it survives a new system disk.
const ClaudeTokenFile = "~/.claude/oauth-token"

// ClaudeTokenProfileLine in ~/.profile hands the token to every login shell,
// so Takopi (started with bash -l) and `tg-agent sh claude` use it. provision.sh
// adds the same line.
const ClaudeTokenProfileLine = `if [ -r ~/.claude/oauth-token ]; then export CLAUDE_CODE_OAUTH_TOKEN="$(cat ~/.claude/oauth-token)"; fi`
