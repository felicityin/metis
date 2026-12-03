#!/usr/bin/env bash
set -euo pipefail

script=$(dirname "${BASH_SOURCE[0]}")/release-tags.sh
while IFS='|' read -r event ref expected; do
  actual=$(bash "$script" "$event" "$ref")
  if [[ $actual != "${expected//,/$'\n'}" ]]; then
    printf '%s %s produced: %s\n' "$event" "$ref" "$actual" >&2
    exit 1
  fi
done <<'CASES'
workflow_dispatch|refs/heads/main|main
workflow_dispatch|refs/heads/feature/docker|branch-_git-feature_2fdocker
workflow_dispatch|refs/heads/feature-docker|branch-feature-docker
push|refs/tags/release/v1|_git-release_2fv1
push|refs/tags/release-v1|release-v1
push|refs/tags/_git-release_2fv1|_git-_5fgit-release_5f2fv1
push|refs/tags/v1.2.3|v1.2.3,latest
push|refs/tags/v1.2.3+rc.1|_git-v1.2.3_2brc.1,latest
push|refs/tags/v1.2.3-rc.1|v1.2.3-rc.1
workflow_dispatch|refs/tags/v1.2.3-rc.1|v1.2.3-rc.1
push|refs/tags/EOF|EOF
CASES

for ref in refs/heads/main refs/tags/main refs/tags/latest refs/tags/branch-feature; do
  if bash "$script" push "$ref" >/dev/null 2>&1; then
    echo "Unexpected publication ref: $ref" >&2
    exit 1
  fi
done
