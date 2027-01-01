#!/bin/bash
# Prepares the game server: the volume, the data pack, the agent and the first start. systemd runs it at each boot, and again
# after a failure, so every step may run twice.
set -euo pipefail
umask 077

base=/srv/aethyrwatch
packs=/var/lib/aethyrwatch/packs
uid=65532

# --- The volume. Terraform attaches it a little after the machine starts. ---
# It is known by its file system's label. Without one, it is new: then the one disk that is surely empty gets it.
# Local NVMe is lost with the machine, so it never counts; nor does what is too small to be the volume, such as a floppy drive.
find_new_disk() {
  local disk found=()
  for disk in $(lsblk --nodeps --noheadings --paths --bytes --output NAME,TYPE,SIZE | awk '$2 == "disk" && $1 !~ /nvme/ && $3 >= 5e9 {print $1}'); do
    [[ -n "$(lsblk --noheadings --output MOUNTPOINT "$disk" | tr -d ' \n')" ]] && continue
    [[ "$(lsblk --noheadings --output NAME "$disk" | wc -l)" == 1 ]] || continue # it has partitions
    # blkid's 2 means "nothing found". A damaged file system can look like that too, so the start must be all zeros.
    local status=0
    blkid --probe "$disk" >/dev/null 2>&1 || status=$?
    [[ $status == 2 && -z "$(head -c 16777216 "$disk" | tr -d '\0' | head -c 1)" ]] || continue
    found+=("$disk")
  done
  if [[ ${#found[@]} -gt 1 ]]; then
    echo "several empty disks, not choosing one: ${found[*]}" >&2
    return 1
  fi
  echo "${found[0]:-}"
}

if ! mountpoint -q "$base"; then
  for _ in {1..120}; do
    [[ -e /dev/disk/by-label/aethyrwatch ]] && break
    disk=$(find_new_disk)
    if [[ -n $disk ]]; then
      mkfs.ext4 -q -L aethyrwatch "$disk"
      udevadm settle
      break
    fi
    sleep 5
  done
  [[ -e /dev/disk/by-label/aethyrwatch ]] || { echo "no volume, neither an old one nor an empty one" >&2; lsblk --fs >&2; exit 1; }

  mkdir -p "$base"
  chattr +i "$base" # nothing can be written here by accident while the volume is away
  if ! grep -q " $base " /etc/fstab; then
    echo "LABEL=aethyrwatch $base ext4 defaults,noatime,nodev,nosuid,noexec,nofail,x-systemd.device-timeout=120 0 2" >>/etc/fstab
    systemctl daemon-reload
  fi
  mount "$base"
fi
resize2fs /dev/disk/by-label/aethyrwatch >/dev/null 2>&1 || true # the volume may have grown

chmod 0755 "$base"
install -d -m 0700 "$base/agent"
install -d -m 0700 -o "$uid" -g "$uid" "$base/config"
# What is in config belongs to the game server, so there may be links. Its own user makes these, who can do no harm with one.
# shellcheck disable=SC2016 # the inner shell fills these in
if ! setpriv --reuid="$uid" --regid="$uid" --clear-groups --no-new-privs bash -euc '
  mkdir -p "$1/local"
  # Voice on the ports the firewall opens. The rest of the file is for the server alone.
  [[ -e $1/local/voice.json ]] || printf "%s\n" "{\"provider\":\"builtin\",\"media_ports\":[3850,4149]}" >"$1/local/voice.json"
' setup "$base/config"; then
  echo "config/local cannot be prepared: is there a link that leads out of it?" >&2
  exit 1
fi

# --- The data packs. The agent downloads the one its image needs. The container reads them as its own user. ---
install -d -m 0711 /var/lib/aethyrwatch "$packs"
install -d -m 0755 /var/lib/aethyrwatch/metrics # the agent writes its figures there, and Alloy reads them

# --- The agent. ---
if ! echo "$AGENT_SHA256  /usr/local/bin/aethyrwatch-agent" | sha256sum --check --quiet 2>/dev/null; then
  # With the sign-in for private packages, if there is one. The registry refuses one that has ended even for a public package.
  docker --config /etc/aethyrwatch/docker pull --quiet "$AGENT_IMAGE" || docker --config /run/no-sign-in pull --quiet "$AGENT_IMAGE"
  container=$(docker create "$AGENT_IMAGE" none) # it never runs: this is the way to its file
  docker cp --quiet "$container:/aethyrwatch-agent" /usr/local/bin/.aethyrwatch-agent
  docker rm "$container" >/dev/null
  docker image rm "$AGENT_IMAGE" >/dev/null
  echo "$AGENT_SHA256  /usr/local/bin/.aethyrwatch-agent" | sha256sum --check --quiet
  chmod 0755 /usr/local/bin/.aethyrwatch-agent
  mv /usr/local/bin/.aethyrwatch-agent /usr/local/bin/aethyrwatch-agent
fi
/usr/local/bin/aethyrwatch-agent --check

# --- What a new machine starts with. The agent starts it. Later versions come from the panel, and image.env on the volume
# remembers them, so a machine that is replaced goes on with the version it had. ---
if [[ ! -s $base/agent/image.env ]]; then
  echo "OPENWATCH_IMAGE=$FIRST_IMAGE" >"$base/agent/image.env"
fi
