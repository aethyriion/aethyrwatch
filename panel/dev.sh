#!/usr/bin/env bash
# Runs the panel on this machine with a sign-in that asks for no password and game servers that only pretend.
# Open http://127.0.0.1:8080 and choose mira (admin) or ivo (moderator). Ctrl+C ends it and removes its database.
set -euo pipefail
cd "$(dirname "$0")"

name="aethyrwatch-panel-dev-$$"
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT
docker run -d --rm --name "$name" --tmpfs /var/lib/postgresql/data -e POSTGRES_PASSWORD=dev -p 127.0.0.1::5432 postgres:17-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325 >/dev/null
port="$(docker port "$name" 5432/tcp | head -n1)"
until docker exec "$name" pg_isready -q -h 127.0.0.1 -U postgres; do sleep 0.3; done

if [ -z "${SKIP_UI:-}" ]; then
  (cd ui && npm ci --no-audit --no-fund --silent && npm run build --silent >/dev/null)
fi
mkdir -p bin
go build -tags dev -o bin/panel-dev ./cmd/aethyrwatch-panel
DATABASE_URL="postgres://postgres:dev@${port}/postgres?sslmode=disable" ./bin/panel-dev
