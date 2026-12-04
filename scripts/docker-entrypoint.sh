#!/bin/sh
set -eu

mkdir -p /data/files
chown -R appuser:appuser /data/files
exec gosu appuser "$@"
