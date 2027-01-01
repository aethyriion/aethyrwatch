#!/usr/bin/env bash
# Runs the Go tests, with a Postgres and an S3 store that are there only for them. Arguments go to "go test".
set -euo pipefail
cd "$(dirname "$0")"

name="aethyrwatch-panel-test-$$"
trap 'docker rm -f "$name" "$name-s3" >/dev/null 2>&1 || true' EXIT
docker run -d --rm --name "$name" --tmpfs /var/lib/postgresql/data -e POSTGRES_PASSWORD=test -p 127.0.0.1::5432 postgres:17-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325 -c max_connections=300 >/dev/null
port="$(docker port "$name" 5432/tcp | head -n1)"
until docker exec "$name" pg_isready -q -h 127.0.0.1 -U postgres; do sleep 0.3; done

docker run -d --rm --name "$name-s3" --tmpfs /data -e ROOT_ACCESS_KEY=test -e ROOT_SECRET_KEY=test-secret -p 127.0.0.1::7070 ghcr.io/versity/versitygw:v1.4.0@sha256:6bd4d92bb27ece3097be3c930ea702ebf275288b8711ec91421ccf81d6f36a42 --region auto posix /data >/dev/null
s3="$(docker port "$name-s3" 7070/tcp | head -n1)"

TEST_S3_URL="http://${s3}" TEST_DATABASE_URL="postgres://postgres:test@${port}/postgres?sslmode=disable" go test -race "$@" ./...
