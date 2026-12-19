#!/usr/bin/env bash
set -euo pipefail

# Build the application, sync it with /opt/emb on the production server and
# restart the service. The server must already be installed, see INSTALL.md.
#
# usage: ./update.sh user@host
#
# user must be root or have passwordless sudo

host=${1:?usage: ./update.sh user@host}
cd "$(dirname "$0")"

./bundle.sh

# --delete only applies inside the listed directories: data, logs and emb.env are
# never touched. The victoria metrics binary is downloaded on the server, so it
# has to be excluded. The files on the server must belong to the emb user.
rsync -rlptz --delete --exclude=/victoriametrics/victoria-metrics-prod \
  --rsync-path="sudo -u emb rsync" \
  build/emb/{esi-store,static-store,website,victoriametrics,grafana,nginx} \
  build/emb/{start.sh,emb.service,INSTALL.md} \
  "$host:/opt/emb/"

ssh "$host" "sudo systemctl restart emb"

echo "$host is up to date"
