#!/usr/bin/env bash
# Prepare the three annotated objects first. Publish their refs together, or
# none at all if any release tag already exists (including concurrent runs).
set -euo pipefail
version=${1:?missing version}
message=${2:?missing release notes file}
if ! [[ $version =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$ ]]; then
  echo 'VERSION 必须形如 vX.Y.Z 或 vX.Y.Z-rc.N' >&2
  exit 1
fi

notes=$(git stripspace < "$message")
if [[ -z "$notes" ]]; then
  echo '发版正文不能为空' >&2
  exit 1
fi
latest=$(git tag --list 'v[0-9]*' --sort=-v:refname | sed -n '1p')
if [[ -n "$latest" && $(cut -d. -f2 <<<"$version") != "$(cut -d. -f2 <<<"$latest")" && "$notes" != *"实质变更："* ]]; then
  echo '抬升 minor 号时正文必须包含「实质变更：」段落，写明升级者需要了解的变化。' >&2
  exit 1
fi

target=$(git rev-parse --verify 'HEAD^{commit}')
# Build tag objects using git tag (including the owner's signing settings).
# Keep the temporary refs in a separate bare repository. Only the object
# database is shared with the source repository, never its existing refs.
objects=$(git rev-parse --path-format=absolute --git-path objects)
config=$(git rev-parse --path-format=absolute --git-common-dir)/config
format=$(git rev-parse --show-object-format)
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
git init -q --bare --template= --object-format="$format" "$scratch"
stage() (
  unset GIT_COMMON_DIR GIT_WORK_TREE
  export GIT_OBJECT_DIRECTORY="$objects"
  git --git-dir="$scratch" -c include.path="$config" -c core.bare=true "$@"
)
updates=()
for tag in "$version" "lint/$version" "cache/redis/$version"; do
  printf '%s\n' "$notes" | stage tag -a "$tag" "$target" -F -
  object=$(stage rev-parse --verify "refs/tags/$tag^{tag}")
  updates+=("create refs/tags/$tag $object")
done
printf '%s\n' "${updates[@]}" | git update-ref --stdin
printf '已在 %s 创建三个附注标签。CHANGELOG PR 合并后执行 git push --atomic origin %s lint/%s cache/redis/%s\n' \
  "$target" "$version" "$version" "$version"
