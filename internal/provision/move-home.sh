#!/bin/bash
# Mounts the data disk (filesystem label tg-agent-data) on /home for good.
# If it is empty, the current /home is copied onto it first; if it already
# holds homes (a new system disk for an existing data disk), those are kept.
# The old /home is kept in /var/backups unless "discard" is given. Run only
# while nothing uses /home: at boot before local-fs.target, or during the
# first Provisioning. If copying or mounting fails, /home stays as it was.
# TG_DATA_DEV, TG_HOME, TG_BACKUPS and TG_FSTAB override paths for tests.
set -euo pipefail
label=tg-agent-data
dev=${TG_DATA_DEV:-/dev/disk/by-label/$label}
home=${TG_HOME:-/home}
backups=${TG_BACKUPS:-/var/backups}
fstab=${TG_FSTAB:-/etc/fstab}

if [ "$(findmnt -rno LABEL --mountpoint "$home" || true)" = "$label" ]; then
  exit 0
fi
# The disk may have grown while its filesystem was not mounted.
e2fsck -fp "$dev" >/dev/null || [ $? -le 1 ]
resize2fs "$dev" >/dev/null 2>&1 || true

tmp=$(mktemp -d /run/tg-agent-data.XXXXXX)
mount -t ext4 "$dev" "$tmp"
if [ -z "$(ls -A "$tmp" | grep -vx lost+found || true)" ]; then
  echo "copying $home to the data disk ..."
  if ! rsync -aHAX --numeric-ids "$home/" "$tmp/"; then
    umount "$tmp"
    rmdir "$tmp"
    echo "copying $home failed, $home is unchanged" >&2
    exit 1
  fi
else
  echo "the data disk already holds homes, using them"
fi
umount "$tmp"
rmdir "$tmp"

backup=$backups/tg-agent-home-$(date +%Y%m%d-%H%M%S)
mkdir -p "$backups"
mv "$home" "$backup"
install -d -m 755 "$home"
if ! mount -t ext4 "$dev" "$home"; then
  rmdir "$home"
  mv "$backup" "$home"
  echo "mounting the data disk failed, $home is unchanged" >&2
  exit 1
fi
grep -q "^LABEL=$label " "$fstab" || echo "LABEL=$label $home ext4 defaults,nofail 0 2" >>"$fstab"
if [ "${1:-}" = discard ]; then
  rm -rf "$backup"
else
  echo "$home is on the data disk now; the old $home is kept in $backup"
fi
