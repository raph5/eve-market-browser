#!/usr/bin/env bash

# Application entrypoint. The paths are relative to the root of the bundle.
cd "$(dirname "$0")" || exit 1

export EMB_STATIC_STORE=$PWD/data/static-store
export NODE_ENV=production

./esi-store/esi-store -db data/esi-store.db &>> logs/esi-store.log &
node website/index.js &>> logs/website.log &

# If one process stops, stop the other one and let systemd restart everything
wait -n
kill $(jobs -p)
