#!/usr/bin/env bash
# Opens every screen of the panel in headless browsers, with pictures: ui/tests/screens.mjs says what it checks. Its parts run at
# the same time, each with a development panel and a database of its own.
#
#   ./screens.sh /tmp/panel-screens
#
# SKIP_UI=1 leaves the site as it was last built, PARTS="people game" runs these parts only, and CHROMIUM names the browser.
set -euo pipefail
cd "$(dirname "$0")"
out="${1:-/tmp/panel-screens}"
mkdir -p "$out" bin
work="$(mktemp -d)"
name="aethyrwatch-panel-screens-$$"
read -ra parts <<<"${PARTS:-people game update lost states}"
panels=()
end() {
  for p in "${panels[@]}"; do kill "$p" 2>/dev/null || true; done
  for p in "${parts[@]}"; do docker rm -f "$name-$p" >/dev/null 2>&1 || true; done
  rm -rf "$work"
}
trap end EXIT

if [ -z "${SKIP_UI:-}" ]; then
  (cd ui && npm ci --no-audit --no-fund --silent && npm run build --silent >/dev/null)
fi
go build -tags dev -o bin/panel-dev ./cmd/aethyrwatch-panel

shift_by=0
checks=()
for part in "${parts[@]}"; do
  shift_by=$((shift_by + 100))
  docker run -d --rm --name "$name-$part" --tmpfs /var/lib/postgresql/data -e POSTGRES_PASSWORD=dev -p 127.0.0.1::5432 postgres:17-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325 >/dev/null
  port="$(docker port "$name-$part" 5432/tcp | head -n1)"
  until docker exec "$name-$part" pg_isready -q -h 127.0.0.1 -U postgres; do sleep 0.3; done
  DEV_SHIFT=$shift_by DATABASE_URL="postgres://postgres:dev@${port}/postgres?sslmode=disable" ./bin/panel-dev >"$work/$part.panel" 2>&1 &
  panels+=("$!")
  (
    for _ in $(seq 100); do curl -s -o /dev/null "http://127.0.0.1:$((8080 + shift_by))/" && break; sleep 0.3; done
    DEV_SHIFT=$shift_by PART=$part node ui/tests/screens.mjs "$out" >"$work/$part" 2>&1
  ) &
  checks+=("$!")
done

code=0
for i in "${!parts[@]}"; do
  wait "${checks[$i]}" || code=1
  echo "== ${parts[$i]}"
  cat "$work/${parts[$i]}"
done
exit "$code"
