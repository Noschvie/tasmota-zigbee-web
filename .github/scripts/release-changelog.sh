#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Noschvie
# SPDX-License-Identifier: AGPL-3.0-or-later

# Moves the entries below "Unreleased" to a section for the release and prints
# them: release-changelog.sh v2026.12.31 CHANGELOG.md
set -euo pipefail

heading=${1#v}
heading=$(sed -E 's/^([0-9]{4})\.([0-9]{2})\.([0-9]{2})/\1-\2-\3/' <<<"$heading")
file=$2

notes=$(awk '/^## /{on = ($0 == "## Unreleased"); next} on' "$file" | sed '/./,$!d')
if [[ -z $notes ]]; then
  echo "no entries below \"## Unreleased\" in $file" >&2
  exit 1
fi
sed -i "s/^## Unreleased\$/## Unreleased\n\n## $heading/" "$file"
printf '%s\n' "$notes"
