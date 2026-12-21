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
  local major=$2
  local exclude=${3:-}
  SOURCE="$source" MAJOR="$major" "$yq" -r '
    .extensionCatalog.images[]
    | select(.major == (strenv(MAJOR) | tonumber))
    | .extensions[]
    | select(.source == strenv(SOURCE))
    | (.extension // .name)
  ' "$values" | sort -u | awk -v exclude="$exclude" 'exclude == "" || $0 != exclude'
}

catalog_extensions() {
  MAJOR="$2" "$yq" -r '
    .spec.images[]
    | select(.major == (strenv(MAJOR) | tonumber))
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

for major in 18 19; do
  official_expected=$(provider_extensions "cloudnative-pg/postgres-extensions-containers" "$major")
  community_expected=$(
    {
      provider_extensions "solanicaio/postgresql-extensions" "$major" "timescaledb"
      provider_extensions "cnpg-extensions/postgres-extensions-containers" "$major"
    } | sort -u
  )
  official_actual=$(catalog_extensions "$official_catalog" "$major")
  community_actual=$(catalog_extensions "$community_catalog" "$major")

  echo "PostgreSQL $major:"
  check_coverage "CloudNativePG" "$official_expected" "$official_actual"
  check_coverage "cnpg-extensions" "$community_expected" "$community_actual"
done
echo "Solanica exception retained: timescaledb (Timescale License)."
