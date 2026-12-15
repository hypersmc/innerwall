#!/bin/sh
# Run focused fork tests against a dedicated throwaway database.
# Never use an existing Innerwall or NoLateral database for tests.
set -eu
cd "$(dirname "$0")/.."
net="nolateral-test-$$"
db="nolateral-test-db-$$"
docker network create "$net"
trap 'docker rm -f "$db" >/dev/null 2>&1 || true; docker network rm "$net" >/dev/null 2>&1 || true' EXIT
docker run -d --rm --name "$db" --network "$net" \
  -e POSTGRES_PASSWORD=testpassword -e POSTGRES_DB=nolateral_test postgres:17-alpine
for i in $(seq 1 30); do
  docker exec "$db" pg_isready -h 127.0.0.1 -U postgres -d nolateral_test && break
  sleep 1
done
docker exec "$db" pg_isready -h 127.0.0.1 -U postgres -d nolateral_test
docker run --rm --network "$net" --user "$(id -u):$(id -g)" \
  -e HOME=/tmp -e GOPATH=/tmp/go -e GOCACHE=/tmp/go-cache \
  -e NOLATERAL_TEST_DATABASE_URL="postgres://postgres:testpassword@$db:5432/nolateral_test?sslmode=disable" \
  -v "$PWD:/src" -w /src golang:1.26.12-alpine \
  sh -ec 'go mod tidy && go test ./internal/authn ./internal/oidclogin ./internal/oidcsetup ./internal/api ./internal/store'
docker build --target ui -t nolateral:ui-test .
docker run --rm nolateral:ui-test npm test -- \
  src/routes/settings/ExternalOperators.test.tsx \
  src/routes/settings/OperatorTokens.test.tsx \
  src/auth/permissions.test.tsx src/routes/Settings.test.tsx
docker build -t nolateral:ui-lab .
