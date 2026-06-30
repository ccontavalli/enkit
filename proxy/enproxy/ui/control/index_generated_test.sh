#!/usr/bin/env bash
set -euo pipefail

html="$1"

if grep -q '%%asset:' "$html"; then
  echo "unresolved asset token in generated HTML" >&2
  exit 1
fi

grep -Eq 'control_ui/control_main-[A-Z0-9]+\.css' "$html"
grep -Eq 'control_ui/control_main-[A-Z0-9]+\.js' "$html"
