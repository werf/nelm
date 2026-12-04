#!/bin/bash
set -euo pipefail

script_dir="$(cd "$( dirname "${BASH_SOURCE[0]}")" >/dev/null 2>&1 && pwd)"
project_dir="$script_dir/.."
tuf_url="https://tuf.nelm.sh"

if [[ $# -eq 0 ]]; then
  echo "Usage: $0 <version>..." >&2
  exit 1
fi

work_dir="$(mktemp -d)"
trap 'rm -rf "$work_dir"' EXIT

export GNUPGHOME="$work_dir/gnupg"
mkdir -m 700 "$GNUPGHOME"
gpg --batch --quiet --import "$project_dir/nelm.asc"

targets_file="$work_dir/targets.json"
curl -fsSL --retry 3 -o "$targets_file" "$tuf_url/targets.json"

target_field() {
  jq -r --arg target "$1" ".signed.targets[\$target].$2" "$targets_file"
}

download_target() {
  local target="$1" path="$2"

  curl -fsSL --retry 3 -o "$path" "$tuf_url/targets/$target"
  echo "$(target_field "$target" 'hashes.sha512')  $path" | sha512sum --check --quiet
}

for version in "$@"; do
  version="${version#v}"
  tag="v$version"
  assets_file="$work_dir/assets.txt"
  gh release view "$tag" --json assets --jq '.assets[] | select(.state == "uploaded") | "\(.name) \(.size)"' > "$assets_file"

  mapfile -t binary_targets < <(jq -r --arg prefix "releases/$version/" '.signed.targets | keys[] | select(startswith($prefix))' "$targets_file")
  if [[ ${#binary_targets[@]} -eq 0 ]]; then
    echo "No binaries for version $version in $tuf_url" >&2
    exit 1
  fi

  for binary_target in "${binary_targets[@]}"; do
    # releases/<version>/<os>-<arch>/bin/<file>
    platform="$(cut -d/ -f3 <<< "$binary_target")"
    file="$(basename "$binary_target")"
    signature_target="signatures/$version/$platform/bin/$file.sig"
    asset="${file%.exe}-$platform"
    if [[ $file == *.exe ]]; then
      asset+=".exe"
    fi

    binary_asset_size="$(awk -v name="$asset" '$1 == name {print $2}' "$assets_file")"
    signature_asset_size="$(awk -v name="$asset.sig" '$1 == name {print $2}' "$assets_file")"
    if [[ $binary_asset_size == "$(target_field "$binary_target" length)" && $signature_asset_size == "$(target_field "$signature_target" length)" ]]; then
      echo "Release $tag already has $asset, skipping"
      continue
    fi

    download_target "$binary_target" "$work_dir/$asset"
    download_target "$signature_target" "$work_dir/$asset.sig"
    gpg --batch --quiet --verify "$work_dir/$asset.sig" "$work_dir/$asset"

    echo "Uploading $asset and $asset.sig to release $tag"
    gh release upload "$tag" "$work_dir/$asset" "$work_dir/$asset.sig" --clobber
    rm "$work_dir/$asset" "$work_dir/$asset.sig"
  done
done
