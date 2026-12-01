# CloudNativePG Provider

> [!WARNING]
> **Pre-alpha.** OpenEverest v2 and this provider are under active development. CRD schemas,
> chart values and defaults change frequently, including in breaking ways, and there is no
> supported upgrade path between versions yet. Not for production use.

[![Status](https://img.shields.io/badge/status-pre--alpha-orange)](https://github.com/openeverest/openeverest)
[![CI](https://github.com/openeverest/provider-cloudnative-pg/actions/workflows/build.yaml/badge.svg?branch=main)](https://github.com/openeverest/provider-cloudnative-pg/actions/workflows/build.yaml)
[![Release](https://img.shields.io/github/v/release/openeverest/provider-cloudnative-pg)](https://github.com/openeverest/provider-cloudnative-pg/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/openeverest/provider-cloudnative-pg.svg)](https://pkg.go.dev/github.com/openeverest/provider-cloudnative-pg)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue)](LICENSE)

Run **PostgreSQL** on Kubernetes through
[OpenEverest](https://github.com/openeverest/openeverest), backed by
[CloudNativePG](https://cloudnative-pg.io/).

## What this is

OpenEverest providers translate a single, technology-agnostic `Instance` custom resource into
the native custom resources of an upstream Kubernetes operator — for databases, but equally
for caches, message queues, object storage, or model-serving runtimes. This repository is the
provider for **PostgreSQL via CloudNativePG**: it owns the technology-specific knowledge —
topologies, versions, parameters, backup wiring — so that users, the API server, and the UI
stay technology-agnostic.

> [!IMPORTANT]
> **This provider is not standalone.** It requires an OpenEverest installation (core CRDs and
> controller) in the cluster. Installing this chart on its own does nothing.
> See [Install OpenEverest](https://openeverest.io/documentation/current/quick-install.html).

```mermaid
flowchart LR
    U([User / API / UI]) -->|creates| I["Instance<br/>core.openeverest.io"]
    I --> P["provider-cloudnative-pg<br/>(this repository)"]
    P -->|reconciles into| O["Cluster<br/>postgresql.cnpg.io/v1"]
    O --> W["CloudNativePG"]
    W --> R[("Pods, Services,<br/>Secrets, PVCs")]
    P -->|status, endpoints,<br/>credentials| I
```

The provider watches `Instance` resources whose `spec.providerRef.name` is
`provider-cloudnative-pg`, and reports workload health back onto `Instance.status`. It never
manages pods directly — all lifecycle work is delegated to the operator.

## Compatibility

| provider-cloudnative-pg | OpenEverest | CloudNativePG | Kubernetes |
|---|---|---|---|
| `0.2.x` | `2.0.0-dev.2` | `1.29.x` | `1.30` – `1.34` |
| `0.4.x` | `2.0.0-alpha.1` | `1.30.x` | `1.34` – `1.36` |
| `main` | `2.0.0-alpha.1` (Instance status as conditions, openeverest/openeverest#3652) | `1.30.x` | `1.34` – `1.36` |

## Capabilities

What you can do to a running instance through the `Instance` API. Upgrading the
provider itself is covered under [Installation](#installation).

| Capability | Status | Notes |
|---|---|---|
| Provisioning | ✅ | |
| Horizontal scaling | ✅ | `spec.components.engine.replicas` |
| Vertical scaling (CPU / memory) | ✅ | `spec.components.engine.resources` |
| Version upgrades | ✅ | of the deployed PostgreSQL version — change `spec.version`; see [Versions](#versions) |
| Custom configuration | ✅ | PostgreSQL GUCs via `spec.components.engine.parameters.postgresql` |
| Bootstrap (`initdb`) | ✅ | database name, owner, and credentials secret |
| Bootstrap from a VolumeSnapshot | ✅ | `bootstrap.volumeSnapshot.name`: start from a snapshot of another instance's volume; see [Start from a volume snapshot](#start-from-a-volume-snapshot) |
| Managed roles | ✅ | CloudNativePG managed roles with readiness gating in `Status()` |
| Synchronous replication | ✅ | `parameters.postgresql.synchronous`; see [Synchronous replication](#synchronous-replication) |
| Logical replication slot failover | ✅ | `parameters.replicationSlots.highAvailability.synchronizeLogicalDecoding` (PostgreSQL 17+); see [Logical replication slot failover](#logical-replication-slot-failover) |
| TLS-only connections | ✅ | `spec.parameters.tls.mode: requireTLS` rejects unencrypted client connections; see [Require TLS](#require-tls) |
| Bring your own CA | ✅ | `spec.parameters.tls`: the server certificate from a cert-manager issuer or a Secret, the replication certificate from a Secret; see [Bring your own CA](#bring-your-own-ca) |
| Client access rules (pg_hba) | ✅ | `parameters.pgHBA` declares which clients may connect to which databases as which users; see [Client access rules](#client-access-rules-pg_hba) |
| Connection pooling | ✅ | optional `proxy` component → CloudNativePG `Pooler` (PgBouncer, type `rw`); `parameters.readOnly` also creates a type `ro` Pooler; see [Connection pooling](#connection-pooling) |
| Pod scheduling | ✅ | `spec.components.engine.schedulingPolicy` (all fields), or `parameters.affinity` — not both |
| Pod priority | ✅ | `parameters.priorityClassName` → CloudNativePG `spec.priorityClassName`; the PriorityClass must exist, and changing it rolls the instance pods |
| Service exposure | ✅ | `spec.components.engine.service` (`serviceType`, `annotations`, `loadBalancerService.sourceRanges`) → CNPG `managed.services.additional` selecting `rw`; see [Service exposure](#service-exposure) |
| Monitoring | ✅ | Metrics of the PostgreSQL pods, and a monitoring user for agents that log in, published for monitoring extensions through `spec.monitoring.destinations`. See [Monitoring](#monitoring) |

### Extensions

First-class toggles under `spec.components.engine.parameters.extensions.<name>.enabled`. The
provider runs `CREATE EXTENSION` for each enabled one in the application database through a
single CNPG `Database` resource (`<instance>-extensions`). Extensions not in the `standard`
operand images are mounted as image volumes: these need PostgreSQL **18** and Kubernetes
ImageVolume (1.35+, or 1.33/1.34 + feature gate), and adding one restarts the instances.

The image-volume images come from a CloudNativePG `ClusterImageCatalog` that the chart renders
from `extensionCatalog` in its values (default: the official CloudNativePG trixie builds plus
AGE, TimescaleDB Community, pg_cron, pg_repack, pg_partman and pg_duckdb from solanicaio/postgresql-extensions). The provider copies the
catalog entry of each enabled extension (image,
paths, env) into the Cluster and passes the `sqlVersion` value to `CREATE EXTENSION`, so admins
can bump or mirror images with `helm upgrade`, or set `extensionCatalog.create=false` and point
`extensionCatalog.name` at a catalog they manage (the SQL versions go in
`sql-version.extensions.openeverest.io/<major>.<name>` annotations), without upgrading the
provider. A new image restarts the instances that use it.

PostgreSQL minor releases can break the extension ABI (18.7 did), so one extension can have
several builds per major. Give each one a `minVersion` (inclusive) and/or `maxVersion` (exclusive)
PostgreSQL release, and set `extension` on entries whose `name` differs from the extension they
provide:

```yaml
- name: pg-cron                # PostgreSQL 18.7+
  minVersion: "18.7"
  image: {reference: ghcr.io/solanicaio/pg-cron:<18.7 build>}
- name: pg-cron-pre-18-7       # older 18.x
  extension: pg-cron
  maxVersion: "18.7"
  image: {reference: ghcr.io/solanicaio/pg-cron:<older build>}
```

The provider mounts the one entry that covers the instance's version under the extension's name,
so a minor upgrade swaps the PostgreSQL and extension images in one rollout. No match, or more
than one, is a validation error. In a self-managed catalog these go in the
`extension.`, `min-version.` and `max-version.extensions.openeverest.io/<major>.<name>`
annotations.

| Extension | Toggle | Status | Enable on a running instance | Disable | Notes |
|---|---|---|---|---|---|
| pgvector | `pgvector` | ✅ | ✅ no restart | ❌ | PG 14–18, bundled in the `standard` images: no image change. See [examples/instance-pgvector.yaml](examples/instance-pgvector.yaml) |
| pgAudit | `pgaudit` | ✅ | ✅ restarts | ✅ the operator drops it | PG 14–18, bundled; sets `pgaudit.log: "ddl, role"` unless a value is set in `postgresql.parameters`, and the operator then preloads it and creates it in every database |
| pg_stat_statements | `pgStatStatements` | ✅ on by default | ✅ restarts | ✅ restarts, the operator drops it | PG 14–18, bundled; on for new instances and exported as metrics. See [Query statistics](#query-statistics) |
| TimescaleDB OSS | `timescaledb` | ✅ | ❌ creation only ¹ | ❌ | Image volume, preloaded. See [examples/instance-timescaledb.yaml](examples/instance-timescaledb.yaml) |
| TimescaleDB Community ³ | `timescaledbCommunity` | ✅ | ❌ creation only ¹ | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), preloaded; PostgreSQL **18.6 or later** (builds for 18.6 and 18.7); not together with `timescaledb`. See [examples/instance-timescaledb-community.yaml](examples/instance-timescaledb-community.yaml) |
| PostGIS | `postgis` | ✅ | ✅ restarts | ❌ | Image volume |
| pgRouting | `pgrouting` | ✅ | ✅ restarts | ❌ | Image volume; requires `postgis` |
| pg_ivm | `pgivm` | ✅ | ❌ creation only ¹ | ❌ | Image volume, preloaded |
| wal2json | `wal2json` | ✅ | ✅ restarts | ✅ restarts | Image volume; a logical decoding output plugin (no `CREATE EXTENSION`), added to `output_plugin_libraries` on PostgreSQL 18.6+ unless you set it in `postgresql.parameters` — drop the replication slots that use it before disabling |
| Apache AGE | `age` | ✅ | ❌ creation only ² | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), preloaded. Run `SET search_path = ag_catalog, "$user", public` before using it |
| pg_cron | `pgcron` | ✅ | ❌ creation only ¹ ² | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), preloaded. See [pg_cron](#pg_cron) |
| pg_repack | `pgrepack` | ✅ | ✅ restarts | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions). See [pg_repack](#pg_repack) |
| pg_partman | `pgpartman` | ✅ | ❌ creation only ¹ ² | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), background worker preloaded; PostgreSQL **18.7+**. See [pg_partman](#pg_partman) |
| pg_duckdb | `pgduckdb` | ✅ | ❌ creation only ¹ | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), preloaded; PostgreSQL **18.7+**. See [pg_duckdb](#pg_duckdb) |

Extensions that are created in the database (everything but pgAudit and wal2json) cannot be
disabled: dropping them would fail or destroy data, so the provider rejects it.

¹ Enforced by the provider: CloudNativePG advises against rolling out a new extension image and a
`shared_preload_libraries` change together, and enabling them on a running instance does exactly
that.

² Enforced by the provider: the application owner gets `USAGE` on `ag_catalog` (AGE) or `cron`
(pg_cron) through default privileges set in `postInitApplicationSQL`, which only runs at
bootstrap. Default privileges on schemas cannot be limited to one schema, so the owner also gets
`USAGE` on any other schema the `postgres` superuser creates later in the application database.
For pg_partman the same step creates the `partman` schema and limits the owner's privileges to
it.

³ TimescaleDB Community adds the features licensed under the
[Timescale License (TSL)](https://github.com/timescale/timescaledb/blob/main/tsl/LICENSE-TIMESCALE):
columnstore compression, continuous aggregates, and compression, retention and refresh policies.
The TSL is **not** open source: use it only for internal use or if you hold a license from
Timescale. It prohibits offering TimescaleDB to third parties as a database service. Enabling the
toggle is your acceptance of the TSL; the provider itself remains Apache-2.0. Timescale builds
these binaries for each PostgreSQL minor: the catalog has a build for 18.6 and one for 18.7 and
later, and the provider mounts the one that matches the instance version, so TimescaleDB
Community needs PostgreSQL 18.6 or later. The editions use different binaries, so an instance
cannot switch between them.

A new TimescaleDB Community release in the catalog updates the extension in place, but
CloudNativePG cannot run that update yet
([cloudnative-pg/cloudnative-pg#11987](https://github.com/cloudnative-pg/cloudnative-pg/issues/11987)):
TimescaleDB only accepts `ALTER EXTENSION timescaledb UPDATE` as the first statement of a
session. The instance keeps running the installed release, and its status reports `extension
"timescaledb" cannot be updated after the old version has already been loaded` until you
update it once on the primary, in the application database (`app` unless set in `bootstrap`):

```sh
primary="$(kubectl get cluster -n <namespace> <instance> -o jsonpath='{.status.currentPrimary}')"
kubectl exec -n <namespace> "$primary" -c postgres -- \
  psql -X -d app -c "ALTER EXTENSION timescaledb UPDATE"
```

Update instances created with 2.31.0 (provider 0.4.1 and earlier) this way: 2.31.0 background
jobs, including compression, retention and continuous aggregate policies, fail on PostgreSQL
18.7 and later.

#### pg_cron

The provider sets `cron.database_name` to the application database, where it creates the
extension, and `cron.use_background_workers: "on"`: otherwise pg_cron opens libpq connections to
`localhost`, which the CloudNativePG `pg_hba` rules reject without a password. Setting
`cron.database_name` to another database is rejected. The application owner schedules jobs, which
run as the user who scheduled them:

```sql
SELECT cron.schedule('nightly-vacuum', '0 3 * * *', 'VACUUM ANALYZE');
SELECT * FROM cron.job_run_details ORDER BY start_time DESC LIMIT 10;
SELECT cron.unschedule('nightly-vacuum');
```

Schedules use GMT unless `cron.timezone` is set. Jobs run only on the primary. Their definitions
are rows in the database, not part of the Instance spec, so they are replicated, kept in backups,
and resume on the new primary after a switchover or failover. Each running job uses a background
worker, shared with parallel queries and logical replication through `max_worker_processes`
(default 8). Raise it in `postgresql.parameters` if many jobs run at once.

#### pg_partman

pg_partman creates and drops the partitions of natively partitioned tables. The provider creates
the extension in the `partman` schema of the application database and gives the application
owner what pg_partman needs from a non-superuser: `ALL` on that schema, where it keeps a template
table for each partition set, and on its configuration tables. The owner partitions its tables:

```sql
CREATE TABLE events (id bigint NOT NULL, created_at timestamptz NOT NULL DEFAULT now())
  PARTITION BY RANGE (created_at);
SELECT partman.create_parent(
  p_parent_table := 'public.events',
  p_control := 'created_at',
  p_interval := '1 day'
);
SELECT * FROM partman.show_partitions('public.events');
```

The provider preloads the pg_partman background worker and sets `pg_partman_bgw.dbname` to the
application database and `pg_partman_bgw.role` to its owner, so maintenance (premaking
partitions, applying retention) runs there as the owner every `pg_partman_bgw.interval` seconds
(default `3600`; change it in `postgresql.parameters`). Setting `pg_partman_bgw.dbname` to another
database is rejected. The worker can only maintain tables its role owns: to partition tables of
other roles, grant those roles to the owner, or set `pg_partman_bgw.role` to a role that is a
member of them and has the same privileges on the `partman` schema. The worker runs only on the
primary. The partition configuration is rows in the database, so it is replicated, kept in
backups, and maintenance resumes on the new primary after a switchover or failover.

The image is built for PostgreSQL 18.7 and later; on an older release the toggle is a validation
error. The Python scripts of the upstream package are not included.

On PostgreSQL 18.7 every worker run logs `ERROR: cannot drop portal "<unnamed portal 1>" while it
is being set up`, followed by `background worker "pg_partman background worker" exited with exit
code 1`. Maintenance is committed before the error, so it still takes effect. pg_partman 5.5.0
drops a portal it never started, which PostgreSQL 18.7 rejects.

#### pg_duckdb

pg_duckdb embeds the [DuckDB](https://duckdb.org) analytical engine: it runs queries over
PostgreSQL tables in DuckDB's columnar, vectorized executor, and reads Parquet, CSV and JSON
files over HTTP(S) and from S3-compatible storage. Only superusers and members of
`duckdb.postgres_role` can run queries in DuckDB; the provider sets it to the application owner
unless it is set in `postgresql.parameters` (it only changes on restart). The owner runs
analytical queries:

```sql
SET duckdb.force_execution = true;  -- run queries on PostgreSQL tables in DuckDB
SELECT date_trunc('day', created_at), count(*) FROM events GROUP BY 1;
-- Columnar DuckDB tables are temporary
CREATE TEMP TABLE scratch (id int, v text) USING duckdb;
SELECT * FROM duckdb.query('SELECT version()');
```

Reading files from object storage needs credentials, created with
`duckdb.create_simple_secret()`; see the
[pg_duckdb documentation](https://github.com/duckdb/pg_duckdb/tree/main/docs). Local files need
`pg_read_server_files` (`pg_write_server_files` to write).

DuckDB uses up to `duckdb.max_memory` (default `4096` MB) **per connection** in the instance
pods; set it in `postgresql.parameters` well below the memory limit, or the pod can be killed
when out of memory. DuckDB stores its extensions and spill files under `pg_duckdb/` in the data
directory. `httpfs`, `json`, `icu` and `parquet` are built in; other DuckDB extensions are
downloaded from `extensions.duckdb.org` when a query needs them (set
`duckdb.autoinstall_known_extensions: "off"` to prevent that).

The image is built for PostgreSQL 18.7 and later; on an older release the toggle is a validation
error.

#### pg_repack

pg_repack rebuilds bloated tables and indexes online, holding an exclusive lock only briefly. The
provider creates the extension in the application database. Run the client as the `postgres`
superuser in the primary's pod, where the image is mounted (tables need a primary key or a unique
index on `NOT NULL` columns):

```sh
PRIMARY=$(kubectl get cluster <instance> -o jsonpath='{.status.currentPrimary}')
kubectl exec -it "$PRIMARY" -c postgres -- \
  /extensions/pg-repack/bin/pg_repack --dbname=app --table=public.my_table
```

Stateful workloads additionally report:

| Capability | Status | Notes |
|---|---|---|
| Persistent storage | ✅ | `spec.components.engine.storage` |
| Storage expansion | ✅ | when the StorageClass allows volume expansion (`resizeInUseVolumes`) |
| Separate WAL volume | ✅ | `spec.components.engine.parameters.walStorage` maps directly to CNPG `spec.walStorage` |
| Backups (on demand) | ✅ | operator-native via the Barman Cloud Plugin; one backup storage per Instance (CNPG supports a single WAL archive) |
| Backup storages | ✅ | the `s3` BackupStorageClass (AWS, MinIO, Ceph and other S3-compatible stores; not GCS); custom CA through `spec.tls.ca`, `insecureSkipVerify` is not supported by Barman |
| Restore | ✅ | from a succeeded Backup via Barman |
| Scheduled backups | ✅ | `spec.backup.storages[].schedules` → CNPG `ScheduledBackup`; mirrored as OpenEverest `Backup` CRs |
| Schedule retention | ✅ | time-based recovery windows are delegated to CNPG/Barman via ObjectStore retentionPolicy; count-based retention is rejected |
| Backup deletion | ✅ | `deletionPolicy: Delete` removes the Barman base backup; `Retain` removes only the CNPG Backup resource |
| PITR | ✅ | restore to a point in time via `spec.dataSource` |

### Backup storages

The provider ships the `cnpg-barman-plugin` BackupClass, which writes to
BackupStorages of the `s3` BackupStorageClass:

```yaml
apiVersion: backup.openeverest.io/v1alpha1
kind: BackupStorage
metadata:
  name: s3
spec:
  backupStorageClassRef:
    name: s3
  location:
    objectStore:
      bucket: backups
  parameters:
    region: us-east-1
    endpointURL: https://minio.example.com
    implementation: minio
  authentication:
    mode: AccessKey
    credentialsSecretRef:
      name: s3-credentials # AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY
  tls:
    ca:
      secretKeyRef:
        name: s3-ca
        key: ca.crt
```

Barman cannot skip certificate verification, so a storage with
`tls.insecureSkipVerify: true` is incompatible with the class; trust a private
CA through `tls.ca` instead. GCS is not supported through the S3 class.
Restores read the source backup through a dedicated
`<instance>-restore-source-<hash>` ObjectStore.

### Backup retention and deletion

CNPG retention uses the Barman Cloud Plugin's native recovery window:

```yaml
retention:
  type: time
  duration: 30d
```

All schedules targeting the same storage, including disabled schedules, must
specify the same duration or all omit retention (keep all). The window applies
to that cluster's entire Barman archive, including on-demand backups and WAL,
not independently to each schedule. Barman preserves the base backup needed to
recover from the beginning of the window. Count retention is not supported.
Each Instance gets its own ObjectStore per backup storage
(`<instance>-<storage>-<hash>`), writing under the Instance's own path in the
bucket (`<prefix>/backups/<namespace>/<instance>/<uid>/<storage>/`), so
Instances sharing a backup storage keep independent retention.
The OpenEverest dev.4 schedule form edits only count retention ("retention
copies"), which this provider rejects. Leave copies at 0 and set time retention
through the API or CLI.
`deletionPolicy: Retain` skips explicit data deletion; it does not exempt a
backup from Barman's archive-wide retention policy.
If CNPG removes a backup resource during native catalog cleanup, its Everest
record is reported as failed/unavailable rather than starting a replacement backup.

`deletionPolicy: Delete` runs a one-off `barman-cloud-backup-delete` Job
(`delete-backup-<name>`) for the backup's Barman ID. The Job meets the
restricted Pod Security Standard. Backups that never received a Barman ID
(not started, or failed early) have no data to delete. If the Job fails, inspect
its logs and delete the Job to retry. Data deletion runs only while the source
Instance exists; delete Backups before deleting their Instance.

The backup integration and e2e suites check native policy configuration and
per-backup deletion in the object store, not the passage of a multi-day
recovery window.

### Separate WAL volume

Configure WAL independently of the data volume:

In the UI, the Resources section exposes a **Separate WAL storage** toggle
(OpenEverest dev.4 or later). It is off by default for new instances, keeping the
single-volume layout. Enabling it reveals a required **WAL disk size** and an
optional **WAL storage class** (selectable when WAL storage is first added, then
fixed). Existing WAL settings turn the toggle on
automatically. Dev.4 cannot lock the switch in edit mode, so validation blocks
saving with the toggle off once separate WAL storage is configured.

```yaml
spec:
  components:
    engine:
      storage:
        size: 20Gi
      parameters:
        walStorage:
          size: 5Gi
          storageClass: fast-storage
          resizeInUseVolumes: true
```

`walStorage` uses CNPG's native storage configuration, including optional
`pvcTemplate`. Omit it to keep WAL on the data volume. Each PostgreSQL instance
gets its own WAL PVC. Set a `size` of at least `1Gi` (or a `pvcTemplate` storage request,
as CNPG allows); omit `storageClass` to use the default StorageClass. The
data-volume storage class is not inherited.

CNPG manages provisioning, migration when adding a WAL volume, and expansion.
Once configured, WAL storage cannot be removed, shrunk or moved to another
`storageClass`; the provider rejects these updates at admission. Expansion requires a StorageClass/CSI driver that
supports it (`allowVolumeExpansion: true`). Adding a volume to an existing
cluster can restart instances; follow CNPG's storage lifecycle guidance.
This setting provisions storage, not a WAL disk-usage alert or monitoring policy.

## Installation

The provider chart is published as an OCI artifact:

```bash
helm install provider-cloudnative-pg \
  oci://ghcr.io/openeverest/charts/provider-cloudnative-pg \
  --version 0.4.0 \
  --namespace everest-system
```

- The CloudNativePG operator and the Barman Cloud Plugin (and their CRDs) are bundled as chart
  dependencies and are installed automatically (`cloudnative-pg.enabled` and
  `plugin-barman-cloud.enabled` both default to `true`). Set either to `false` to use an
  externally managed install instead.
- The chart registers an admission webhook, so an invalid `Instance` is rejected when it is
  written, by `kubectl`, GitOps or the API, with every error and its field path; see
  [Validation](#validation). Its serving certificate is generated by the chart and kept across
  upgrades; set `admission.certManager.enabled=true` to have cert-manager issue it, or supply
  one through `admission.certs`.
- The chart installs a `ClusterInstancePreset` per topology, the starting points the UI offers
  when you create an Instance in any namespace: `postgresql-replicaset` (3 nodes with 1 CPU,
  4Gi and 25Gi each, TLS required). Change or disable it, or add your own, under `presets` in
  the chart values; `provider.shortName` prefixes their names. Presets pin the provider's
  default [version](#versions) bundle, which a provider upgrade moves with the catalog, and
  reference no namespaced objects.

> [!IMPORTANT]
> Backups need the Barman Cloud Plugin. The plugin subchart is **enabled by default** and its
> admission webhooks require [cert-manager](https://cert-manager.io) in the cluster before
> installing this chart. Without the plugin (or its `ObjectStore` CRD), Instances report
> `BackupConfigured=False` with reason `BarmanPluginMissing`, and new Backups fail with that
> message instead of an opaque operator error.

Upgrade and uninstall:

```bash
helm upgrade provider-cloudnative-pg \
  oci://ghcr.io/openeverest/charts/provider-cloudnative-pg --version 0.4.0
helm uninstall provider-cloudnative-pg --namespace everest-system
```

Uninstalling the chart does **not** delete running `Instance` resources or their data.

### Operator high availability

CloudNativePG performs PostgreSQL failover from the operator, so a primary that fails while
no operator is running stays down until one returns. It also serves the admission webhooks
for `Cluster` changes. The chart therefore runs the bundled operator highly available by
default:

- `cloudnative-pg.replicaCount: 2`. The replicas use leader election; when the leader
  disappears, the standby takes over once the lease expires (15 seconds by default, sooner
  if the leader shuts down gracefully) and then carries out any pending failover. Every
  replica serves the webhooks.
- Preferred pod anti-affinity across nodes and a preferred spread across zones
  (`cloudnative-pg.affinity`, `cloudnative-pg.topologySpreadConstraints`). Neither is
  required, so single-node clusters still schedule both replicas.
- A PodDisruptionBudget with `minAvailable: 1`, so node drains keep one operator running
  (`cnpgOperatorPodDisruptionBudget`; rendered only when `replicaCount` is above 1).

Set `cloudnative-pg.replicaCount=1` to go back to a single operator, for example on
development clusters. When you manage the operator yourself (`cloudnative-pg.enabled=false`),
apply the same settings there.

## Usage

Verify that the provider registered itself:

```bash
kubectl get providers.core.openeverest.io provider-cloudnative-pg
```

Create an instance:

```yaml
apiVersion: core.openeverest.io/v1alpha1
kind: Instance
metadata:
  name: my-instance
spec:
  providerRef:
    name: provider-cloudnative-pg
  version: "18.7"
  components:
    engine:
      type: postgresql
      replicas: 3
      resources:
        requests:
          cpu: "1"
          memory: 1Gi
        limits:
          cpu: "1"
          memory: 1Gi
      storage:
        size: 5Gi
```

Component names are defined by this provider — see [definition/provider.yaml](definition/provider.yaml).
`spec.version` and `spec.topology` are optional; the provider defaults apply.
CPU and memory requests and limits are required, CPU at most millicore precision, and a request
above its limit is rejected. The engine needs at least `100m` CPU, `256Mi` memory and `1Gi` of
storage (data and WAL volumes), and the Instance name must be a DNS-1035 label of at most 50
characters, the CloudNativePG `Cluster` limit. The UI takes CPU in cores, fractions included (`0.5`), PostgreSQL
memory and the disks in Gi, and PgBouncer memory in Mi, and writes them as quantity strings; a
value it did not change keeps its stored form (for example `3584Mi`).
More examples live in [examples/](examples/), including
[TimescaleDB](examples/instance-timescaledb.yaml),
[pgvector](examples/instance-pgvector.yaml),
[backups and schedules](examples/instance-backup.yaml),
[on-demand backup](examples/backup-ondemand.yaml),
[restore](examples/instance-restore.yaml),
[PITR](examples/instance-pitr.yaml),
[pooler](examples/instance-pooler.yaml),
[service exposure](examples/instance-services.yaml), and
[bring your own CA](examples/instance-tls.yaml).

### Connection details

Watch it come up and read the connection details. They are published as soon
as clients can connect, and kept current while a change rolls out; see
[Instance status](#instance-status).

```bash
kubectl get instance my-instance -w
kubectl get instance my-instance -o jsonpath='{.status.connectionSecretRef.name}'
```

The credentials (`host`, `port`, `username`, `password`, `uri`, `sslmode`,
`host-r`, `host-ro`, `ca.crt`, and when exposed `host-lb` / `nodePort`) live in the
connection Secret named by `.status.connectionSecretRef.name`.

- `host` is `<cluster>-rw.<namespace>.svc`, the read-write Service. With
  [`engine.service.serviceType: LoadBalancer`](#service-exposure), it becomes
  the load balancer address once assigned (TLS name checks against that
  address need care; see [Service exposure](#service-exposure)). With the
  [`proxy` component](#connection-pooling) set, `host`, `port`, and `uri` point
  at the rw pooler Service instead, and `host-r` stays on the PostgreSQL
  Service. `engine.service` LoadBalancer / NodePort cannot be combined with a
  proxy.
- `host-r` is `<cluster>-r.<namespace>.svc`. That Service targets every ready
  instance, including the primary. It is omitted when the read Service is
  disabled.
- `host-ro` is `<cluster>-ro.<namespace>.svc`. That Service targets ready
  replicas and excludes the primary, so it is published only when the
  read-only Service is enabled and `replicas` is at least 2. With
  [`proxy.parameters.readOnly`](#connection-pooling), it points at the ro
  pooler Service instead.
- `host-lb` is `<cluster>-rw-lb.<namespace>.svc`, the managed exposure Service,
  when `engine.service` is LoadBalancer or NodePort.
- `nodePort` is the allocated NodePort on that managed Service when
  `serviceType` is NodePort. External clients use `<any-node-IP>:<nodePort>`;
  `host` and `port` stay on the in-cluster read-write Service.
- `port` is the `port` key of the credential Secret. CloudNativePG writes
  `5432` there. A user-supplied basic-auth Secret may omit it, and then the
  port is `5432`. The PostgreSQL Service port is not configurable. With the
  pooler enabled, `port` is 5432 because PgBouncer's `listen_port` is fixed.
- `sslmode` is `require`, and `uri` includes it. CloudNativePG always serves
  TLS, so this works whatever [`tls.mode`](#require-tls) is.
  libpq's default `prefer` is not published.
- `ca.crt` is the CA certificate clients verify the server certificate with:
  CloudNativePG's own CA, or the CA of the
  [server certificate](#bring-your-own-ca) the instance sets. Save it to a
  file and connect with `sslmode=verify-full sslrootcert=<file>` to
  authenticate the server:

  ```bash
  kubectl get secret <connection-secret> -o jsonpath='{.data.ca\.crt}' | base64 -d > ca.crt
  psql "host=<cluster>-rw.<namespace>.svc user=app dbname=app sslmode=verify-full sslrootcert=ca.crt"
  ```

`node-postgres` (`pg-connection-string` 2.7 and later) treats `sslmode=prefer`,
`require`, and `verify-ca` as `verify-full` (`ssl: true`). That check fails
unless the client is given the CA certificate. Use `ca.crt` of the connection
details as `sslrootcert` with `sslmode=verify-full` to authenticate the server.
`pg-connection-string` also accepts `sslmode=no-verify`, which encrypts
without checking the certificate. That value is not a libpq `sslmode`.

### Service exposure

`spec.components.engine.service` exposes the PostgreSQL primary through
CloudNativePG [managed services](https://cloudnative-pg.io/documentation/current/service_management/):

| Field | Maps to |
|---|---|
| `serviceType: ClusterIP` (default) | No extra Service; use the built-in `<instance>-rw` |
| `serviceType: LoadBalancer` | Managed Service `<instance>-rw-lb`; connection `host` becomes the LB address; also publishes `host-lb` |
| `serviceType: NodePort` | Same managed Service; connection keeps in-cluster `host`/`port` and publishes `host-lb` + `nodePort` |
| `annotations` | Service template annotations (cloud LB settings) |
| `loadBalancerService.sourceRanges` | `spec.loadBalancerSourceRanges` (LoadBalancer only) |

Do not combine this with `parameters.managed.services.additional` or a
[`proxy`](#connection-pooling); admission rejects both. `parameters.managed.services.disabledDefaultServices`
still works alongside `engine.service`. See
[examples/instance-services.yaml](examples/instance-services.yaml).

**Security.** CloudNativePG's default `pg_hba` admits password auth from any
address. Prefer `loadBalancerService.sourceRanges` (CIDRs or bare IPs) so the
cloud load balancer only accepts your clients, and tighten `pgHBA` if you need
finer rules. Without `sourceRanges`, a public LoadBalancer reaches Postgres for
anyone who has credentials; admission warns when they are omitted.

**TLS.** The connection Secret publishes `sslmode=require` and, for
LoadBalancer, sets `host` to the external address. CloudNativePG's server
certificate SANs cover the in-cluster Service DNS names (including
`<instance>-rw-lb.<namespace>.svc`), not the cloud LB hostname or IP. libpq
`require` encrypts without checking the name; clients that treat `require` as
`verify-full` (for example `pg-connection-string`) need
`certificates.serverAltDNSNames` for that external name, or
`sslmode=no-verify` / an in-cluster tunnel. See [Connection details](#connection-details).

**Proxy.** `engine.service` LoadBalancer / NodePort is rejected together with a
[`proxy` component](#connection-pooling): CloudNativePG's managed Service
selects the PostgreSQL primary (`rw`), so external clients would bypass
PgBouncer. Pooled external access will use `proxy.service` on the Pooler
Service later. Without a proxy, prefer `loadBalancerService.sourceRanges`;
admission warns when LoadBalancer has none.

### Instance status

`status.phase` is `Pending`, `Provisioned` or `Terminating`; the conditions
carry the rest. The provider doesn't choose a phase. It reports what it reads
from the CloudNativePG `Cluster` and the objects around it, and
provider-runtime turns that into the Instance's conditions, the same way for
every provider.

```bash
kubectl get instance my-instance   # the AVAILABLE and STATUS columns
kubectl wait --for=condition=Ready instance/my-instance --timeout=10m
```

| Fact | How the provider determines it |
|---|---|
| **Converged** (becomes `Ready`) | CloudNativePG reports the cluster healthy, runs the image and the number of instances the `Cluster` asks for, and resizes no volume; the managed roles are reconciled, the extensions are created, every Pooler is active with all its PgBouncer pods ready, and the credentials Secret exists. The `Cluster` is read past the cache, so a status older than the change just applied isn't compared with the previous spec. Until then, the message says what is waited for, in CloudNativePG's words where it has any. |
| **Available** | CloudNativePG names a primary, isn't changing it, and reports its pod ready; with a [`proxy`](#connection-pooling), a PgBouncer pod of the rw Pooler is ready too. It stays `True` while replicas restart. `False` with `NoPrimary`, `SwitchingPrimary`, `PrimaryNotReady`, `NoPgBouncerReady` or `Hibernated`; `Unknown` (`InstancesNotReported`) when CloudNativePG left the instance states out, never guessed from pod counts. |
| **Problems** | A CloudNativePG phase that stops reconciliation: `Unrecoverable`, `ConfigurationRejected` (an invalid `Cluster` definition), `ImageCatalogInvalid`, `PluginFailed`, `ClusterObjectsNotCreated`, otherwise `EngineError`. Also `ManagedRoleFailed`, `PoolerFailed`, and `HibernatedOutsideOpenEverest` when the `cnpg.io/hibernation` annotation is set on the `Cluster`. |
| **Terminal problem** | `Unrecoverable` only: the Instance reads as stalled at once. Every other problem is expected to clear, and stalls the Instance only once it has lasted 10 minutes. |
| **Operations** | `Upgrading` while a new engine image rolls out (`RollingOutImage`, or `UpgradingMajorVersion`); `StorageResizing` while CloudNativePG reports volumes being resized. A new Instance being seeded from `spec.dataSource` is reported as `Restoring` by the runtime. |
| **Connection details** | Published as soon as clients can connect, not only once the cluster has converged. |
| **Desired pods** per component | What the Instance asks for: `engine` is `replicas`; `proxy` is its `replicas`, twice that with `readOnly`. Read from the Instance, not from the CloudNativePG objects, which may still describe the previous spec. |

Limits of what the provider can know:

- **CloudNativePG doesn't say which generation of the `Cluster` its status is
  about.** The provider checks the status against the image and the number of
  instances asked for. Right after any other change (resources, PostgreSQL
  parameters), the Instance can read as `Ready` until CloudNativePG reacts.
  For the same reason no CloudNativePG failure is
  terminal except `Unrecoverable`: the failure still showing may be the one a
  fix just applied is about to clear.
- **Availability is as old as CloudNativePG's last pass over the cluster.** A
  primary that went away since then still reads as available until
  CloudNativePG looks again.
- **`Upgrading` for a minor version is best effort.** CloudNativePG records the
  new image as the cluster's before it restarts the first instance, so the
  rollout is recognised from the reason it gives for a restart
  ("is using a different image"). A reworded reason reads as a plain change
  being applied.
- **A hibernated `Cluster` is a problem, not a suspended Instance.** An
  Instance can't ask to be suspended yet, so hibernation was set by someone
  else, and only they can lift it. It isn't terminal: tools hibernate a
  cluster for a short while, for example to swap its volumes.

### Monitoring

Monitoring is an OpenEverest extension. Every PostgreSQL pod serves the CloudNativePG metrics
exporter on port `metrics` (9187, `/metrics`), over HTTPS when
`spec.components.engine.parameters.monitoring.tls.enabled` is set. Once CloudNativePG has
initialized the cluster, the provider publishes that endpoint in
`Instance.status.monitoring.sources.metrics`, and a monitoring extension creates the scrape
objects from it. To send an Instance's metrics somewhere:

1. Install a monitoring extension, such as
   [monitoring-prometheus](https://github.com/openeverest/monitoring-prometheus), which
   installs its `MonitoringClass`.
2. Create a `MonitoringDestination` of that class (in the UI: **Settings → Monitoring**).
3. List it on the Instance (in the UI: the wizard's monitoring step, or **Edit monitoring** on
   the overview):

```yaml
spec:
  monitoring:
    destinations:
      - name: metrics
        destinationRef:
          name: prometheus
```

The exporter always runs, so adding or removing a destination restarts nothing. The endpoint
stays published without a destination, so a scraper OpenEverest doesn't configure (your own
`PodMonitor`, a Datadog agent, Grafana Alloy) can read its pod selector, port, path, scheme and
TLS settings from the Instance status. PgBouncer's metrics endpoint is not published yet.

#### Monitoring user

Some monitoring extensions run agents that log in to PostgreSQL instead of scraping metrics,
such as [monitoring-releem](https://github.com/openeverest/monitoring-releem). While a
destination of such a class (one that requires `connection`) is listed on the Instance:

- The provider creates the `openeverest_monitor` role as a CloudNativePG managed role. It can
  log in, is a member of `pg_monitor` and `pg_read_all_data` (query analysis agents EXPLAIN
  application queries), and is limited to 30 connections per server.
- Its password is generated into `<instance>-monitoring-monitor`, a `kubernetes.io/basic-auth`
  Secret owned by the Instance. Editing the `password` key rotates it in PostgreSQL.
- Once CloudNativePG has created the role, the Secret is published under the `monitor` profile
  of `Instance.status.monitoring.sources.credentials`, with a connection endpoint for the
  PostgreSQL pods (container `postgres`, port `postgresql`, TLS required when `tls.mode` is
  `requireTLS`).

When no listed destination needs it any more, the role is dropped and the Secret deleted. A
restored Instance drops the role it inherits from its source, unless a destination needs it,
in which case it gets a new password. `openeverest_monitor` is reserved: `managed.roles` cannot
declare it. `pg_hba_file_rules` stays superuser-only, since CloudNativePG manages `pg_hba`.

> [!IMPORTANT]
> **Upgrading from 0.3.x.** The provider no longer creates a `PodMonitor` for
> `spec.topology.parameters.monitoring.prometheus`, and deletes the one earlier releases created
> (`<instance>-metrics`). The parameter is still accepted, with a deprecation warning, so
> existing Instances keep working. CloudNativePG's deprecated
> `spec.components.engine.parameters.monitoring.enablePodMonitor` is ignored too: its
> `PodMonitor` would scrape every pod a second time. To keep collecting metrics, list a
> destination in `spec.monitoring.destinations`.

### Query statistics

New instances run [`pg_stat_statements`](https://www.postgresql.org/docs/current/pgstatstatements.html):
the provider sets `pg_stat_statements.track: top`, and the operator then preloads the extension
and creates it in every database. Query it in SQL, for example the statements that took the
most time:

```sql
SELECT queryid, calls, round(total_exec_time) AS total_ms, round(mean_exec_time, 2) AS mean_ms, query
FROM pg_stat_statements ORDER BY total_exec_time DESC LIMIT 10;
```

The provider also adds exporter queries (ConfigMap `<instance>-pg-stat-statements`, through
`monitoring.customQueriesConfigMap`), so the statistics are scraped with the other metrics:

| Metric | Labels | Content |
|---|---|---|
| `cnpg_pg_stat_statements_top_{calls,exec_seconds,rows,shared_blks_hit,shared_blks_read,temp_blks_written}` | `datname`, `username`, `queryid` | the 20 statements with the most execution time on each instance |
| `cnpg_pg_stat_statements_database_{statements,calls,exec_seconds,rows}` | `datname` | totals per database |
| `cnpg_pg_stat_statements_info_{dealloc,stats_reset_time}` | | statements evicted for lack of room, and the last reset |

Statement metrics carry the `queryid`, never the query text; look a statement up with
`SELECT query FROM pg_stat_statements WHERE queryid = <queryid>`. Each instance (primary and
replicas) tracks the statements it runs.

The overhead is small for most workloads. The extension keeps up to `pg_stat_statements.max`
statements (default 5000) in shared memory; when `cnpg_pg_stat_statements_info_dealloc` grows,
less frequent statements are being evicted, and raising the limit keeps them at the cost of more
shared memory. `pg_stat_statements.track: all` also tracks statements inside functions.
Set these in `spec.components.engine.parameters.postgresql.parameters`; changing
`pg_stat_statements.max` restarts the instances.

Instances created before the provider enabled it by default keep running without it, so an
upgrade does not restart them, unless they set `pg_stat_statements.*` parameters. To turn it on
for one of them, or off for any instance, set `extensions.pgStatStatements.enabled` (both restart
the instances). While it is set to `false`, the provider rejects `pg_stat_statements.*`
parameters, which would turn it back on.

The UI writes the toggle explicitly when it creates an instance. When editing an instance whose
spec doesn't set it, the UI shows it off, as it is on instances created before the default, and
saving the Extensions section writes `false`. For an instance created from Git or `kubectl`
without the toggle (which runs the extension), set `enabled: true` in its spec before editing
that section in the UI.

```yaml
spec:
  components:
    engine:
      parameters:
        extensions:
          pgStatStatements:
            enabled: false
```

## Topologies

| Topology | Default | Description |
|---|---|---|
| `replicaSet` | ✅ | A CloudNativePG primary + standby cluster built from the `engine` component (default 3 instances) |

The `proxy` component is optional. Monitoring is configured on the Instance
(`spec.monitoring.destinations`), not as a component; see [Monitoring](#monitoring).

### Connection pooling

The `proxy` component (type `pgbouncer`) creates a CloudNativePG `Pooler`
named `<instance>-pooler`. The operator refuses a Pooler whose name matches a
Cluster, so the name carries that suffix. The Pooler's Service uses the same
name and listens on port 5432 (`listen_port` is fixed by the operator).

That Pooler is type `rw`: PgBouncer forwards to the primary Service
(`<instance>-rw`). Set `parameters.readOnly: true` to also create
`<instance>-pooler-ro` of type `ro`, which forwards to the replicas
(`<instance>-ro`). Read-only pooling needs at least two engine replicas; the
provider rejects it otherwise. `poolMode` is `session` or `transaction` (the
operator default is `session`; it has no statement mode) and applies to both
Poolers. The component's `replicas` is each Pooler's `spec.instances`
(default 1). `resources` are set on the `pgbouncer` container of each.
The operator selects the PgBouncer image. Auth stays on the operator's
automated integration, which creates the `cnpg_pooler_pgbouncer` role, so
clients keep using the application username and password.

While the component is set, `host` and `uri` in the connection Secret are the
rw pooler (`<instance>-pooler.<namespace>.svc`). With `readOnly`, `host-ro` is
the ro pooler (`<instance>-pooler-ro.<namespace>.svc`). Removing the component
deletes both Poolers and points `host` back at `<instance>-rw` (and `host-ro`
back at `<instance>-ro` when it is published).

The Instance is `Ready` only once every configured Pooler is active and its
Deployment has `replicas` ready PgBouncer pods. Adding the component to a
running instance makes it not `Ready` until then. It stays `Available` while a
PgBouncer pod of the rw Pooler is ready, and `host-ro` moves to the ro Pooler
once one of its pods is.

```yaml
spec:
  components:
    proxy:
      type: pgbouncer
      replicas: 2
      resources:
        requests:
          cpu: 100m
          memory: 128Mi
        limits:
          cpu: 100m
          memory: 128Mi
      parameters:
        poolMode: transaction
        readOnly: true
```

PgBouncer presents the cluster's server certificate. `sslmode=require` works.
`verify-full` needs a certificate issued for the pooler Services: one from
[`tls.issuer`](#with-a-cert-manager-issuer) is, CloudNativePG's own is not. See
[Connection details](#connection-details). With [`tls.mode: requireTLS`](#require-tls)
each Pooler also refuses unencrypted clients (`client_tls_sslmode=require`).

## Versions

| Version bundle | Default | postgresql |
|---|---|---|
| `18.7` | ✅ | `18.7` (`ghcr.io/cloudnative-pg/postgresql:18.7-standard-trixie`) |
| `18.6` | | `18.6` |
| `18.4` | | `18.4` |
| `17.10` | | `17.10` |
| `16.14` | | `16.14` |
| `15.18` | | `15.18` |
| `14.23` | | `14.23` |

Source of truth: [definition/versions.yaml](definition/versions.yaml).

Images follow CloudNativePG recommended practice (official CNPG operands, `standard` image type
on Debian `trixie`). The operator must already support the target version — upgrade the
provider chart first.

## Configuration

- **Chart values:** [charts/provider-cloudnative-pg/values.yaml](charts/provider-cloudnative-pg/values.yaml)
- **Instance parameters:** every value you can set, with its type, constraints and description,
  is in the [parameter reference](docs/reference.md). It is generated by `make generate` from the
  doc comments of the types under [definition/](definition/), which also make the per-component
  and per-topology `parameters` schemas published on the `Provider` resource
  (`kubectl get provider provider-cloudnative-pg -o yaml`). The provider rejects an
  Instance that does not match them (see [Validation](#validation)), and the UI checks the form
  against them as you type. Generation fails if a field has no doc comment.

### Validation

The provider validates an `Instance` when it is written, through its admission webhook, and again
before every reconcile:

```console
$ kubectl apply -f instance.yaml
The Instance "orders" is invalid: spec.components[engine].parameters.postgresql.synchronous: Invalid value: postgresql.synchronous.number (2) must be lower than the number of replicas (2) plus listed standby names
```

- **Checked at admission:** the published parameter schemas, the version catalog and the
  provider's rules (the name, resources and their minimums, synchronous replication, extensions
  and the PostgreSQL version they need, scheduling, proxy, backup schedules and retention, the
  data source). Every problem is reported at once, each at its field. The deprecated
  monitoring parameters are accepted with a warning; see [Monitoring](#monitoring).
  Rules about changes are checked against the stored `Instance`: an extension created in the
  database cannot be turned off, creation-only extensions cannot be turned on later, the data
  and WAL volumes cannot shrink or change `storageClass`, WAL storage cannot be removed, and
  PostgreSQL cannot go back to an older major, or upgrade to a major below 16.
- **Destructive changes** (losing data or impossible to undo) start their detail with
  `destructive change:`, so tooling can tell them from invalid values. Rejected ones are
  `Forbidden` errors (shrinking a volume, removing WAL storage, turning off an extension created
  in the database); admitted ones are warnings (a PostgreSQL major upgrade, turning backups off):
  `Warning: spec.version: destructive change: upgrading PostgreSQL from major 17 to 18 cannot be undone: ...`.
- **Minimums on existing Instances:** an `Instance` the provider already reconciled keeps syncing
  below the minimums, with a warning Event, and stays editable: like every error the stored
  `Instance` already has, a minimum it already misses does not block an update.
- **Warnings:** changes that restart the instances, such as turning on an image-volume or
  preloaded extension or changing `priorityClassName`, are admitted with a warning, which
  `kubectl` prints:
  `Warning: spec.components[engine].parameters.extensions.pgaudit.enabled: Enabling pgaudit restarts the instances`.
- **In a pull request:** run `kubectl apply --dry-run=server -f <instance>.yaml` (or
  `everestctl instance create|update --dry-run=server`) in CI to get the same errors and warnings
  without changing anything.
- **Objects the `Instance` relies on** (the extension images in the `ClusterImageCatalog`, the
  running `Cluster`, the [certificate Secrets](#certificate-checks)) never block a write: at
  admission their problems are warnings, and the `Instance` reports them in its `Ready` condition.
- **An update is blocked only by new errors:** an `Instance` written under an older provider
  release, or while the provider was down, stays editable.
- **Provider down:** the webhook is skipped (`failurePolicy: Ignore`) so it can never block
  writes; the `Instance` then reports the errors as `Ready=False` with reason `ValidationFailed`.

The technology-specific knobs worth knowing about:

| Parameter | Applies to | Purpose |
|---|---|---|
| `bootstrap.initdb` | `engine` | Initial database name, owner, and optional credentials Secret |
| `bootstrap.volumeSnapshot.name` | `engine` | Start from a VolumeSnapshot instead of an empty database; see [Start from a volume snapshot](#start-from-a-volume-snapshot) |
| `postgresql` | `engine` | Full CloudNativePG `PostgresConfiguration` (GUCs, sync replicas, …) |
| `extensions.*` | `engine` | First-class extensions; see [Extensions](#extensions). TimescaleDB (both editions) also defaults `timescaledb.telemetry_level=off` and `max_locks_per_transaction=128` unless set in `postgresql.parameters` |
| `affinity` | `engine` | CloudNativePG `AffinityConfiguration`; rejected together with `schedulingPolicy` `affinity`, `nodeSelector` or `tolerations` |
| `managed` | `engine` | Managed PostgreSQL roles; `managed.services.additional` is rejected together with `engine.service` LoadBalancer / NodePort; those service types are also rejected together with a `proxy` component |
| `resizeInUseVolumes` | `engine` | Allow PVC expansion on running instances |
| `priorityClassName` | `engine` | Kubernetes PriorityClass of the instance pods |
| `tls` | instance (`spec.parameters`) | TLS mode, certificates and issuer; see [Require TLS](#require-tls) and [Bring your own CA](#bring-your-own-ca) |
| `replicationSlots` | `engine` | CloudNativePG `ReplicationSlotsConfiguration` (HA slots, user slot synchronization, logical slot failover); see [Logical replication slot failover](#logical-replication-slot-failover) |
| `pgHBA` | `engine` | `pg_hba.conf` records, one per line; see [Client access rules](#client-access-rules-pg_hba) |
| `monitoring` | `engine` | CloudNativePG monitoring configuration (custom queries, metrics TLS, …); `enablePodMonitor` is ignored, see [Monitoring](#monitoring) |
| `monitoring.prometheus` | topology | Deprecated, no effect; see [Monitoring](#monitoring) |

### Start from a volume snapshot

`bootstrap.volumeSnapshot.name` starts a new instance from a VolumeSnapshot
of another instance's data volume, in the same namespace, instead of an empty
database. The provider renders CloudNativePG's
`bootstrap.recovery.volumeSnapshots` with no WAL source: PostgreSQL recovers
the snapshot from its own `pg_wal`, as after a crash, so a crash-consistent
snapshot of a running instance is enough and no WAL archive is needed.
`bootstrap.initdb`'s database and owner name the existing application
database and owner, and the new instance gets its own credentials.

```yaml
spec:
  components:
    engine:
      replicas: 1
      storage:
        size: 20Gi                  # the snapshot's size: some drivers can't resize clones
        storageClass: openebs-zfspv
      parameters:
        bootstrap:
          volumeSnapshot:
            name: orders-snapshot-1   # annotated bootstrap-instance: <this instance>
```

- On storage whose snapshots are copy-on-write clones, such as OpenEBS ZFS
  LocalPV, the instance starts in seconds whatever the size. Take a
  `CHECKPOINT` right before the snapshot to keep recovery short.
- The snapshot must be annotated
  `provider-cloudnative-pg.openeverest.io/bootstrap-instance: <instance name>`.
  Everest checks that a user may read an Instance's `spec.dataSource`, not
  its engine parameters: the annotation, which Everest users can't set, is
  what lets an Instance start from a snapshot. Until it's there, nothing is
  created and the Instance is not `Ready`, with the reason in its conditions;
  the provider retries, so it starts once the snapshot is annotated.
- The snapshot must hold PGDATA and WAL: it can't be combined with
  `walStorage`, nor with `spec.dataSource`. It's only read at creation and
  can't be changed afterwards.
- Replicas of the new instance are made with `pg_basebackup`, a full copy.

The Branching plugin uses it to make instance branches.

### Synchronous replication

Replication is asynchronous by default. To make each commit wait for standbys,
set CloudNativePG's
[`synchronous`](https://cloudnative-pg.io/documentation/current/replication/#synchronous-replication)
configuration (the UI exposes it as the **Synchronous replication** toggle under
Resources):

```yaml
spec:
  components:
    engine:
      replicas: 3
      parameters:
        postgresql:
          synchronous:
            method: any           # any = quorum, first = priority order
            number: 1             # standbys that must confirm each commit
            dataDurability: required
```

- `number` must be lower than `replicas` (plus any listed standby names); the
  provider rejects other values before applying the Cluster.
- With the default `synchronous_commit = on`, a commit returns once the required
  standbys have flushed its WAL to durable storage. Set
  `postgresql.parameters.synchronous_commit` to `remote_apply` to also wait until
  the change is visible on them, or `remote_write` for a weaker guarantee.
  Applications can lower `synchronous_commit` per transaction, and those
  transactions are not covered by the guarantee.
- `dataDurability: required` stops writes when too few standbys are available.
  `preferred` falls back to asynchronous replication and restores synchronous
  replication when standbys return. The provider does not alert on that
  fallback; watch the replication metrics.

### Logical replication slot failover

Logical replication slots (used by subscriptions and change data capture tools)
live on the primary. Without synchronization, a failover promotes a standby that
has no slots, and consumers lose their position. Set CloudNativePG's
[`replicationSlots`](https://cloudnative-pg.io/documentation/current/replication/#logical-decoding-slot-synchronization)
configuration to keep them on the standbys (the UI exposes it as the
**Logical replication slot failover** toggle under Resources):

```yaml
spec:
  components:
    engine:
      replicas: 2
      parameters:
        replicationSlots:
          highAvailability:
            synchronizeLogicalDecoding: true
```

- Requires PostgreSQL 17 or later, which synchronizes slots natively. The
  provider turns on `hot_standby_feedback` and `sync_replication_slots` unless
  they are set in `postgresql.parameters`, and rejects them set to `off`.
- On PostgreSQL 14–16, use the `pg_failover_slots` extension from the standard
  images instead: set a `pg_failover_slots.*` parameter (for example
  `pg_failover_slots.synchronize_slot_names`) in `postgresql.parameters` and the
  operator preloads it. The provider then leaves the other settings to you.
- Only slots created with failover enabled are synchronized: `CREATE SUBSCRIPTION
  ... WITH (failover = true)`, or the `failover` argument of
  `pg_create_logical_replication_slot()`. A slot is ready for failover once
  `pg_replication_slots` on the standby shows it `synced` and not `temporary`.
  A new slot stays temporary there until its consumer has advanced on the
  primary; temporary slots are dropped when the standby is promoted.
- HA replication slots (`highAvailability.enabled`, on by default) must stay on.
  `highAvailability.slotPrefix` cannot change while they are enabled; the
  provider rejects such a change, including removing a custom prefix.
- On PostgreSQL 17+, CloudNativePG also manages `synchronized_standby_slots`:
  logical consumers only receive changes the standbys have already flushed, so
  a consumer never gets ahead of what survives a failover. While no standby is
  streaming, logical replication waits.
- A slot whose consumer stops keeps WAL on the primary until the volume fills.
  Bound it with `postgresql.parameters.max_slot_wal_keep_size`, and drop slots
  you no longer use.

The rest of `replicationSlots` is passed through as well, for example
`synchronizeReplicas.excludePatterns` to keep user-defined physical slots off
the standbys.

### Require TLS

TLS is configured in `spec.parameters.tls`, the same fields on every
OpenEverest provider. CloudNativePG always serves TLS, but its default
`pg_hba.conf` also accepts unencrypted connections. Set `mode: requireTLS` to
refuse them:

```yaml
spec:
  parameters:
    tls:
      mode: requireTLS
```

`mode` is `preferTLS` (the default: clients choose) or `requireTLS`.
CloudNativePG can't turn TLS off, so `disabled` is refused. With `requireTLS`
the provider places `hostnossl all all all reject` before any rules in
`postgresql.pg_hba`. CloudNativePG applies it with a configuration reload, so
instances are not restarted. Replication and local connections are unaffected:
CloudNativePG's own rules for them come first and use TLS or the local socket.
With the [`proxy` component](#connection-pooling), the provider also sets
PgBouncer's `client_tls_sslmode` to `require`, so the pooler refuses
unencrypted clients as well. `mode` can be changed at any time.

Clients must connect with TLS. libpq's default `sslmode=prefer` does;
`sslmode=disable` is refused. Use `sslmode=verify-full` with the cluster CA to
also authenticate the server; the [connection details](#connection-details)
carry the CA certificate as `ca.crt`. The connection Secret's `uri` uses `sslmode=require`;
see [Connection details](#connection-details) for how `node-postgres` treats
that value.

The UI selects `requireTLS` by default for new instances. Unset means
`preferTLS`, so existing instances keep accepting unencrypted clients until you
change it. When editing an instance, the UI shows the value in its spec,
`preferTLS` when unset, so saving the section doesn't change it.

### Bring your own CA

CloudNativePG issues the certificates from a CA it creates for the instance, in
the `<cluster>-ca` Secret. To have clients connect to, say,
`orders-db.company.com` and verify the server with your company's CA, sign the
server certificate with that CA through a cert-manager issuer, or bring the
certificate in a Secret. In the UI these are the **Certificates** fields of the
**TLS** section.

The server certificate comes from, in order of precedence:

1. `tls.certificateSecretName`, a Secret you manage;
2. `tls.issuer`, a cert-manager issuer the provider requests it from;
3. otherwise CloudNativePG's own CA.

The certificate source (`certificateSecretName`, `internalCertificateSecretName`
and `issuer`) can only be set when the instance is created. The certificates
in the Secrets can be renewed at any time, and are loaded without a restart.

#### With a cert-manager issuer

1. Give cert-manager the company CA (its certificate and private key) as a
   ClusterIssuer, once per Kubernetes cluster:

   ```bash
   kubectl create secret tls company-ca -n cert-manager --cert=company-ca.crt --key=company-ca.key
   ```

   ```yaml
   apiVersion: cert-manager.io/v1
   kind: ClusterIssuer
   metadata:
     name: company-ca
   spec:
     ca:
       secretName: company-ca
   ```

   A Vault or an external issuer (AWS Private CA, Google CAS, ...) that keeps
   the CA key out of the cluster works the same way; set `issuer.group` for an
   external one, such as `awspca.cert-manager.io`.

2. Create the instance with the issuer and the names clients connect to:

   ```yaml
   spec:
     parameters:
       tls:
         mode: requireTLS
         issuer:
           name: company-ca
           kind: ClusterIssuer
         additionalNames:
           - orders-db.company.com
   ```

   [examples/instance-tls.yaml](examples/instance-tls.yaml) has both.

3. Point the name at the instance: a DNS record for `orders-db.company.com` to
   the address of a Service that exposes `<cluster>-rw` (or the pooler), for
   example a `LoadBalancer` Service of
   [`managed.services`](docs/reference.md#managed), or through
   [external-dns](https://github.com/kubernetes-sigs/external-dns).

The provider requests the Certificate `<cluster>-tls` from the issuer (`kind`
is `Issuer`, in the instance's namespace, unless set). It is issued for every
name of the instance's Services, `-rw`, `-r`, `-ro` and the poolers' `-pooler`
and `-pooler-ro`, each as `<service>`, `<service>.<namespace>`,
`<service>.<namespace>.svc` and `<service>.<namespace>.svc.cluster.local`,
plus `additionalNames`. The instance waits until cert-manager has issued it.
cert-manager renews it, and PostgreSQL and PgBouncer load the renewed
certificate without a restart. The issuer must write its CA certificate to
`ca.crt` in the Secret, as cert-manager's CA and Vault issuers do; an issuer
that doesn't, such as ACME, is refused. The Secret is deleted with the
Certificate when the instance is deleted.

Clients then connect with full verification, using the company CA or `ca.crt`
of the [connection details](#connection-details):

```bash
psql "host=orders-db.company.com user=app dbname=app sslmode=verify-full sslrootcert=company-ca.crt"
```

#### With your own Secrets

`tls.certificateSecretName` names a Secret with the server certificate:

```bash
kubectl create secret generic orders-db-tls -n <namespace> \
  --from-file=tls.crt=server-fullchain.crt \
  --from-file=tls.key=server.key \
  --from-file=ca.crt=company-ca.crt
```

```yaml
spec:
  parameters:
    tls:
      certificateSecretName: orders-db-tls
      internalCertificateSecretName: orders-db-replication
```

`tls.crt` is the server certificate followed by any intermediate CA
certificates, and `ca.crt` the CA clients trust. The certificate must be for
server authentication and valid for the names clients connect to, such as
`<cluster>-rw.<namespace>.svc`; `additionalNames` can't be combined with it,
since it carries its own names. The instance waits until the Secret exists.
The provider labels it `cnpg.io/reload`, so a renewed certificate written to
it is loaded without a restart.

`tls.internalCertificateSecretName` is optional: a Secret in the same format
with the client certificate replicas authenticate to the primary with, issued
to `streaming_replica` (common name) for client authentication and signed by
the CA in its `ca.crt`, which the primary checks it against. Without it
CloudNativePG issues the replication certificate. It can't be combined with
the [`proxy` component](#connection-pooling): CloudNativePG issues PgBouncer's
client certificate with the private key of the CA that signs the replication
certificate, which the Secret doesn't carry.

#### Additional names alone

`tls.additionalNames` without an issuer or a Secret adds names to the
certificate CloudNativePG issues. Changing them reissues the certificate,
without a restart. Names must be DNS names, not IP addresses.

#### Certificate checks

CloudNativePG gets stuck on certificates it can't use, and some it accepts
still break replicas or clients. The provider checks the certificate Secrets
once they exist, and the `Instance` reports what is wrong in its `Ready`
condition instead of applying them:

- the certificate (`tls.crt`) and its key (`tls.key`) belong together;
- it chains to `ca.crt` for server authentication (client authentication for
  the replication certificate), through intermediate CA certificates that
  follow it in `tls.crt`, and is valid now;
- `ca.crt` holds the root of that chain: libpq, which replicas and most
  clients use, does not trust a chain that ends at an intermediate CA;
- the server certificate is valid for a name of the `-rw` Service, such as
  `<cluster>-rw.<namespace>.svc`;
- the replication certificate is issued to `streaming_replica`.

A Secret named like the ones CloudNativePG writes for the instance
(`<cluster>-ca`, `<cluster>-server`, `<cluster>-replication`) is refused at
admission: CloudNativePG would overwrite it. While cert-manager has not issued
the certificate of `tls.issuer`, the `Instance` says why, for example that the
issuer does not exist or is not ready. A change of the certificate source is
refused at admission, and otherwise reported before the provider applies it.

#### Migrating from requireTLS and certificates

Earlier releases set TLS in the engine parameters. Those fields are removed:
an Instance that still sets them is refused at admission, and a running one is
not reconciled, reporting why in its `Ready` condition, until it is updated.

| Before (`spec.components.engine.parameters`) | Now (`spec.parameters.tls`) |
|---|---|
| `requireTLS: true` | `mode: requireTLS` |
| `requireTLS: false` or unset | `mode: preferTLS`, or unset |
| `certificates.serverTLSSecret` and `serverCASecret` | `certificateSecretName`: one Secret with `tls.crt`, `tls.key` and `ca.crt` |
| `certificates.replicationTLSSecret` and `clientCASecret` | `internalCertificateSecretName`: one Secret with `tls.crt`, `tls.key` and `ca.crt` |
| `certificates.serverAltDNSNames` | `additionalNames` |

Moving the same Secrets is not a change of the certificate source, so it is
allowed on a running instance. Where the CA was in a separate Secret, add its
certificate as `ca.crt` to the certificate Secret first. A CA CloudNativePG
issued certificates with (`serverCASecret` or `clientCASecret` with `ca.key`,
and no certificate Secret) has no equivalent: to keep the instance on it, use
a cert-manager CA issuer with that CA for new instances. For example:

```yaml
# Before
spec:
  components:
    engine:
      parameters:
        requireTLS: true
        certificates:
          serverTLSSecret: orders-db-tls
          serverCASecret: orders-db-tls
# After
spec:
  parameters:
    tls:
      mode: requireTLS
      certificateSecretName: orders-db-tls
  components:
    engine:
      parameters: {}
```

### Client access rules (pg_hba)

`pgHBA` declares which clients may connect to which databases as which users,
as [`pg_hba.conf`](https://www.postgresql.org/docs/current/auth-pg-hba-conf.html)
records, one per line (the UI has it under **Advanced configuration**). Who may
do what inside a database is granted with roles, for example by the
user-management plugin.

```yaml
spec:
  components:
    engine:
      parameters:
        pgHBA: |
          # orders: only the orders service, only from the application network
          hostssl orders orders_app 10.42.0.0/16 scram-sha-256
          host    orders all        all          reject
```

- Records are checked in order, first match wins. CloudNativePG's own rules
  come first (local connections, and certificate authentication for
  replication and the pooler), so `pgHBA` can't lock the operator out. Its
  default rule, `host all all all scram-sha-256`, comes last: anything no
  record matches is still let in with a password. To allow only what is
  listed, end with a `reject` record, such as `host all all all reject`.
- With [`tls.mode: requireTLS`](#require-tls), `hostnossl all all all reject` goes before
  the records, so a `host` record can't admit unencrypted clients.
- Allowed: `host`, `hostssl` and `hostnossl` records; an address that is `all`,
  `samehost`, `samenet`, a CIDR range, an IP address and netmask, or a host
  name; the methods `scram-sha-256`, `md5`, `cert` (`hostssl` only), `ldap`,
  `radius` and `reject`, with `NAME=VALUE` options. The provider refuses the
  Instance otherwise: `trust` and `password` (cleartext), `local` records,
  `include` directives and `@file` references are not allowed.
- CloudNativePG applies changes with a configuration reload, without a restart.
- Connections through the [`proxy` component](#connection-pooling) reach
  PostgreSQL from the PgBouncer pods, so address ranges must include them.
- Components that connect over the network, such as the user-management
  plugin (as the superuser and as database owners), are subject to the
  records too: don't reject them.
- `pgHBA` replaces `postgresql.pg_hba`, the raw CloudNativePG passthrough;
  setting both is refused.

#### Making it mandatory

Instances created from Git or with `kubectl` don't get the UI's default. To
require TLS for every CloudNativePG Instance, apply an admission policy with
the rest of the platform's configuration.
[examples/policy-require-tls.yaml](examples/policy-require-tls.yaml) is one
for Kyverno, a `ValidatingPolicy` tested with Kyverno 1.19:

- Creating an Instance without `spec.parameters.tls.mode: requireTLS`, or
  changing it on one that has it, is refused with a message saying what to set.
- Instances that already accept unencrypted clients keep working: their
  updates, including the provider's own, are allowed until you set
  `requireTLS`. The policy's background scan lists them in PolicyReports
  (`kubectl get policyreports -A`), so they can be found and fixed.
- Instances of other providers aren't affected.

The file includes a ClusterRole that lets Kyverno read Instances for those
reports; keep it first, as Kyverno checks its permissions when the policy is
created.

## Development

Requires Go (see [go.mod](go.mod)), Docker, Helm, kubectl, and a Kubernetes cluster you can
reach. [dev/README.md](dev/README.md) covers the environment end to end: the recommended
local k3d setup, running against a cluster you already have, and every `dev/.env` setting.

```bash
make dev-up             # local cluster + Tilt dev environment (see dev/README.md)
make generate           # RBAC, provider spec, Helm chart sync
make run                # run the provider locally against the cluster (without the admission webhook)
make test               # unit tests
make test-integration   # chainsaw suites under test/integration/
make test-e2e-cluster-backup # backup e2e-cluster suite against S3Mock (needs OpenEverest core)
make dev-down
```

To work against a cluster you already have — kind, GKE, a shared OpenEverest Tilt cluster —
skip `make dev-up` and point Tilt at it:

```bash
cp dev/.env.example dev/.env   # set K8S_CONTEXT, and DOCKER_REGISTRY_URL for a remote registry
tilt up -f dev/Tiltfile
```

`make help` lists every target. `make verify` fails when generated files are stale — run
`make generate` and commit the result.

The provider contract (`Validate` / `Sync` / `Status` / `Cleanup`), RBAC markers, watches,
code generation, and the backup/restore interfaces are documented once for all providers in
[PROVIDER_DEVELOPMENT.md](https://github.com/openeverest/provider-sdk/blob/main/PROVIDER_DEVELOPMENT.md).

### Layout

| Path | Purpose |
|---|---|
| `cmd/provider/` | Entry point |
| `internal/provider/` | `ProviderInterface` implementation, backup mirror, RBAC markers |
| `internal/cnpg/` | CloudNativePG helpers — TimescaleDB, roles; `barman/` for backup, restore, and schedules |
| `internal/common/` | Component name constants |
| `definition/` | Provider identity, component types, versions, topologies, backup classes |
| `charts/provider-cloudnative-pg/` | Helm chart (`generated/` is produced by `make generate`) |
| `config/rbac/role.yaml` | Generated `ClusterRole` — do not edit |
| `docs/reference.md` | Generated parameter reference — do not edit; document fields with doc comments in `definition/` |
| `hack/reference-docs/` | Generator of `docs/reference.md` (run by `make generate`) |
| `test/integration/` | Chainsaw suites: `core/admission`, `core/replicaset`, `extensions/bundled`, `extensions/imagevolume`, `extensions/pg-stat-statements`, `extensions/pgcron-pgrepack`, `extensions/pgduckdb`, `extensions/pgpartman`, `presets`, `tls-only`, `wal-storage` |
| `test/e2e-cluster/` | Chainsaw e2e suites on the full OpenEverest platform: `backup`, `backup-restore`, `backup-deletion`, `monitoring` |
| `test/testdata/` | Fixtures shared by the suites (S3Mock object store) |
| `test/e2e/` | Playwright UI tests against the OpenEverest UI |
| `test/vars.sh` | Pinned versions used by tests |
| `examples/` | Example `Instance` resources |
| `dev/` | Tilt dev environment, `.env` configuration, k3d cluster config |
| `.github/workflows/` | CI: lint, build, unit and integration tests, release |

### Testing

- **Unit tests** — `make test`.
- **Integration tests** — chainsaw suites under [test/integration/](test/integration/).
  Individual suites are also exposed as make targets (`make test-integration-core`,
  `make test-integration-core-replicaset`, `make test-integration-extensions`, …).
  The extension suites run a one-instance PostgreSQL and use each extension through `psql`;
  `extensions/pgcron-pgrepack` and `extensions/pgpartman` run two instances to check that pg_cron
  jobs and pg_partman maintenance resume after a switchover. `extensions/imagevolume`,
  `extensions/pgcron-pgrepack`, `extensions/pgduckdb` and `extensions/pgpartman` need Kubernetes
  ImageVolume (1.35+ with containerd 2.1+); the dev
  and CI k3d cluster ([dev/k3d_config.yaml](dev/k3d_config.yaml)) runs k3s 1.36, so
  `make test-integration` covers them (alone: `make test-integration-imagevolume`).
  `core/admission` (`make test-integration-core-admission`) checks the admission webhook and
  scales the provider down, so it runs alone.
  `presets` (`make test-integration-presets`, needs `jq`) checks the chart's
  `ClusterInstancePreset`s: each is admitted as an Instance spec, and an Instance created from
  one, scaled down to a single small node, becomes Ready.
  `wal-storage` (`make test-integration-wal`, needs `jq`) grows the WAL volume. On a StorageClass
  without expansion, such as k3d's `local-path`, it uses an expandable copy and checks that the
  resize request reaches the WAL PVC; the physical resize is checked only where the default
  StorageClass expands volumes (e.g. a CSI driver with a resizer).
- **E2E cluster tests** — chainsaw suites under [test/e2e-cluster/](test/e2e-cluster/) that run
  user journeys on the full platform: OpenEverest core (server, controller and CRDs) installed by
  `make install-openeverest`, plus this provider. Until the next core release that is core `main`:
  the [openeverest/helm-charts](https://github.com/openeverest/helm-charts) chart at
  `OPENEVEREST_CHARTS_REF`, the image core's CI publishes from `main`, and the CRDs of the core
  pinned in `go.mod`; `OPENEVEREST_CHARTS_REF=` installs the release instead.
  `backup` (`make test-e2e-cluster-backup`) takes a scheduled and an on-demand backup, checks the
  Instance's ObjectStore and its path in the bucket, and deletes a Backup with its data. It needs
  core, which accepts the BackupClass and the BackupStorage.
  `backup-restore` writes data, takes a Backup, restores it into a new Instance through
  `spec.dataSource`, and checks the data. `backup-deletion` checks that schedule retention reaches
  the Barman ObjectStore, that deleting a `Retain` Backup keeps its objects in the object store, and
  that deleting a `Delete` Backup removes them. `monitoring` (`make test-e2e-cluster-monitoring`)
  binds an Instance to a test metrics class, standing in for the extension, and checks the class
  compatibility, the binding, the published endpoint (scraped through the API server's pod
  proxy), that the PodMonitor of earlier releases is deleted and none is created, and that
  dropping the destination deletes the binding. It installs a minimal `PodMonitor` CRD only when
  the Prometheus Operator's is absent. Run with `make test-e2e-cluster`.
- **E2E UI tests** — Playwright tests under [test/e2e/](test/e2e/) drive the OpenEverest UI: they
  create a PostgreSQL instance through the provider's generated form, wait for it to be Ready, and
  delete it; a second test turns on **Separate WAL storage** and checks the WAL volume. Run with `make test-e2e` (installs Chromium for Playwright) against a UI at `EVEREST_URL` (default
  `http://localhost:8080`, e.g. `kubectl -n everest-system port-forward svc/everest 8080:8080`);
  the test namespace defaults to `e2e-ui` (`E2E_NAMESPACE`) and must exist. Set
  `E2E_SKIP_KUBECTL=true` if the test host cannot reach the cluster API: the CNPG Cluster checks are
  then reported as skipped, and an instance left by a failed test is not deleted.
- **CI** — [.github/workflows/build.yaml](.github/workflows/build.yaml) runs lint, build, unit
  tests, generated-file verification, and Helm lint;
  [.github/workflows/test.yaml](.github/workflows/test.yaml) runs the integration suites;
  [.github/workflows/e2e-cluster.yaml](.github/workflows/e2e-cluster.yaml) runs the e2e cluster
  suites on every pull request; [.github/workflows/e2e.yaml](.github/workflows/e2e.yaml) runs the
  UI tests nightly, on demand, and on pull requests labelled `test/e2e`.

## Troubleshooting

```bash
kubectl logs -n everest-system deploy/provider-cloudnative-pg -f
```

| Symptom | Where to look |
|---|---|
| `Instance` stuck in `Creating` | `kubectl describe instance <name>` conditions, then the provider logs |
| No `Provider` resource in the cluster | Is the chart installed? Check the provider deployment logs |
| `Instance` ignored entirely | `spec.providerRef.name` must be `provider-cloudnative-pg` |
| `Cluster` created but not reconciled | Confirm CloudNativePG is running; for Barman, confirm cert-manager is installed |
| `Cluster` created but no pods | Inspect the CloudNativePG `Cluster` status — the failure is upstream in the operator |
| `BackupConfigured=False` / reason `BarmanPluginMissing` | Install cert-manager, then install/upgrade with `plugin-barman-cloud.enabled=true` (the chart default) |
| Backup / restore stuck | Check Barman plugin pods, `ObjectStore` / Backup CRs, and BackupStorage credentials |

## Contributing

Issues and pull requests are welcome. See
[PROVIDER_DEVELOPMENT.md](https://github.com/openeverest/provider-sdk/blob/main/PROVIDER_DEVELOPMENT.md)
and the [OpenEverest Code of Conduct](https://github.com/openeverest/openeverest/blob/main/CODE_OF_CONDUCT.md).

## Security

Report vulnerabilities per the [OpenEverest security policy](https://github.com/openeverest/openeverest/blob/main/SECURITY.md).
Please do not open public issues for security reports.

## License

Apache License 2.0 — see [LICENSE](LICENSE) for details.
