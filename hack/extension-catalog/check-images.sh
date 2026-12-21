#!/usr/bin/env bash
set -Eeuo pipefail

values=${1:-charts/provider-cloudnative-pg/values.yaml}
yq=${YQ:-bin/yq-v4.44.6}
jobs=${IMAGE_CHECK_JOBS:-8}
records=$(mktemp)
trap 'rm -f "$records"' EXIT

"$yq" -r '
  .extensionCatalog.images[] as $major
  | $major.extensions[]
  | {"major": ($major.major | tostring), "name": .name, "reference": .image.reference, "sqlVersion": (.sqlVersion // "")}
  | to_json
  | @base64
' "$values" > "$records"

check_image() {
  local record major name reference sql_version metadata
  record=$(printf '%s' "$1" | base64 -d)
  major=$(jq -r .major <<< "$record")
  name=$(jq -r .name <<< "$record")
  reference=$(jq -r .reference <<< "$record")
  sql_version=$(jq -r .sqlVersion <<< "$record")

  if ! metadata=$(docker buildx imagetools inspect "$reference" --raw 2>/dev/null); then
    echo "$name: cannot inspect $reference" >&2
    return 1
  fi

  if ! jq -e \
      --arg major "$major" \
      --arg os "trixie" \
      --arg sql "$sql_version" '
        (.annotations["io.cloudnativepg.image.base.pgmajor"] == $major)
        and (.annotations["io.cloudnativepg.image.base.os"] == $os)
        and (
          $sql == ""
          or .annotations["io.cloudnativepg.image.sql.version"] == $sql
        )
        and ([.manifests[].platform
              | select(.os == "linux" and .architecture == "amd64")] | length > 0)
        and ([.manifests[].platform
              | select(.os == "linux" and .architecture == "arm64")] | length > 0)
      ' <<< "$metadata" >/dev/null; then
    echo "$name: invalid PG/OS/architecture/SQL metadata in $reference" >&2
    return 1
  fi
  echo "$name: ok"
}
export -f check_image

cat "$records" | xargs -r -P "$jobs" -n 1 bash -c 'check_image "$1"' _
