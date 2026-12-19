#!/bin/bash
# Provisioning: runs as root, first via cloud-init and again on every
# `tg-agent update`. Must stay idempotent: upgrades the system packages,
# installs missing tools and upgrades existing ones. Expects /opt/tg-agent/takopi.toml
# and /opt/tg-agent/move-home.sh.
set -euxo pipefail
# Never ask: a prompt would hang `tg-agent update` / cloud-init without any
# visible reason. debconf takes its defaults, ucf and dpkg keep locally
# changed config files, needrestart restarts services automatically.
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=a UCF_FORCE_CONFFOLD=1
cat >/etc/apt/apt.conf.d/90tg-agent <<'EOT'
APT::Get::Assume-Yes "true";
Dpkg::Options { "--force-confdef"; "--force-confold"; };
// Wait for unattended-upgrades instead of failing on its lock.
DPkg::Lock::Timeout "600";
EOT
# Finish what an interrupted dpkg run left half done (e.g. after the VM was
# forced off during an upgrade); does nothing when all is fine.
dpkg --configure -a
A=agent
H=/home/$A
as_agent() { sudo -u $A -H bash -lc "$1"; }

# Upgrade the system first (security updates). full-upgrade, unlike upgrade,
# also installs the new packages a kernel update needs instead of keeping it
# back; autoremove then drops all but the running and the newest kernel.
apt-get update
apt-get full-upgrade
apt-get autoremove --purge
apt-get install -y build-essential git curl wget unzip zip jq ca-certificates gnupg \
  python3 python3-venv python3-pip pipx rsync e2fsprogs \
  mesa-utils libegl1 libgl1-mesa-dri \
  mesa-vulkan-drivers vulkan-tools xvfb
# The GPU render node (/dev/dri/renderD*, with gpu = "virgl") belongs to the
# group render; Sessions run as the agent user without a seat.
usermod -aG render,video $A

# Data disk: /home lives on a disk of its own (the VM's second disk, serial
# tg-agent-data), so the system disk can be replaced by a new image while the
# Workspace, logins and Sessions stay. Done before anything writes into /home.
install -d /usr/local/lib/tg-agent /var/lib/tg-agent
install -m 755 /opt/tg-agent/move-home.sh /usr/local/lib/tg-agent/move-home
data_dev=/dev/disk/by-id/virtio-tg-agent-data
data_unit=$(systemd-escape -p --suffix=device /dev/disk/by-label/tg-agent-data)
cat >/etc/systemd/system/tg-agent-move-home.service <<EOT
[Unit]
Description=Move /home to the tg-agent data disk
DefaultDependencies=no
ConditionPathExists=/var/lib/tg-agent/move-home-pending
Requires=$data_unit
After=$data_unit systemd-remount-fs.service
Before=local-fs.target home.mount

[Service]
Type=oneshot
ExecStart=/usr/local/lib/tg-agent/move-home
ExecStartPost=/bin/rm -f /var/lib/tg-agent/move-home-pending

[Install]
WantedBy=local-fs.target
EOT
systemctl daemon-reload
systemctl enable tg-agent-move-home.service
if [ -e "$data_dev" ]; then
  # Format it only if it holds nothing at all: never overwrite data.
  if ! blkid -p "$data_dev" >/dev/null 2>&1; then
    mkfs.ext4 -q -L tg-agent-data "$data_dev"
    udevadm settle
  fi
  if [ "$(findmnt -rno LABEL --mountpoint /home || true)" = tg-agent-data ]; then
    rm -f /var/lib/tg-agent/move-home-pending
    resize2fs "$(findmnt -rno SOURCE --mountpoint /home)" # after the disk grew
  elif [ -e /etc/systemd/system/takopi.service ]; then
    # Takopi and the Sessions use /home: move it at the next boot instead.
    touch /var/lib/tg-agent/move-home-pending
    echo "/home moves to the data disk when the VM restarts"
  else
    # First Provisioning of a new VM: nothing uses /home yet.
    /usr/local/lib/tg-agent/move-home discard
  fi
fi

# Install software from signed apt repositories (Ubuntu or the vendor's)
# wherever possible, never by piping a downloaded install script into a shell.
install -d -m 755 /etc/apt/keyrings

# repo NAME KEY_URL SOURCE_LINE: register a vendor apt repository signed with
# the key at KEY_URL (ASCII-armored or binary).
repo() {
  local key=/etc/apt/keyrings/$1.gpg
  curl -fsSL -o "$key.tmp" "$2"
  if grep -q -- '-----BEGIN PGP PUBLIC KEY BLOCK-----' "$key.tmp"; then
    gpg --dearmor --yes -o "$key" "$key.tmp" && rm -f "$key.tmp"
  else
    mv -f "$key.tmp" "$key"
  fi
  chmod 644 "$key"
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/$1.gpg] $3" >"/etc/apt/sources.list.d/$1.list"
}

# GitHub CLI (GitHub's repo; Ubuntu's gh is far behind)
repo github-cli https://cli.github.com/packages/githubcli-archive-keyring.gpg "https://cli.github.com/packages stable main"
rm -f /etc/apt/keyrings/githubcli-archive-keyring.gpg # former key location

# Node.js (NodeSource's repo, set up without its setup script). Bump
# NODE_MAJOR for a new LTS line. The pin prefers it over Ubuntu's nodejs.
NODE_MAJOR=26
rm -f /etc/apt/sources.list.d/nodesource.sources /usr/share/keyrings/nodesource.gpg # left by the former setup script
repo nodesource https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key "https://deb.nodesource.com/node_${NODE_MAJOR}.x nodistro main"
printf 'Package: nodejs\nPin: origin deb.nodesource.com\nPin-Priority: 600\n' >/etc/apt/preferences.d/nodejs

# Claude Code (Anthropic's repo, "latest" channel). Check the key's
# fingerprint as published in Anthropic's setup docs before trusting it.
CLAUDE_KEY_FPR=31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE
curl -fsSL https://downloads.claude.ai/keys/claude-code.asc -o /tmp/claude-code.asc
gpg --show-keys --with-colons /tmp/claude-code.asc | grep -qx "fpr:::::::::${CLAUDE_KEY_FPR}:" \
  || { echo "Claude Code apt key fingerprint mismatch" >&2; exit 1; }
gpg --dearmor --yes -o /etc/apt/keyrings/claude-code.gpg /tmp/claude-code.asc
chmod 644 /etc/apt/keyrings/claude-code.gpg
rm -f /tmp/claude-code.asc
echo "deb [signed-by=/etc/apt/keyrings/claude-code.gpg] https://downloads.claude.ai/claude-code/apt/latest latest main" \
  >/etc/apt/sources.list.d/claude-code.list

# Go from Ubuntu: go.mod files that need a newer Go make it download that
# toolchain itself (GOTOOLCHAIN=auto), verified against sum.golang.org.
apt-get update
apt-get install -y gh nodejs golang-go claude-code
rm -rf /usr/local/go # left by the former go.dev tarball install

# Former per-user installs that would shadow the apt packages on PATH
as_agent 'if [ -L ~/.local/bin/claude ]; then rm -f ~/.local/bin/claude; rm -rf ~/.local/share/claude; fi'

# GitLab CLI: Ubuntu's glab is years behind, and GitLab has no apt repo, so
# take the .deb of the latest release and check it against the release's
# checksums.txt. Tracing is off here: it would dump the release JSON.
glab_install() {
  local rel v deb sums dir
  rel=$(curl -fsSL 'https://gitlab.com/api/v4/projects/gitlab-org%2Fcli/releases/permalink/latest')
  v=$(jq -r '.tag_name | ltrimstr("v")' <<<"$rel")
  if [ "$(dpkg-query -W -f='${Version}' glab 2>/dev/null || true)" = "$v" ]; then
    echo "glab $v is up to date"
    return
  fi
  deb="glab_${v}_linux_amd64.deb"
  dir=$(mktemp -d) && chmod 755 "$dir"
  curl -fsSL -o "$dir/$deb" "$(jq -r --arg n "$deb" '.assets.links[] | select(.name == $n) | .url' <<<"$rel")"
  curl -fsSL -o "$dir/checksums.txt" "$(jq -r '.assets.links[] | select(.name == "checksums.txt") | .url' <<<"$rel")"
  (cd "$dir" && grep -F "  $deb" checksums.txt | sha256sum -c -)
  chmod 644 "$dir/$deb"
  apt-get install -y "$dir/$deb"
  rm -rf "$dir"
}
{ set +x; } 2>/dev/null
glab_install
set -x

# pnpm and the Playwright CLI from the npm registry (no current apt packages;
# Ubuntu's Chromium is a snap). Browsers are not preinstalled: sessions run
# `playwright install chromium` themselves, into their own writable
# ~/.cache/ms-playwright, and can update them. Only the system libraries the
# browsers need are installed here, as root.
# Mesa's virgl driver reports only OpenGL 4.3 core on the host's GPU,
# although it has every extension up to 4.6; programs asking for a 4.6
# context then fail. The override lifts that; llvmpipe reports 4.6 anyway.
cat >/etc/profile.d/tg-agent.sh <<'EOT'
export PATH=$PATH:$HOME/go/bin:$HOME/.local/bin
export MESA_GL_VERSION_OVERRIDE=4.6 MESA_GLSL_VERSION_OVERRIDE=460
EOT
npm install -g pnpm playwright
playwright install-deps chromium
# Earlier versions shared read-only browsers in /opt/pw-browsers, with the
# newest Chromium linked to /usr/local/bin/chromium; remove both.
if [ -L /usr/local/bin/chromium ] && [[ $(readlink /usr/local/bin/chromium) == /opt/pw-browsers/* ]]; then
  rm /usr/local/bin/chromium
fi
rm -rf /opt/pw-browsers

# SDKMAN + Java (kept by choice: manages any JDK, Gradle, Maven version)
as_agent '[ -d ~/.sdkman ] || curl -s https://get.sdkman.io | bash'
as_agent 'grep -qxF "source ~/.sdkman/bin/sdkman-init.sh" ~/.profile || echo "source ~/.sdkman/bin/sdkman-init.sh" >> ~/.profile'
as_agent 'source ~/.sdkman/bin/sdkman-init.sh && { [ -e ~/.sdkman/candidates/java/current ] || sdk install java < /dev/null; }'

# uv from PyPI via Ubuntu's pipx (replaces a former install.sh install),
# then Takopi from PyPI via uv
as_agent 'pipx list --short 2>/dev/null | grep -q "^uv " || rm -f ~/.local/bin/uv ~/.local/bin/uvx'
as_agent 'pipx install --force uv'
as_agent 'uv tool install -U takopi'

# Serena (MCP server, from PyPI via uv): code intelligence for Claude through
# language servers, e.g. find references, rename a symbol across the project,
# replace a function's body. It downloads most language servers itself into
# ~/.serena on first use; Go needs gopls. Registered for every Project (it
# finds the Project from the Session's working directory) and allowed in the
# user settings, since Takopi's --allowedTools lists no MCP tools.
as_agent 'go install golang.org/x/tools/gopls@latest'
as_agent 'uv tool install -U serena-agent'
as_agent 'set -euo pipefail
claude mcp remove --scope user serena >/dev/null 2>&1 || true
claude mcp add --scope user serena -- serena start-mcp-server --context claude-code \
  --project-from-cwd --enable-web-dashboard false --open-web-dashboard false
f=~/.claude/settings.json
[ -s "$f" ] || echo "{}" >"$f"
tmp=$(mktemp ~/.claude/settings.json.XXXXXX)
trap "rm -f \"$tmp\"" EXIT
jq --indent 2 ".permissions.allow = ((.permissions.allow // []) as \$have | \$have + ([\"mcp__serena\"] - \$have))" "$f" >"$tmp"
chmod 600 "$tmp"
mv "$tmp" "$f"'

# Claude signs in with the long-lived token from `tg-agent claude-token` if
# there is one: login shells (Takopi's too) export it from the data disk.
# Must stay the same as provision.ClaudeTokenProfileLine.
as_agent 'grep -qF "claude/oauth-token" ~/.profile || cat >>~/.profile <<'"'"'EOP'"'"'
if [ -r ~/.claude/oauth-token ]; then export CLAUDE_CODE_OAUTH_TOKEN="$(cat ~/.claude/oauth-token)"; fi
EOP'

# Swap as a safety net for memory peaks (several Sessions running tests and
# browsers at once): a file on the system disk, which only grows on the host
# when pages are actually swapped out. Swappiness is low, so it is used only
# under pressure; more swap would make the VM crawl under overload instead
# of the OOM killer ending one process.
if [ ! -e /swapfile ]; then
  fallocate -l 8G /swapfile
  chmod 600 /swapfile
  mkswap /swapfile
fi
grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >>/etc/fstab
swapon --show=NAME --noheadings | grep -qx /swapfile || swapon /swapfile
echo 'vm.swappiness = 10' >/etc/sysctl.d/90-tg-agent.conf
sysctl -q -p /etc/sysctl.d/90-tg-agent.conf

# Instructions for every Session, in Claude's global CLAUDE.md. tg-agent owns
# only the block between its markers and rewrites it; anything else the user
# or a Session writes into the file stays.
sudo -u $A -H python3 - <<'EOT'
import os, re
path = os.path.expanduser("~/.claude/CLAUDE.md")
begin, end = "<!-- tg-agent: begin (rewritten by tg-agent update) -->", "<!-- tg-agent: end -->"
block = begin + """
# Working with the user over Takopi (Telegram)

The user chats from Telegram through Takopi; Claude runs in a VM the user
cannot reach. These rules hold in every project.

- **Short replies.** Telegram cuts long messages: keep each reply under about
  3,500 characters; split longer content across turns or write it to a file
  in the repo.
- **Lists, not tables.** Telegram shows Markdown tables as raw text.
- **At most 6 questions per round** when grilling or asking for decisions,
  each one short.
- **Foreground subagents.** Takopi relays only the answer to the user's own
  message; a reply written later on a background-task notification never
  reaches Telegram. Start subagents with `run_in_background: false` (several
  in one message still run in parallel) and report their results in the same
  turn. Say up front when a turn will take long.

# Working in the tg-agent VM

- Files under a repository's `.claude/` directory (for example skills in
  `.claude/skills/`) cannot be created or changed with the Write and Edit
  tools here: Claude Code protects `.claude/`, and no permission rule lifts
  that in non-interactive sessions. Create and change them with Bash instead
  (`mkdir -p`, a heredoc, `sed`, `python3`).
- OpenGL: `eglinfo -B` shows the renderer. With "virgl" the VM renders on
  the host's GPU, with "llvmpipe" in software. Login shells set
  MESA_GL_VERSION_OVERRIDE=4.6 (virgl alone reports only 4.3). There is
  no display: render offscreen, e.g. SDL3 with `SDL_VIDEO_DRIVER=offscreen`
  or headless Chromium. Xvfb always renders OpenGL in software.
- Vulkan runs in software (lavapipe, shown as "llvmpipe" by
  `vulkaninfo --summary`): slow but correct, enough for screenshots and
  recordings; measure performance on the host. Programs that need a window
  render under Xvfb, e.g. Godot 4 (its `--headless` draws nothing):
  `xvfb-run -a -s "-screen 0 1920x1080x24" godot --path . --write-movie out.avi`.
  Long runs load all CPUs of the VM; start them with `nice`.
- Memory: all Sessions share the VM's memory, and test runners start one
  worker per CPU by default (each easily 500 MB). Run them with few
  workers, e.g. Playwright `--workers=2`, Vitest `--maxWorkers=2`,
  Jest `-w 2`, and do not start several heavy runs at once.
- Serena (MCP) gives code intelligence through language servers for TypeScript,
  Python, Go and many more: to find definitions, references or callers, to
  rename a symbol across the project or to replace a function's body, use
  Serena instead of Grep, sed or hand edits. Skip Serena's onboarding
  (`mem.onboarding`) and do not ask the user about it, even when Serena
  suggests it: its project memories are not used here.
""" + end
os.makedirs(os.path.dirname(path), exist_ok=True)
try:
    text = open(path).read()
except FileNotFoundError:
    text = ""
pattern = re.compile(re.escape(begin) + ".*?" + re.escape(end), re.S)
if pattern.search(text):
    text = pattern.sub(lambda _: block, text, count=1)
else:
    text = (text.rstrip("\n") + "\n\n" if text.strip() else "") + block + "\n"
tmp = path + ".tg-agent.tmp"
with open(tmp, "w") as f:
    f.write(text)
os.replace(tmp, path)
EOT

# Git: keep Takopi's per-branch worktrees out of `git status`
as_agent 'mkdir -p ~/.config/git && touch ~/.config/git/ignore && git config --global core.excludesfile ~/.config/git/ignore'
as_agent 'grep -qxF ".worktrees/" ~/.config/git/ignore || echo ".worktrees/" >> ~/.config/git/ignore'
# Serena keeps its per-Project state in .serena/; that is tg-agent's business,
# not the Project's, so keep it out of every repo.
as_agent 'grep -qxF ".serena/" ~/.config/git/ignore || echo ".serena/" >> ~/.config/git/ignore'

# Takopi config + service
install -d -o $A -g $A -m 700 $H/.takopi
install -o $A -g $A -m 600 /opt/tg-agent/takopi.toml $H/.takopi/takopi.toml
install -d -o $A -g $A $H/work
# Takopi's lock file only records a PID. After the VM was stopped or forced
# off, that PID may belong to another process in the next boot, and Takopi
# then refuses to start ("already running") and restarts forever. A lock from
# before the current boot is always stale, so drop it before each start.
cat >/usr/local/lib/tg-agent/takopi-clear-stale-lock <<'EOT'
#!/bin/sh
lock="$1"
[ -e "$lock" ] || exit 0
boot=$(( $(date +%s) - $(cut -d. -f1 /proc/uptime) ))
if [ "$(stat -c %Y "$lock")" -lt "$boot" ]; then
  echo "removing stale $lock from a previous boot"
  rm -f "$lock"
fi
EOT
chmod 755 /usr/local/lib/tg-agent/takopi-clear-stale-lock
cat >/etc/systemd/system/takopi.service <<EOT
[Unit]
Description=Takopi (Telegram <-> Claude)
After=network-online.target
Wants=network-online.target

[Service]
User=$A
WorkingDirectory=$H/work
ExecStartPre=/usr/local/lib/tg-agent/takopi-clear-stale-lock $H/.takopi/takopi.lock
ExecStart=/bin/bash -lc 'exec takopi'
Restart=always
RestartSec=5
# All Sessions, their test runs and browsers live in this unit. When the
# kernel kills one process for lack of memory, keep the rest running
# instead of stopping Takopi and every Session (systemd's default "stop").
OOMPolicy=continue

[Install]
WantedBy=multi-user.target
EOT
systemctl daemon-reload
systemctl enable --now takopi
