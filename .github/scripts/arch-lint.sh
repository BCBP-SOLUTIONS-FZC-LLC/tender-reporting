#!/usr/bin/env bash
# Installs go-arch-lint if missing, then enforces .go-arch-lint.yml rules.
#
# go-arch-lint fails on a component whose directory does not exist. The service, events and mocks components are
# declared before the stages that build them, so an absent directory is created empty for the run and removed after
# it, which applies the rules without failing on a component that has no code yet.
set -euo pipefail

if ! command -v go-arch-lint >/dev/null; then
  go install github.com/fe3dback/go-arch-lint@v1.15.0
fi

created=()
cleanup() {
  local d
  for d in ${created[@]+"${created[@]}"}; do
    rmdir "$d" 2>/dev/null || true
  done
}
trap cleanup EXIT

while IFS= read -r pattern; do
  dir="${pattern%%/\*\*}"
  if [ ! -d "$dir" ]; then
    mkdir -p "$dir"
    created+=("$dir")
  fi
done < <(sed -nE 's/^[[:space:]]+in:[[:space:]]+([^[:space:]]+)[[:space:]]*$/\1/p' .go-arch-lint.yml)

go-arch-lint check --project-path .
