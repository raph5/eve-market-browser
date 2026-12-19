#!/usr/bin/env bash
set -euo pipefail

# Build build/emb.tar.gz, an archive with everything needed to run the
# application on a Debian 12 x86-64 server. See INSTALL.md.
#
# dependencies:
#   - go
#   - zig (C cross-compiler for sqlite)
#   - bun

cd "$(dirname "$0")"
out=$PWD/build/emb

rm -rf "$out"
mkdir -p "$out"/{logs,data/static-store,esi-store,website,victoriametrics}

# esi-store, linked against the glibc version of Debian 12
(
  cd apps/esi-store
  CGO_ENABLED=1 GOOS=linux GOARCH=amd64 CC="zig cc -target x86_64-linux-gnu.2.36" \
    go build -o "$out/esi-store/esi-store" .
)

# website, without NODE_ENV bun would bundle the development build of react
(
  cd apps/website
  bun install --frozen-lockfile
  bun run build
  NODE_ENV=production bun build server.js --target=node --outfile="$out/website/index.js"
  cp -R build/client "$out/website/client"
)

# scripts and config
cp -R apps/static-store apps/grafana apps/nginx "$out/"
cp apps/victoriametrics/{prometheus.yml,victoria.service} "$out/victoriametrics/"
cp apps/systemd/{start.sh,emb.service} INSTALL.md "$out/"

# archive, without the macOS metadata
find "$out" -name .DS_Store -delete
chmod -R u=rwX,go=rX "$out"
COPYFILE_DISABLE=1 tar --no-xattrs --no-mac-metadata -czf build/emb.tar.gz -C "$out" .

echo "build/emb.tar.gz is ready"
