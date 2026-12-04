#!/usr/bin/env bash
set -Eeuo pipefail

if [[ $# -ne 3 ]]; then
  echo "usage: $0 <values.yaml> <cloudnative-pg-catalog.yaml> <cnpg-extensions-catalog.yaml>" >&2
  exit 2
fi

values=$1
official_catalog=$2
community_catalog=$3
yq=${YQ:-bin/yq-v4.44.6}

provider_extensions() {
  local source=$1
  local exclude=${2:-}
  SOURCE="$source" "$yq" -r '
    .extensionCatalog.images[]
    | select(.major == 18)
    | .extensions[]
    | select(.source == strenv(SOURCE))
    | (.extension // .name)
  ' "$values" | sort -u | awk -v exclude="$exclude" 'exclude == "" || $0 != exclude'
}

catalog_extensions() {
  "$yq" -r '
    .spec.images[]
    | select(.major == 18)
    | .extensions[].name
  ' "$1" | sort -u
}

check_coverage() {
  local label=$1
  local expected=$2
  local actual=$3
  local missing

  missing=$(comm -23 <(printf '%s\n' "$expected") <(printf '%s\n' "$actual"))
  if [[ -n "$missing" ]]; then
    printf '%s catalog is missing extensions:\n%s\n' "$label" "$missing" >&2
    exit 1
  fi

  printf '%s catalog covers %s configured extensions.\n' "$label" \
    "$(printf '%s\n' "$expected" | sed '/^$/d' | wc -l | tr -d ' ')"
}

official_expected=$(provider_extensions "cloudnative-pg/postgres-extensions-containers")
community_expected=$(
  {
    provider_extensions "solanicaio/postgresql-extensions" "timescaledb"
    provider_extensions "cnpg-extensions/postgres-extensions-containers"
  } | sort -u
)
official_actual=$(catalog_extensions "$official_catalog")
community_actual=$(catalog_extensions "$community_catalog")

check_coverage "CloudNativePG" "$official_expected" "$official_actual"
check_coverage "cnpg-extensions" "$community_expected" "$community_actual"
echo "Solanica exception retained: timescaledb (Timescale License)."
