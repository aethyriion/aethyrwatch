#!/usr/bin/env bash
# Tests the sign-in with a real Authentik, set up by the blueprints in ../cluster/authentik. Everything runs in a Docker network
# that has no way out and no port on this computer, with secrets that are made here and kept nowhere. It takes a few minutes.
set -euo pipefail
cd "$(dirname "$0")"

postgres="postgres:17-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325"
version="$(sed -n 's/^ *version: \(20[0-9.]*\)$/\1/p' ../cluster/authentik/authentik.yaml)"
digest="$(sed -n 's/.*image: { digest: \(sha256:[0-9a-f]*\) }.*/\1/p' ../cluster/authentik/authentik.yaml)"
authentik="ghcr.io/goauthentik/server:${version:?}@${digest:?}"
random() { od -An -N24 -tx1 /dev/urandom | tr -d ' \n'; }

name="aethyrwatch-panel-authentik-$$"
settings="$(mktemp)"
clients="$(mktemp)"
clean() {
  docker rm -f "$name-db" "$name-server" "$name-worker" "$name-sink" >/dev/null 2>&1 || true
  docker network rm "$name" >/dev/null 2>&1 || true
  rm -f "$settings" "$clients"
}
trap clean EXIT

export AK_URL="http://198.51.100.10:9000" # Authentik wants to know it before it starts
export AK_PASSWORD AK_TOKEN PANEL_SECRET
AK_PASSWORD="$(random)" AK_TOKEN="$(random)" PANEL_SECRET="$(random)"
cat >"$settings" <<END
AUTHENTIK_SECRET_KEY=$(random)
AUTHENTIK_POSTGRESQL__HOST=$name-db
AUTHENTIK_POSTGRESQL__NAME=authentik
AUTHENTIK_POSTGRESQL__USER=postgres
AUTHENTIK_POSTGRESQL__PASSWORD=$AK_PASSWORD
AUTHENTIK_BOOTSTRAP_PASSWORD=$AK_PASSWORD
AUTHENTIK_BOOTSTRAP_TOKEN=$AK_TOKEN
AUTHENTIK_BOOTSTRAP_EMAIL=admin@example.com
AUTHENTIK_ERROR_REPORTING__ENABLED=false
AUTHENTIK_WEB__BASE_URL=$AK_URL
AUTHENTIK_DISABLE_UPDATE_CHECK=true
AUTHENTIK_OUTPOSTS__DISCOVER=false
AUTHENTIK_WEB__WORKERS=1
AUTHENTIK_WORKER__PROCESSES=1
AUTHENTIK_WORKER__THREADS=2
PANEL_OIDC_SECRET=$PANEL_SECRET
OTF_OIDC_SECRET=$(random)
GRAFANA_OIDC_SECRET=$(random)
END

docker network create --internal --subnet 198.51.100.0/24 "$name" >/dev/null # addresses for documentation: nobody has them
docker run -d --name "$name-db" --network "$name" --tmpfs /var/lib/postgresql/data -e POSTGRES_PASSWORD="$AK_PASSWORD" -e POSTGRES_DB=authentik "$postgres" -c max_connections=300 >/dev/null
until docker exec "$name-db" pg_isready -q -h 127.0.0.1 -U postgres; do sleep 0.3; done
# The same blueprints as in the cluster, except for where Authentik tells of a sign-out: here that is the sink below. It must be in
# the blueprint, because Authentik applies it again and again, and so undoes a change made in any other way.
told="https://panel.aethyrwatch.gg/auth/backchannel-logout"
grep -qF "$told" ../cluster/authentik/blueprints/30-oidc.yaml || { echo "the blueprint does not tell the panel of sign-outs" >&2; exit 1; }
sed "s#$told#http://198.51.100.12:8000/#" ../cluster/authentik/blueprints/30-oidc.yaml >"$clients"
chmod 644 "$clients" # Authentik runs as another user
blueprints=()
for file in "$PWD"/../cluster/authentik/blueprints/*.yaml "$PWD"/../authentik-theme/blueprints/*.yaml; do
  from="$(realpath "$file")"
  if [[ "$file" == */30-oidc.yaml ]]; then from="$clients"; fi
  blueprints+=(-v "$from:/blueprints/mounted/aethyrwatch/$(basename "$file"):ro")
done
for part in "server 198.51.100.10" "worker 198.51.100.11"; do
  read -r part ip <<<"$part"
  docker run -d --name "$name-$part" --network "$name" --ip "$ip" --env-file "$settings" "${blueprints[@]}" "$authentik" "$part" >/dev/null
done
# It keeps the sign-outs that Authentik sends, a line each, for the test to bring to the panel: the panel listens where no container can go.
docker run -d --name "$name-sink" --network "$name" --ip 198.51.100.12 --entrypoint python "$authentik" -u -c '
from http.server import BaseHTTPRequestHandler, HTTPServer
all = []
class Sink(BaseHTTPRequestHandler):
    def answer(self, body):
        self.send_response(200); self.end_headers(); self.wfile.write(body)
    def do_GET(self): self.answer(b"\n".join(all))
    def do_POST(self):
        all.append(self.rfile.read(int(self.headers["Content-Length"]))); self.answer(b"")
HTTPServer(("", 8000), Sink).serve_forever()' >/dev/null

address() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$1"; }
export SINK_URL="http://198.51.100.12:8000" AK_NAME="$name" TEST_DATABASE_URL
TEST_DATABASE_URL="postgres://postgres:$AK_PASSWORD@$(address "$name-db"):5432/postgres?sslmode=disable"
go test -race -count=1 -timeout 15m -run TestRealAuthentik -v "$@" ./internal/web
