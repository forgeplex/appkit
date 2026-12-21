#!/usr/bin/env bash
# Real embedded consumers. Drivers stay outside the framework module graph.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
export GOWORK=off
case "${1:-sqlite}" in
 sqlite) driver=modernc.org/sqlite; version=v1.38.2; engine=SQLite; dialect=sqlite ;;
 duckdb) driver=github.com/duckdb/duckdb-go/v2; version=v2.20001.0; engine=DuckDB; dialect=duckdb ;;
 *) echo 'expected sqlite or duckdb' >&2; exit 2 ;;
esac
cd "$tmp"
go mod init example.org/offline
if [[ -f "$root/localstore/testdata/$dialect.sum" ]]; then cp "$root/localstore/testdata/$dialect.sum" go.sum; fi
go mod edit -replace "github.com/forgeplex/appkit=$root" -require github.com/forgeplex/appkit@v0.0.0 -require "$driver@$version"
sed -e "s|modernc.org/sqlite|$driver|g" -e "s|sqlite/|$dialect/|g" -e "s|localstore.SQLite|localstore.$engine|g" "$root/localstore/testdata/embedded_test.go.tmpl" >offline_test.go
if [[ "$dialect" == sqlite ]]; then
  cp "$root/localstore/testdata/sqlite_readonly_test.go.tmpl" readonly_test.go
fi
go test -race -mod=mod -count=1 .
go list -deps -test . >deps
if grep -E '^github.com/jackc/pgx' deps; then exit 1; fi
