#!/bin/bash
# Prepares the test server: an empty config, the agent and the image, which the agent then starts. systemd runs it at each boot, and
# again after a failure, so every step may run twice. A real server has a volume for all of this: ../../server/files/setup.sh.
set -euo pipefail
umask 077
base=/srv/aethyrwatch
uid=65532

# With the sign-in for private packages, if there is one. The registry refuses one that has ended even for a public package.
pull() { docker --config /etc/aethyrwatch/docker pull --quiet "$1" || docker --config /run/no-sign-in pull --quiet "$1"; }

install -d -m 0711 /var/lib/aethyrwatch /var/lib/aethyrwatch/packs # the agent downloads the one that the image needs
install -d -m 0755 "$base"
install -d -m 0700 "$base/agent"

if [[ ! -d $base/config ]]; then # once, before the server ran: afterwards the folder is the server's
  new=$(mktemp -d "$base/.new.XXXXXX")
  mkdir "$new/local"
  printf '{"provider":"builtin","media_ports":[3850,4149]}\n' >"$new/local/voice.json"
  # The server takes the sign-up code from here or from its admin commands, not from its environment.
  printf '{"players_to_start":%d,"settings":{"OW174_SIGNUP_CODE":"%s"}}\n' "$PLAYERS" "$SIGNUP_CODE" >"$new/local/operator.json"
  chown -R "$uid:$uid" "$new"
  mv "$new" "$base/config"
fi

if ! echo "$AGENT_SHA256  /usr/local/bin/aethyrwatch-agent" | sha256sum --check --quiet 2>/dev/null; then
  pull "$AGENT_IMAGE"
  container=$(docker create "$AGENT_IMAGE" none) # it never runs: this is the way to its file
  docker cp --quiet "$container:/aethyrwatch-agent" /usr/local/bin/.aethyrwatch-agent
  docker rm "$container" >/dev/null
  echo "$AGENT_SHA256  /usr/local/bin/.aethyrwatch-agent" | sha256sum --check --quiet
  chmod 0755 /usr/local/bin/.aethyrwatch-agent
  mv /usr/local/bin/.aethyrwatch-agent /usr/local/bin/aethyrwatch-agent
fi
/usr/local/bin/aethyrwatch-agent --check

# Nobody signs the image of a test. The agent wants a signature for every image but the one that is here and named in this file: that
# is why it is pulled first. What the panel could ask for later needs a signature, as on a real server. The file names it by digest.
if [[ ! -s $base/agent/image.env ]]; then
  pull "$IMAGE"
  ref=$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$IMAGE" | grep --max-count=1 "^${IMAGE%:*}@sha256:")
  echo "OPENWATCH_IMAGE=$ref" >"$base/agent/image.env"
fi
