#!/bin/sh
set -eu

./migrate up

if [ "${SYNC_CATALOG_ON_BOOT:-false}" = "true" ]; then
  ./catalog-cli sync -dir catalog/components
fi

exec ./server
