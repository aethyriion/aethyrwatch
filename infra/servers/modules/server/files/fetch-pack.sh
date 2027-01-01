#!/bin/bash
# Downloads one data pack: fetch-pack <SHA-256 of its archive>. Only the agent runs it. Packs never change: a new one has a new name.
set -euo pipefail
umask 077
[[ $# == 1 && $1 =~ ^[0-9a-f]{64}$ ]] || { echo "usage: fetch-pack <sha256>" >&2; exit 2; }

packs=/var/lib/aethyrwatch/packs
new=$packs/.new
uid=65532

rm -rf "$new"
mkdir "$new"
trap 'rm -rf "$new"' EXIT
# pack.curl has the bucket's address and the key that can only read it.
source=$(sed -n 's/^# bucket //p' /etc/aethyrwatch/pack.curl)
curl --config /etc/aethyrwatch/pack.curl --fail --silent --show-error --proto '=https' --retry 5 --output "$new/pack.tar" "$source/$1.tar"
echo "$1  $new/pack.tar" | sha256sum --check --quiet
mkdir "$new/data"
tar --extract --file "$new/pack.tar" --directory "$new/data" --no-same-owner --no-same-permissions
[[ -f $new/data/pack/pack.json && -f $new/data/client_profile.json ]]
chown -R "root:$uid" "$new/data"
chmod -R u=rwX,g=rX,o= "$new/data"
sync --file-system "$new"
mv --no-target-directory "$new/data" "$packs/$1"
