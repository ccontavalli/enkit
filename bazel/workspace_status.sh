#!/usr/bin/env bash
#
# To learn more about status commands, read:
#    https://docs.bazel.build/versions/main/user-manual.html#workspace_status
#
# Stable keys should only be used for values that should participate in action
# cache keys. Do not emit always-changing timestamps as STABLE_* keys.
#
# IMPORTANT: some variables are used as metadata by BuildBuddy. Keep the existing
# names stable unless callers are migrated deliberately.

set -u

git_or_empty() {
  git "$@" 2>/dev/null || true
}

default_branch() {
  if git rev-parse --verify refs/heads/master >/dev/null 2>&1; then
    echo master
    return
  fi
  if git rev-parse --verify refs/heads/main >/dev/null 2>&1; then
    echo main
    return
  fi
  remote_head="$(git_or_empty symbolic-ref -q --short refs/remotes/origin/HEAD)"
  if [[ -n "${remote_head}" ]]; then
    echo "${remote_head}"
    return
  fi
  if git rev-parse --verify refs/remotes/origin/master >/dev/null 2>&1; then
    echo origin/master
    return
  fi
  if git rev-parse --verify refs/remotes/origin/main >/dev/null 2>&1; then
    echo origin/main
    return
  fi
}

builder="$(sed -e 's@.*"\(.*\)"@\1@' < ~/.config/enkit/identity/default.toml 2>/dev/null || true)"
if [[ -z "${builder}" ]]; then
  builder="${USER:-}"
fi
echo "STABLE_ENKIT_USER ${builder}"

git_branch="$(git_or_empty branch --show-current)"
echo "GIT_BRANCH ${git_branch}"

git_sha="$(git_or_empty rev-parse HEAD)"
if [[ -z "${git_sha}" ]]; then
  git_sha="<unknown>"
fi
echo "COMMIT_SHA ${git_sha}"

git_origin_branch=""
if git_symbolic_ref="$(git_or_empty symbolic-ref -q HEAD)"; [[ -n "${git_symbolic_ref}" ]]; then
  git_origin_branch="$(git_or_empty for-each-ref --format='%(upstream:lstrip=-2)' "${git_symbolic_ref}")"
fi
echo "STABLE_GIT_ORIGIN_BRANCH ${git_origin_branch}"

git_author=""
if [[ "${git_sha}" != "<unknown>" ]]; then
  git_author="$(git_or_empty show -s --format='%ae' "${git_sha}")"
fi
echo "STABLE_GIT_AUTHOR ${git_author}"

base_branch="$(default_branch)"
git_master_distance="0"
git_master_sha=""
git_master_author=""
git_master_diff=""
if [[ -n "${base_branch}" && "${git_sha}" != "<unknown>" ]]; then
  if [[ -n "${git_branch}" ]]; then
    git_master_distance="$(git_or_empty log --oneline "${base_branch}..${git_branch}" | wc -l | tr -d ' ')"
    git_master_sha="$(git_or_empty merge-base "${base_branch}" "${git_branch}")"
  else
    git_master_distance="$(git_or_empty log --oneline "${base_branch}..HEAD" | wc -l | tr -d ' ')"
    git_master_sha="$(git_or_empty merge-base "${base_branch}" HEAD)"
  fi
  if [[ -n "${git_master_sha}" ]]; then
    git_master_author="$(git_or_empty show -s --format='%ae' "${git_master_sha}")"
  fi
  if [[ -n "${git_origin_branch}" ]]; then
    git_master_diff_base="${base_branch}"
    if [[ "${git_master_diff_base}" != origin/* ]]; then
      git_master_diff_base="origin/${git_master_diff_base}"
    fi
    git_master_diff="$(git_or_empty --no-pager diff --name-only "${git_master_diff_base}...${git_origin_branch}" | tr '\r\n' ' ')"
  fi
fi
echo "STABLE_GIT_MASTER_DISTANCE ${git_master_distance:-0}"
echo "STABLE_GIT_MASTER_SHA ${git_master_sha}"
echo "STABLE_GIT_MASTER_AUTHOR ${git_master_author}"

git_changes="$(git_or_empty status --porcelain | paste -sd "," -)"
echo "STABLE_GIT_CHANGES ${git_changes}"
git_dirty_files="$(git_or_empty status --porcelain | sed 's/^...//' | paste -sd "," -)"
echo "STABLE_GIT_DIRTY_FILES ${git_dirty_files}"

echo "STABLE_GIT_MASTER_DIFF ${git_master_diff}"
