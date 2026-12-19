# tg-agent

Linux CLI that manages **one** libvirt VM (Ubuntu 26.04 LTS), runs Claude Code
inside it and connects the sessions to **one** Telegram bot via
[Takopi](https://github.com/banteg/takopi) (one forum topic per session).

## Commands

### `tg-agent start`

Creates the VM on first run (download image, cloud-init), starts it, waits for provisioning. When it creates the VM (first run, or after `delete`) it asks for CPUs, memory and data disk size, offering the Config's values, and saves the answers; without a terminal it uses the Config's values. Starting an existing VM does not ask. `start` (and `restart`) also sets whether the VM starts when the Host boots, see [Autostart](#autostart).

### `tg-agent stop`

Shuts the VM down.

### `tg-agent restart`

Shuts the running VM down and starts it again, like `stop` followed by `start` (running Sessions are interrupted). Fails if the VM is not running.

### `tg-agent status`

Show config file and `data_dir` paths, Forum link, VM state, CPUs, memory, data disk and system disk size (flagging values pending a restart or differing from the Config; while the VM runs also how full each disk is, warning from 90 %), autostart, IP, how Claude is signed in (and when that ends), whether `/home` still waits to move to the data disk or an old copy of it is left, Takopi service, SSH command. Warns if Docker runs on the Host while libvirt does not use `firewall_backend = "iptables"` (see [Docker on the Host](#docker-on-the-host)).

### `tg-agent doctor [--fix]`

Finds out why the bot does not answer. `status` only shows whether the Takopi service runs; `doctor` checks the whole path: bot token and the bot's rights in the forum, a webhook blocking polling, VM state and SSH, the VM's network step by step (Host, internet, DNS, `api.telegram.org`), the Takopi service, whether its config in the VM matches `config.toml`, Claude's login and errors in Takopi's log.

Without flags it only reports.

`--fix` also repairs what it can: starts a stopped VM, removes a webhook, lets the VM's traffic through Docker's firewall on the Host (asks for your sudo password; every sudo command is printed before it runs) and restarts Takopi. Exits with status 1 if problems remain.

### `tg-agent update [--cpus N] [--memory SIZE] [--data-disk SIZE] [--system-disk SIZE] [--autostart[=false]] [--gpu virgl|none]`

Writes the flags to the Config, then brings the running VM in line with the Config: attaches a data disk if the VM has none yet (see [Data disk](#data-disk)), grows the disks, sets CPUs and memory and autostart, merges the Telegram settings into Takopi's config, re-runs the provisioning script (apt upgrade, installs new tools, upgrades Claude, Takopi etc.), restarts Takopi. Values changed by hand in `config.toml` are applied too. `SIZE` takes units (`16G`, `16384M`); a plain number means GiB. `--data-disk` (`/home`) and `--system-disk` (Ubuntu and the tools) set the two disks independently; both only grow, and the VM uses the new space at once. `--disk` is the former name of `--data-disk` and still works. `--autostart=false` stops the VM from starting when the Host boots, `--autostart` turns it back on (see [Autostart](#autostart)).

Provisioning runs in the VM as the systemd unit `tg-agent-provision`, and `update` shows its output. Ctrl-C therefore only stops watching: the provisioning goes on in the VM instead of breaking off halfway through apt. Follow it with `tg-agent sh sudo journalctl -fu tg-agent-provision`; the next `update` waits for it first. Each provisioning also starts with `dpkg --configure -a`, which finishes an install left half done, and apt waits up to 10 minutes for the lock of `unattended-upgrades`.

New CPUs and memory, and moving `/home` to a new data disk, need a restart of the VM: `update` shows old and new values and asks before restarting (running Sessions are interrupted); without a terminal it refuses, and the change takes effect on the next `restart` (or `stop` and `start`).

### `tg-agent auth`

Signs Claude in the VM in with a token that lasts a year. It runs `claude setup-token` in the VM: open the link it shows in your browser and approve, then paste the token it prints (it starts with `sk-ant-`). tg-agent stores it in the VM in `~/.claude/oauth-token` (mode 600, on the data disk), makes login shells export it as `CLAUDE_CODE_OAUTH_TOKEN` (`~/.profile`), checks that Claude accepts it and restarts Takopi. Run it again to renew the token. Needs a terminal and a Claude subscription. See [Claude sign-in](#claude-sign-in).

### `tg-agent shell` (aliases `sh`, `ssh`) `[<command> [<args>...]]`

Without arguments: login shell in the VM as `agent`.

With arguments: runs the command in a login shell in the VM (stdin/stdout/stderr passed through, TTY only if stdin is a terminal) and exits with its exit code. Arguments are passed verbatim, so remote `~` or `$VAR` must go through a shell: `tg-agent sh bash -c 'cat ~/.takopi/takopi.toml'`

### `tg-agent delete [--wipe-disk | --wipe-all]`

Start over. `delete` shuts the VM down (forced off after 30 s) and removes it from libvirt (`virsh undefine`); disks, `data_dir` and config are kept, so `start` re-creates the VM on the existing disks.

`--wipe-disk` also removes `data_dir` (both disks, base image, SSH key, cloud-init files) and the libvirt storage pool pointing at it: all Projects and Sessions are lost.

`--wipe-all` also removes the whole config directory (`~/.config/tg-agent`, including the bot token), so `start` runs the first-run setup again. Shows what will be destroyed and asks you to type the VM name; refuses without a terminal. Missing parts are skipped, so it also cleans up after a half-failed `start`. The search ACLs added by `start` are kept.


## Setup

Prerequisites (checked on start, including install hints): `virsh`, `virt-install`, `qemu-img`, `ssh`, running libvirtd with network `default`, `/dev/kvm`.

1. On first run, `tg-agent start` interactively asks for the bot token, then asks you to post a message mentioning the bot in the forum; from that message it detects the forum chat ID and your Telegram user ID and offers them as defaults (manual entry works too). At least one allowed user ID is required. Everything is stored in `~/.config/tg-agent/config.toml` (0600). Beforehand: create a bot via @BotFather and a group with Topics enabled. The setup then prints a link (`https://t.me/<bot>?startgroup=true&admin=manage_topics`) that adds the bot to the group as admin with just "Manage Topics" (a bot cannot promote itself). `start` and `update` verify this right, because Takopi refuses to run without it; interactively they wait until it is granted.
2. It then creates the VM (takes a few minutes the first time) and signs Claude in with `tg-agent auth` (Claude subscription).

### Claude sign-in

A sign-in with `claude auth login` ends after a few weeks, and using Claude does not extend it; then the bot stops answering. tg-agent therefore signs Claude in with a token from `claude setup-token`, which lasts a year and is meant for unattended use. `start` sets it up when Claude is not signed in; `tg-agent auth` sets it up or renews it at any time. The token takes precedence over a sign-in from `claude auth login`. `status` and `doctor` show how Claude is signed in and warn two weeks before a sign-in ends and a month before the token runs out. A token cannot use Remote Control or claude.ai connectors; locally configured MCP servers work.

VM resources default to half of the Host's CPUs, 8 GiB memory, a 60 GiB data disk and a 30 GiB system disk (`cpus`, `memory_mb`, `disk_gb`, `system_disk_gb` in `[vm]` of `config.toml`). Limits: 1 up to the Host's CPUs, at least 2 GiB memory (warning above 75 % of the Host's), at least 20 GiB for each disk.

The VM is persistent: stopping, starting and updating keep everything in it, including `~/work`. If the libvirt domain disappears, `tg-agent start` redefines it on top of the existing disks.

### Data disk

The VM has two disks in `data_dir`: the system disk `disk.qcow2` (Ubuntu and the installed tools) and the data disk `data.qcow2`, which is mounted on `/home` and holds everything of the user `agent`: the Workspace, the Claude and `gh`/`glab` logins, Takopi's config and the Sessions. That way a later Ubuntu release can come as a fresh system disk built from the new image while the data disk stays, instead of an in-place release upgrade (see `docs/adr/0004-separate-data-disk.md`). Whatever Sessions install outside `/home` (e.g. with `sudo apt`) lives on the system disk.

VMs created before the data disk existed have only one disk. `tg-agent update` migrates them:

1. It creates `data.qcow2` (`disk_gb`) and attaches it to the running VM.
2. Provisioning formats it (only if it holds no filesystem at all) and marks `/home` to be moved. Moving it while Takopi and the Sessions work in it is not safe, so this happens at the next boot.
3. `update` asks to restart the VM. During that boot, before any service starts, `/home` is copied onto the data disk, which takes the longer the bigger the Workspace is, and mounted there. If copying fails, the VM boots with the old `/home` and tries again at the next boot.
4. The old `/home` stays on the system disk in `/var/backups/tg-agent-home-<date>`. `status` shows it; delete it once everything works: `tg-agent sh sudo rm -rf /var/backups/tg-agent-home-<date>`.

Without a terminal `update` does not restart the VM; the move then happens at the next `tg-agent restart`.

### Memory

All Sessions run inside the systemd unit `takopi`, together with their test runs and browsers, and share the VM's memory (`memory_mb`). When it runs out, the kernel's OOM killer ends one process; the unit has `OOMPolicy=continue`, so Takopi and the other Sessions keep running (systemd's default would stop the whole unit). Provisioning also adds an 8 GB swap file on the system disk (`/swapfile`, `vm.swappiness = 10`) as a safety net for peaks; on the Host its disk image grows only when pages are swapped out. The managed `CLAUDE.md` block asks Sessions to run test runners with few workers. Give the VM more memory with `tg-agent update --memory 16G` if Sessions often run heavy tests in parallel.

### GPU

By default the VM has no GPU and renders OpenGL in software (llvmpipe). With `tg-agent update --gpu virgl` (`gpu = "virgl"` in `[vm]`) it gets a virtio-gpu with 3D acceleration whose OpenGL calls run on the Host's GPU through VirGL; the Host keeps using its GPU as before. Mesa's virgl driver reports only OpenGL 4.3 core although it has every extension up to 4.6, so Provisioning sets `MESA_GL_VERSION_OVERRIDE=4.6` and `MESA_GLSL_VERSION_OVERRIDE=460` for all login shells (Takopi's Sessions too); with that, a game asking for an OpenGL 4.6 context (Baller) renders on the Arc about 15-30 times faster per render pass than in software. There is no display (`egl-headless`): programs render offscreen, e.g. SDL3 with `SDL_VIDEO_DRIVER=offscreen` or headless Chromium. It takes effect when the VM restarts; `update` asks for that. `--gpu none` turns it off again.

The Host needs a GPU render node (`/dev/dri/renderD*`) and QEMU's OpenGL modules (on Ubuntu `qemu-system-modules-opengl`, recommended by `qemu-system-x86`); `start` and `update` check both. `status` shows the renderer the VM sees: `virgl (…)` means the Host's GPU, `llvmpipe` software. Vulkan on the Host's GPU (Venus) is not set up: libvirt has no setting for it, and on Intel Meteor Lake it also needs `-accel kvm,honor-guest-pat=on`. Vulkan in the VM runs in software instead (lavapipe, from `mesa-vulkan-drivers`): slow but correct, enough for agents checking screenshots or recordings. Programs that need a window, such as Godot 4 (its `--headless` renders nothing), run under Xvfb (`xvfb-run`), which Provisioning installs along with `vulkan-tools`.

### Autostart

The VM starts automatically when the Host boots: `start`, `restart` and `update` set libvirt's autostart flag for it (`virsh autostart`), and libvirt starts it at boot, without anybody logged in and without `tg-agent`. Turn it off with `tg-agent update --autostart=false` and back on with `tg-agent update --autostart`; both write `autostart` in `[vm]` of `config.toml` and apply it at once. A value changed by hand in `config.toml` is applied by the next `update` (or `start`). `status` shows the setting and warns if the libvirt network (`default`) does not start on boot itself, since the VM cannot start without it (fix: `virsh -c qemu:///system net-autostart default`). No root is needed for any of this, only membership in the `libvirt` group like for the other commands.

If Docker runs on the Host, see [Docker on the Host](#docker-on-the-host): the rules `tg-agent doctor --fix` adds do not survive a reboot, so the VM would start without internet.

### Projects and topics

Takopi runs in topic mode: every forum topic is bound to one project and branch and keeps its own Claude session, which survives VM restarts.

Projects are registered with Takopi inside the VM, not in `config.toml`. Either do it via SSH (`tg-agent status` prints the command) or simply ask Claude in any topic:

    git clone git@github.com:you/foo.git ~/work/foo
    cd ~/work/foo && takopi init foo

`takopi init` uses `.worktrees` for branch worktrees and the repo's default branch as their base. Takopi picks up the change immediately (`watch_config`). Private repositories need git credentials in the VM: log in once with `gh auth login` / `glab auth login` or add an SSH key.

`tg-agent update` only merges its own keys (bot token, chat ID, allowed users, also for file transfer with `/file`, topic mode) into `~/.takopi/takopi.toml`; projects and other Takopi settings are kept. A few settings are only defaults, set when missing and then left to you: `default_engine = "claude"`, `[transports.telegram.files] enabled = true`, `show_resume_line = false`, `message_overflow = "split"` (long answers are split into several messages instead of cut off) and `[claude] allowed_tools = ["Bash", "Read", "Edit", "Write", "WebSearch", "WebFetch"]` (Takopi itself allows only the first four, so Sessions could not search or fetch web pages).

Send `/topic <alias> @<branch>` in the forum: Takopi creates a new topic named after it and binds it. A topic you create by hand in Telegram stays unbound until you send `/ctx set <alias> @<branch>` in it. `/ctx` shows the binding, `/new` resets the topic's session.

Inside the VM (user `agent`, passwordless sudo, so sessions can install packages themselves): GitHub CLI `gh`, GitLab CLI `glab`, Java + SDKMAN, Node LTS + pnpm, Playwright CLI with the system libraries for Chromium (no browsers preinstalled: sessions run `playwright install chromium`, which puts them into their own `~/.cache/ms-playwright`), Go, Python + uv, Claude Code, Takopi (systemd service `takopi`, working directory `~/work`).

Claude gets code intelligence through [Serena](https://github.com/oraios/serena), an MCP server on top of language servers (TypeScript, Python, Go and many more; Serena downloads most of them itself into `~/.serena`, Provisioning installs `gopls`). Claude can find definitions, references and callers, rename a symbol across the project and replace a function's body instead of using Grep and sed. Provisioning installs Serena from PyPI (`uv tool install serena-agent`), registers it for all Projects (`claude mcp add --scope user`; it finds the Project from the Session's working directory) and allows its tools in `~/.claude/settings.json` (`mcp__serena`), since Takopi's `--allowedTools` lists no MCP tools. Serena runs on language servers only, not on its paid JetBrains plugin. Its per-Project state in `.serena/` is ignored by git in the VM (global `~/.config/git/ignore`), so it never shows up in a Project.

Provisioning also maintains a block of instructions for every Session in Claude's global `~/.claude/CLAUDE.md`, between `<!-- tg-agent: begin … -->` and `<!-- tg-agent: end -->`; the rest of the file is left alone. It holds rules for working with the user over Telegram (short replies, lists instead of tables, at most 6 questions per round, subagents in the foreground so their results reach Telegram) and tells Claude to create and change files under a repo's `.claude/` (e.g. skills) with Bash: Claude Code protects that directory from its Write and Edit tools, and in non-interactive sessions like Takopi's no permission rule (`Edit(.claude/skills/)` in `settings.json` or `settings.local.json`) lifts that.

Provisioning installs from signed apt repositories wherever possible and does not pipe downloaded install scripts into a shell:

- From Ubuntu: Go (newer toolchains required by a `go.mod` are downloaded and checksum-verified by Go itself), Python, pipx.
- From the vendors' apt repos: `gh` (GitHub), Node.js (NodeSource), and Claude Code (Anthropic, `latest` channel, key fingerprint checked). These are updated by `apt upgrade` during `tg-agent update`, not by `claude update`.
- `glab` comes as a release `.deb` checked against the release's `checksums.txt`, because GitLab has no apt repo and Ubuntu's version is very old.
- pnpm and Playwright come from npm, uv and Takopi from PyPI.
- The one exception is SDKMAN, which is still installed via its install script.

Note: with `qemu:///system` the qemu user (`libvirt-qemu` or `qemu`) must be able to reach the disk in `data_dir` (default `~/.local/share/tg-agent`). `tg-agent start` therefore adds a search-only ACL (`setfacl -m u:libvirt-qemu:x`) to `data_dir` and to each of its parent directories that you own and that others cannot enter, like virt-manager does. If you do not want that, set `data_dir` to e.g. `/var/lib/libvirt/images/tg-agent`.

### Docker on the Host

If Docker runs on the Host, the VM may have no internet: the Takopi service is "active" but the bot never answers. Docker sets the policy of the iptables `FORWARD` chain to DROP and only accepts its own networks; libvirt's nftables rules live in a separate table and cannot override that. `tg-agent doctor --fix` adds accept rules for the VM's bridge to Docker's `DOCKER-USER` chain. They last until the Host reboots. For a permanent solution set `firewall_backend = "iptables"` in `/etc/libvirt/network.conf` and restart libvirtd, so libvirt puts its rules into the same chain as Docker. `tg-agent status` warns as long as Docker runs and that setting is missing.

## Development

    make build && make test

## Claude skills

The skills from [mattpocock/skills](https://github.com/mattpocock/skills) are provided as a plugin (`mattpocock-skills@mattpocock`), configured in `.claude/settings.json`. Claude Code offers to install it when the repo is opened and keeps the plugin up to date. The repo configuration for the skills lives in `CLAUDE.md` and `docs/agents/`.
