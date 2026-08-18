#!/usr/bin/env bash
set -euo pipefail

test -s "$1"
grep -q 'auth_main' "$1"
grep -q '%ENPROXY_AUTH_BOOTSTRAP%' "$1"
