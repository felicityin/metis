#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

event=$1
ref=$2
normalize() {
  local name=$1 encoded=_git- character escaped i
  if [[ $name =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]*$ && $name != _git-* ]]; then
    printf '%s\n' "$name"
    return
  fi
  # Escape bytes outside Docker's tag alphabet and the escape marker itself.
  for ((i = 0; i < ${#name}; i++)); do
    character=${name:i:1}
    case "$character" in
      [A-Za-z0-9.-]) encoded+=$character ;;
      *)
        printf -v escaped '_%02x' "'$character"
        encoded+=$escaped
        ;;
    esac
  done
  printf '%s\n' "$encoded"
}

case "$event:$ref" in
  workflow_dispatch:refs/heads/main)
    echo main
    ;;
  workflow_dispatch:refs/heads/*)
    tag=branch-$(normalize "${ref#refs/heads/}")
    if (( ${#tag} > 128 )); then
      echo "Branch name exceeds the Docker tag length limit: $ref" >&2
      exit 1
    fi
    echo "$tag"
    ;;
  push:refs/tags/*|workflow_dispatch:refs/tags/*)
    version=${ref#refs/tags/}
    tag=$(normalize "$version")
    case "$tag" in
      main|latest|branch-*)
        echo "Reserved Docker tag: $tag" >&2
        exit 1
        ;;
    esac
    if [[ ! $tag =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]]; then
      echo "Git tag cannot be published as a Docker tag: $ref" >&2
      exit 1
    fi
    echo "$tag"
    number='(0|[1-9][0-9]*)'
    stable="^v?$number\.$number\.$number(\+[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*)?$"
    if [[ $version =~ $stable ]]; then
      echo latest
    fi
    ;;
  *)
    echo "Unsupported Docker publication event and ref: $event $ref" >&2
    exit 1
    ;;
esac
