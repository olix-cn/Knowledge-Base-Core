#!/bin/sh
set -eu

exec gosu appuser "$@"
