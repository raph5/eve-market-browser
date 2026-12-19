#!/bin/bash

# CONFIGURATION
emb_dir=/home/raph/code/eve-market-browser
node_bin=/home/raph/.nvm/versions/node/v22.2.0/bin/node


export EMB_STATIC_STORE=$emb_dir/apps/website/static-store
export NODE_ENV=production

cd $emb_dir/apps/prometheus
./prometheus --config.file=./prometheus.yml &>> $emb_dir/prometheus.log &

cd $emb_dir/apps/esi-store
./esi-store &>> $emb_dir/esi-store.log &

cd $emb_dir/apps/website
$node_bin ./server.js &>> $emb_dir/remix.log &

wait -n
kill $(jobs -p)
