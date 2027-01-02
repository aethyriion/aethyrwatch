#!/bin/bash
# Starts the test server: the data pack, an empty config, the container. systemd runs it again after a failure.
set -euo pipefail
umask 077
config=/srv/aethyrwatch/config
packs=/var/lib/aethyrwatch/packs
uid=65532

install -d -m 0711 /var/lib/aethyrwatch "$packs"
[[ -d $packs/$PACK ]] || /usr/local/lib/aethyrwatch/fetch-pack "$PACK"

if [[ ! -d $config ]]; then # once, before the server ran: afterwards the folder is the server's
  new=$(mktemp -d)
  mkdir "$new/local"
  printf '{"provider":"builtin","media_ports":[3850,4149]}\n' >"$new/local/voice.json"
  # The server takes the sign-up code from here or from its admin commands, not from its environment.
  printf '{"players_to_start":%d,"settings":{"OW174_SIGNUP_CODE":"%s"}}\n' "$PLAYERS" "$SIGNUP_CODE" >"$new/local/operator.json"
  chown -R "$uid:$uid" "$new"
  install -d -m 0755 /srv/aethyrwatch
  mv "$new" "$config"
fi

# With the sign-in for private packages, if there is one. The registry refuses one that has ended even for a public package.
docker --config /etc/aethyrwatch/docker pull --quiet "$IMAGE" || docker --config /run/no-sign-in pull --quiet "$IMAGE"
docker compose --file /etc/aethyrwatch/compose.yaml up --detach
