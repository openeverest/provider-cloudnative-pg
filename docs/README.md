# CloudNativePG Provider documentation

Detailed provider guides. Overview, compatibility, capability tables, installation, topologies, versions, and a minimal usage example live in the [root README](../README.md). Field schemas: [parameter reference](reference.md). Operator concepts: [CloudNativePG documentation](https://cloudnative-pg.io/docs/current/).

## Table of contents

- [Extensions](#extensions)
    - [pg_cron](#pg_cron)
    - [pg_partman](#pg_partman)
    - [pg_repack](#pg_repack)
- [Backup storages](#backup-storages)
- [Volume snapshot backups](#volume-snapshot-backups)
- [Backup retention and deletion](#backup-retention-and-deletion)
- [Separate WAL volume](#separate-wal-volume)
- [Operator high availability](#operator-high-availability)
- [Usage](#usage)
  - [Connection details](#connection-details)
  - [Service exposure](#service-exposure)
  - [Instance status](#instance-status)
  - [Monitoring](#monitoring)
    - [Monitoring user](#monitoring-user)
  - [Query statistics](#query-statistics)
- [Connection pooling](#connection-pooling)
- [Configuration](#configuration)
  - [Validation](#validation)
  - [PostgreSQL configuration](#postgresql-configuration)
  - [Bring your own credentials](#bring-your-own-credentials)
  - [Start from a volume snapshot](#start-from-a-volume-snapshot)
  - [Synchronous replication](#synchronous-replication)
  - [Logical replication slot failover](#logical-replication-slot-failover)
  - [Require TLS](#require-tls)
  - [Bring your own CA](#bring-your-own-ca)
    - [With a cert-manager issuer](#with-a-cert-manager-issuer)
    - [With your own Secrets](#with-your-own-secrets)
    - [Additional names alone](#additional-names-alone)
    - [Certificate checks](#certificate-checks)
    - [Migrating from requireTLS and certificates](#migrating-from-requiretls-and-certificates)
  - [Client certificate authentication](#client-certificate-authentication)
  - [Client access rules (pg_hba)](#client-access-rules-pg_hba)
    - [Making it mandatory](#making-it-mandatory)
- [Development](#development)
  - [Layout](#layout)
  - [Testing](#testing)
- [Troubleshooting](#troubleshooting)

## Extensions

The provider exposes a broad set of first-class extensions with toggles under
`spec.components.engine.parameters.extensions.<name>.enabled`; these are available from the
UI and through the `Instance` API. GitOps users can also mount any compatible image-volume
extension from the configured catalog or a direct OCI image through
`spec.components.engine.parameters.extensions.custom`. See the examples below.

The provider runs `CREATE EXTENSION` for each SQL extension in the application database through
a single CNPG [`Database`](https://cloudnative-pg.io/docs/current/declarative_database_management/)
resource (`<instance>-extensions`). Extensions not in the `standard`
operand images are mounted as image volumes: these need PostgreSQL **18** and Kubernetes
[ImageVolume](https://kubernetes.io/docs/concepts/storage/volumes/#image) (1.35+, or 1.33/1.34 + feature gate), and adding one restarts the instances. See also CloudNativePG
[ImageVolume extensions](https://cloudnative-pg.io/docs/current/imagevolume_extensions/).

The image-volume images come from a CloudNativePG
[`ClusterImageCatalog`](https://cloudnative-pg.io/docs/current/image_catalog/) that the chart renders
from `extensionCatalog` in its values. The provider-owned default catalog combines
managed first-class extensions with the PostgreSQL 18 and 19 entries from the official CloudNativePG
[`cnpg-extensions`](https://github.com/cloudnative-pg/artifacts/tree/main/image-catalogs-extensions)
catalog and ABI-specific builds maintained in
[`solanicaio/postgresql-extensions`](https://github.com/solanicaio/postgresql-extensions).
The provider copies the
catalog entry of each enabled extension (image,
paths, env) into the Cluster and passes the `sqlVersion` value to
[`CREATE EXTENSION`](https://www.postgresql.org/docs/current/sql-createextension.html), so admins
can bump or mirror images with `helm upgrade`, or set `extensionCatalog.create=false` and point
`extensionCatalog.name` at a catalog they manage (the SQL versions go in
`sql-version.extensions.openeverest.io/<major>.<name>` annotations), without upgrading the
provider. A new image restarts the instances that use it.

The rendered catalog also records the image `source` and `supportLevel` in
`source.extensions.openeverest.io/<major>.<name>` and
`support-level.extensions.openeverest.io/<major>.<name>` annotations. These are provider
inventory metadata; CloudNativePG ignores them. Current shipped entries are `managed`, while
the source identifies the repository responsible for the image. The full cnpg-extensions
inventory is also present with support level `available`; available entries are not exposed as
provider controls until OpenEverest defines and tests their extension semantics.

GitOps users can opt into a catalog-only entry without waiting for a first-class toggle:

```yaml
parameters:
  extensions:
    custom:
      - name: h3
        sqlName: h3
```

`name` resolves the image from the configured `ClusterImageCatalog`. `sqlName` is optional;
when set, the provider also reconciles `CREATE EXTENSION` in the application database and
honors `sqlVersion` and `sqlSchema` when provided. For an image outside the provider catalog,
set `image.reference` (prefer a digest) and optionally the CloudNativePG path, environment and
preload fields:

```yaml
parameters:
  extensions:
    custom:
      - name: company-extension
        image:
          reference: registry.example/company-extension@sha256:...
        sqlName: company_extension
        preloadLibraries:
          - company_extension
```

Custom image-volume extensions require PostgreSQL 18 and ImageVolume support. They are
API/GitOps primitives and are not rendered in the UI. A custom extension with
`preloadLibraries` can only be added at instance
creation, and an installed SQL extension cannot be removed.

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


Status matrix: [Extensions](../README.md#extensions) in the root README.

Upstream documentation for using each extension (not how this provider enables it):

- [pgvector](https://github.com/pgvector/pgvector)
- [pgAudit](https://www.pgaudit.org/)
- [pg_stat_statements](https://www.postgresql.org/docs/current/pgstatstatements.html)
- [TimescaleDB](https://docs.timescale.com/)
- [PostGIS](https://postgis.net/documentation/) · CNPG [PostGIS](https://cloudnative-pg.io/docs/current/postgis/)
- [pgRouting](https://pgrouting.org/)
- [pg_ivm](https://github.com/sraoss/pg_ivm)
- [wal2json](https://github.com/eulerto/wal2json)
- [Apache AGE](https://github.com/apache/age)
- [DocumentDB](https://documentdb.io/)
- [pg_cron](https://github.com/citusdata/pg_cron)
- [pg_repack](https://reorg.github.io/pg_repack/)
- [pg_partman](https://github.com/pgpartman/pg_partman/blob/development/doc/pg_partman.md)
- [pg_duckdb](https://github.com/duckdb/pg_duckdb)
- [HLL](https://github.com/citusdata/postgresql-hll)
- [HypoPG](https://github.com/HypoPG/hypopg)
- [pg_uuidv7](https://github.com/fboulnois/pg_uuidv7)
- [Extra window functions](https://github.com/xocolatl/extra_window_functions)
- [first_last_agg](https://github.com/wulczer/first_last_agg)
- [ip4r](https://github.com/RhodiumToad/ip4r)
- [Roaring bitmap](https://github.com/ChenHuajun/pg_roaringbitmap)
- [pgTAP](https://pgtap.org/)
- [pg_dirtyread](https://github.com/df7cb/pg_dirtyread)
- [Q3C](https://github.com/segasai/q3c)
- [asn1oid](https://github.com/df7cb/pgsql-asn1oid)
- [debversion](https://salsa.debian.org/postgresql/postgresql-debversion)
- [Numeral](https://github.com/df7cb/postgresql-numeral)
- [Rational](https://github.com/begriffs/pg_rational)
- [t-digest](https://github.com/tvondra/tdigest)
- [timestamp9](https://github.com/optiver/timestamp9)
- [unit](https://github.com/df7cb/postgresql-unit)
- [table_log](https://github.com/df7cb/table_log)
- [pg_jsonschema](https://github.com/supabase/pg_jsonschema)
- [pg_csv](https://github.com/PostgREST/pg_csv/)
- [prefix](https://github.com/dimitri/prefix)
- [toastinfo](https://github.com/df7cb/toastinfo)

Extensions that are created in the database (everything but pgAudit and wal2json) cannot be
disabled: dropping them would fail or destroy data, so the provider rejects it.

¹ Enforced by the provider: CloudNativePG advises against rolling out a new extension image and a
[`shared_preload_libraries`](https://www.postgresql.org/docs/current/runtime-config-client.html#GUC-SHARED-PRELOAD-LIBRARIES) change together (see [ImageVolume extensions](https://cloudnative-pg.io/docs/current/imagevolume_extensions/)), and enabling them on a running instance does exactly that.

² Enforced by the provider: the application owner gets `USAGE` on `ag_catalog` (AGE) or `cron`
(pg_cron) through default privileges set in `postInitApplicationSQL`, which only runs at
bootstrap. Default privileges on schemas cannot be limited to one schema, so the owner also gets
`USAGE` on any other schema the `postgres` superuser creates later in the application database.
For pg_partman the same step creates the `partman` schema and limits the owner's privileges to
it.

³ TimescaleDB Community is under the
[Timescale License (TSL)](https://github.com/timescale/timescaledb/blob/main/tsl/LICENSE-TIMESCALE)
(not open source; see that license). Enabling the toggle is your acceptance of the TSL; the
provider itself remains Apache-2.0. The catalog has a build for PostgreSQL 18.6 and one for 18.7
and later; the provider mounts the matching image, so Community needs 18.6 or later. The editions
use different binaries, so an instance cannot switch between them.

A new TimescaleDB release in the catalog (either edition) updates the extension in place once the
instance restarts on the new image. This includes Community instances that move from PostgreSQL 18.6
to 18.7, because Timescale publishes 2.32.1 as its last release for 18.6. TimescaleDB only accepts
`ALTER EXTENSION timescaledb UPDATE` as the first statement of a session, so the update by
CloudNativePG can fail
([cloudnative-pg/cloudnative-pg#11987](https://github.com/cloudnative-pg/cloudnative-pg/issues/11987)).
The instance then keeps running the installed release, and its status reports `extension
"timescaledb" cannot be updated after the old version has already been loaded`. If that message
stays, run the update once on the primary, in the application database (`app` unless set in
`bootstrap`):

```sh
primary="$(kubectl get cluster -n <namespace> <instance> -o jsonpath='{.status.currentPrimary}')"
kubectl exec -n <namespace> "$primary" -c postgres -- \
  psql -X -d app -c "ALTER EXTENSION timescaledb UPDATE"
```

From 2.32.2, TimescaleDB doesn't run background jobs owned by a superuser when the database owner
isn't one. Jobs and policies created as `postgres` in the application database stop after the
update with `permission denied to run background job as superuser`. List them with:

```sql
SELECT job_id, proc_name, hypertable_name, owner
FROM timescaledb_information.jobs WHERE owner = 'postgres' AND job_id >= 1000;
```

For a policy, change the owner of its hypertable (`ALTER TABLE <hypertable> OWNER TO app`); the
policy follows. For a custom job, delete it with `delete_job` and add it again as `app`.

Update instances created with 2.31.0 (provider 0.4.1 and earlier) this way: 2.31.0 background
jobs, including compression, retention and continuous aggregate policies, fail on PostgreSQL
18.7 and later.

#### pg_cron

Usage: [citusdata/pg_cron](https://github.com/citusdata/pg_cron).

Provider behaviour:

- Sets `cron.database_name` to the application database (where it creates the extension) and
  `cron.use_background_workers: "on"` (otherwise pg_cron opens libpq connections to `localhost`,
  which CloudNativePG `pg_hba` rules reject without a password). Setting `cron.database_name` to
  another database is rejected.
- Job definitions are not part of the Instance spec (they live in the database).

#### pg_partman

Usage: [pg_partman documentation](https://github.com/pgpartman/pg_partman/blob/development/doc/pg_partman.md).

Provider behaviour:

- Creates the extension in the `partman` schema of the application database and grants the
  application owner `ALL` on that schema and its configuration tables.
- Preloads the pg_partman background worker and sets `pg_partman_bgw.dbname` to the application
  database and `pg_partman_bgw.role` to its owner (maintenance every `pg_partman_bgw.interval`
  seconds, default `3600`; change in `postgresql.parameters`). Setting `pg_partman_bgw.dbname` to
  another database is rejected.
- Image is built for PostgreSQL 18.7 and later; on an older release the toggle is a validation
  error. The Python scripts of the upstream package are not included.
- On PostgreSQL 18.7 every worker run logs `ERROR: cannot drop portal "<unnamed portal 1>" while it
  is being set up`, then `background worker "pg_partman background worker" exited with exit code 1`.
  Maintenance is committed before the error, so it still takes effect. pg_partman 5.5.0 drops a
  portal it never started, which PostgreSQL 18.7 rejects.

#### pg_repack

Usage: [pg_repack](https://reorg.github.io/pg_repack/).

The provider creates the extension in the application database. Run the client as the `postgres`
superuser in the primary's pod, where the image is mounted:

```sh
PRIMARY=$(kubectl get cluster <instance> -o jsonpath='{.status.currentPrimary}')
kubectl exec -it "$PRIMARY" -c postgres -- \
  /extensions/pg-repack/bin/pg_repack --dbname=app --table=public.my_table
```


## Backup storages

Operator backup concepts: CloudNativePG [Backup](https://cloudnative-pg.io/docs/current/backup/) and [WAL archiving](https://cloudnative-pg.io/docs/current/wal_archiving/). Barman Cloud Plugin: [cloudnative-pg/plugin-barman-cloud](https://github.com/cloudnative-pg/plugin-barman-cloud).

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

Set `region` to the bucket's region. For backups and restores, the provider
stores the region in a separate Secret for each ObjectStore. You don't need
to add a region key to your credentials Secret.

The `s3` storage class requires `endpointURL`. With an explicit endpoint,
Barman's S3 client (botocore) uses path-style addressing by default. The
provider leaves `s3AddressingStyle` unset even when `forcePathStyle` is true.
Setting that field requires the ObjectStore CRD from plugin-barman-cloud
v0.16.0 or later. Leaving it unset keeps the ObjectStore compatible with
externally managed v0.15 CRDs.

`BackupImport` uses a separate S3 client to discover existing backups.
Set `forcePathStyle: true` if your endpoint requires path-style requests
for imports.

Barman cannot skip certificate verification, so a storage with
`tls.insecureSkipVerify: true` is incompatible with the class; trust a private
CA through `tls.ca` instead. GCS is not supported through the S3 class.
Restores read the source backup through a dedicated
`<instance>-restore-source-<hash>` ObjectStore.

## Volume snapshot backups

The shipped `cnpg-barman-plugin` BackupClass also takes CSI volume snapshot
backups. CloudNativePG creates the VolumeSnapshot objects; this provider
renders `Cluster.spec.backup.volumeSnapshot` and a Backup with
`method: volumeSnapshot`.

Install a CSI driver that can snapshot the Instance volumes, the Kubernetes
VolumeSnapshot CRDs, and the snapshot-controller **before** CloudNativePG
starts. The operator enables this backup method only when those CRDs exist
at start. A StorageClass that is not CSI, such as k3d `local-path`, cannot
take volume snapshots.

This provider leaves `online` and `onlineConfiguration` unset on the Cluster
stanza, so CloudNativePG's defaults apply: an online/hot backup,
`waitForArchive: true`, and `immediateCheckpoint: false`. Recovering an
online volume snapshot backup requires a working WAL archive. When the
Instance has [`walStorage`](#separate-wal-volume), CloudNativePG snapshots
PGDATA and the tablespaces; it skips the WAL volume. Recovery of that backup
still needs the WAL archive.

The provider sets `target: primary` on every on-demand and scheduled volume
snapshot backup, overriding CloudNativePG's `prefer-standby` default.
Recovery stops at the backup's `status.endLSN`. On a standby of an idle
source, `endLSN` can be the very end of the WAL, so recovery finds no
record to stop at and fails with
`recovery ended before configured recovery target was reached`.

When backups are enabled and the BackupClass supports volume snapshots, the
provider writes an empty `volumeSnapshot` stanza even if the Instance omits
`spec.backup.volumeSnapshot`. An on-demand Backup with `spec.volumeSnapshot`
can then run. Set `spec.backup.volumeSnapshot` on the Instance to pick a
VolumeSnapshotClass or to register schedules.

Pick a VolumeSnapshotClass on the Instance, or leave `className` empty to use
each CSI driver's default class:

```yaml
spec:
  backup:
    enabled: true
    classRef:
      name: cnpg-barman-plugin
    volumeSnapshot:
      className: csi-hostpath-snapclass
```

Recurring snapshot backups use `spec.backup.volumeSnapshot.schedules`. This
provider renders a CloudNativePG `ScheduledBackup` with `method: volumeSnapshot`
and mirrors each produced Backup. CloudNativePG volume snapshots do not support
retention, so omit `retention` on these schedules. Produced Backups and
VolumeSnapshots stay until they are deleted:

```yaml
spec:
  backup:
    enabled: true
    classRef:
      name: cnpg-barman-plugin
    volumeSnapshot:
      className: csi-hostpath-snapclass
      schedules:
        - name: daily-snap
          enabled: true
          cron: "0 2 * * *"
```

An on-demand Backup names the snapshot target and omits `storageRef`:

```yaml
apiVersion: backup.openeverest.io/v1alpha1
kind: Backup
metadata:
  name: on-demand-vs-backup
spec:
  origin:
    type: Instance
    instanceRef:
      name: pg
  classRef:
    name: cnpg-barman-plugin
  volumeSnapshot: {}
```

A missing VolumeSnapshotClass is rejected: the Instance is not Ready with
`VolumeSnapshotRejected`, and the live Cluster keeps the last snapshot
configuration that applied. The provider watches VolumeSnapshotClass when
those CRDs are served at provider start, so creating the class later
requeues the Instances that named it. If the snapshot CRDs were installed
after the provider started, restart the provider so it can register that
watch. Missing VolumeSnapshot CRDs are reported as
`VolumeSnapshotCRDMissing`, including when `className` is empty.

Restore a succeeded volume snapshot Backup into a new Instance with
`spec.dataSource`. The provider points CloudNativePG at that Backup
(`bootstrap.recovery.backup`). This provider takes CloudNativePG's default
online/hot snapshots, so recovery also needs the source Instance WAL
archive: keep a BackupStorage on the source Instance until the restore has
succeeded. The restored Cluster
reads that archive through a dedicated `<instance>-restore-source-<hash>`
ObjectStore. A source Instance with no WAL archive cannot restore an online
snapshot Backup (`WALArchiveRequired`). OpenEverest admits `spec.dataSource`
only when the restored Instance has `spec.backup.enabled=true`. Recovery
stops at the CloudNativePG Backup `status.endLSN`
(`recoveryTarget.targetLSN`). CloudNativePG admission requires
`recoveryTarget.backupID` for `targetImmediate` unless
`recovery.volumeSnapshots` is set; this provider recovers through
`recovery.backup`, and volume snapshot Backups have no Barman `backupId`.
[Start from a volume snapshot](#start-from-a-volume-snapshot) remains the
way to bootstrap from a leftover VolumeSnapshot after the Backup is gone;
that path needs the bootstrap annotation and does not use `spec.dataSource`.

```yaml
apiVersion: core.openeverest.io/v1alpha1
kind: Instance
metadata:
  name: pg-from-snapshot
spec:
  providerRef:
    name: provider-cloudnative-pg
  dataSource:
    type: Backup
    backup:
      backupRef:
        name: on-demand-vs-backup
  components:
    engine:
      type: postgresql
      replicas: 1
      storage:
        size: 20Gi
        storageClass: csi-hostpath-sc
  backup:
    enabled: true
    classRef:
      name: cnpg-barman-plugin
    storages:
      - storageRef:
          name: s3
```

Use the same CSI StorageClass as the source volumes. Point-in-time recovery
still uses `spec.dataSource.type: PointInTime` against a Barman storage
stream.

CloudNativePG names the PGDATA snapshot after the Backup and labels every
snapshot of that backup `cnpg.io/backupName=<backup>`.
`deletionPolicy: Delete` (the default) deletes those VolumeSnapshots, then
the CloudNativePG Backup. If the VolumeSnapshot CRDs are not installed, a
list of those snapshots returns NoMatch: there is nothing to delete, and
the Backup is released. `deletionPolicy: Retain` deletes only the
CloudNativePG Backup and leaves the snapshots. Those retained snapshots do
not carry `provider-cloudnative-pg.openeverest.io/bootstrap-instance`; a
cluster administrator must add that annotation before an Instance can start
from one. Snapshot deletion runs while the source Instance exists; delete
Backups before deleting their Instance.

## Backup retention and deletion

Volume snapshot schedules cannot set `retention`. CloudNativePG volume
snapshots have no retention policy; omit `retention` on
`spec.backup.volumeSnapshot.schedules`. Produced snapshot Backups stay until
they are deleted.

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

## Separate WAL volume

Configure WAL independently of the data volume via `spec.components.engine.parameters.walStorage`
(maps to CloudNativePG `spec.walStorage`). See CloudNativePG
[Storage](https://cloudnative-pg.io/docs/current/storage/).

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

`walStorage` uses CNPG's native storage configuration, including optional `pvcTemplate`
(see CloudNativePG [Storage](https://cloudnative-pg.io/docs/current/storage/)). Omit it to keep
WAL on the data volume. Set a `size` of at least `1Gi` (or a `pvcTemplate` storage request);
omit `storageClass` to use the default StorageClass. The data-volume storage class is not
inherited. An online [volume snapshot backup](#volume-snapshot-backups) of a cluster with
`walStorage` snapshots PGDATA and the tablespaces; CloudNativePG skips the WAL volume, and
recovery of that backup needs the WAL archive. `bootstrap.volumeSnapshot` still needs PGDATA
and WAL on one volume, so it cannot be combined with `walStorage`.

Once configured, WAL storage cannot be removed, shrunk or moved to another `storageClass`; the
provider rejects these updates at admission.

## Operator high availability

Chart install: [Installation](../README.md#installation). CloudNativePG:
[Architecture](https://cloudnative-pg.io/docs/current/architecture/), [Failover](https://cloudnative-pg.io/docs/current/failover/), [Operator configuration](https://cloudnative-pg.io/docs/current/operator_conf/).

This chart's bundled operator defaults:

- `cloudnative-pg.replicaCount: 2` (leader election; every replica serves admission webhooks)
- Preferred pod anti-affinity across nodes and a preferred spread across zones
  (`cloudnative-pg.affinity`, `cloudnative-pg.topologySpreadConstraints`); neither is required, so
  single-node clusters still schedule both replicas
- A [PodDisruptionBudget](https://kubernetes.io/docs/concepts/workloads/pods/disruptions/) with `minAvailable: 1`
  (`cnpgOperatorPodDisruptionBudget`; rendered only when `replicaCount` is above 1)
- `ENABLE_INSTANCE_MANAGER_INPLACE_UPDATES=true`, which avoids database Pod
  recreation for ordinary operator-only upgrades

Pod-definition changes still require a rollout. In particular, upgrading from
CNPG 1.30 to 1.31 rolls every database once because 1.31 changes the liveness
probe and ServiceAccount token mount. Before upgrade, the chart preflight checks
the catalog and operator path, then applies the bundled CNPG CRDs; use
`CLUSTERS_ROLLOUT_DELAY` and `INSTANCES_ROLLOUT_DELAY` under
`cloudnative-pg.config.data` to spread the one-time rollout.
When `cloudnative-pg.enabled=false`, the hook still checks the externally
managed operator version but does not apply CRDs owned by that installation.

Set `cloudnative-pg.replicaCount=1` for a single operator (for example on development clusters).
When you manage the operator yourself (`cloudnative-pg.enabled=false`), apply the same settings
there.

## Usage

Minimal Instance example: [Usage](../README.md#usage).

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

- `host` is `<cluster>-rw.<namespace>.svc`, the read-write Service ([CloudNativePG services](https://cloudnative-pg.io/docs/current/service_management/)). With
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
  TLS ([SSL connections](https://cloudnative-pg.io/docs/current/ssl_connections/)), so this works whatever [`tls.mode`](#require-tls) is.
  [libpq](https://www.postgresql.org/docs/current/libpq-ssl.html)'s default `prefer` is not published.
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
[examples/instance-services.yaml](../examples/instance-services.yaml).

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

OpenEverest Instance phases and conditions are platform-wide (provider-runtime). This provider
reports what it reads from the CloudNativePG `Cluster` and related objects; the table below is
how it maps those facts.

```bash
kubectl get instance my-instance   # the AVAILABLE and STATUS columns
kubectl wait --for=condition=Ready instance/my-instance --timeout=10m
```

| Fact | How the provider determines it |
|---|---|
| **Converged** (becomes `Ready`) | CloudNativePG reports the cluster healthy, runs the image and the number of instances the `Cluster` asks for, and resizes no volume; the managed roles are reconciled, the extensions are created, every Pooler is active with all its PgBouncer pods ready, and the credentials Secret exists. The `Cluster` is read past the cache, so a status older than the change just applied isn't compared with the previous spec. Until then, the message says what is waited for, in CloudNativePG's words where it has any. |
| **Available** | CloudNativePG names a primary, isn't changing it, and reports its pod ready; with a [`proxy`](#connection-pooling), a PgBouncer pod of the rw Pooler is ready too. It stays `True` while replicas restart. `False` with `NoPrimary`, `SwitchingPrimary`, `PrimaryNotReady`, `NoPgBouncerReady` or `Hibernated`; `Unknown` (`InstancesNotReported`) when CloudNativePG left the instance states out, never guessed from pod counts. |
| **Problems** | A CloudNativePG phase that stops reconciliation: `Unrecoverable`, `ConfigurationRejected` (an invalid `Cluster` definition), `ImageCatalogInvalid`, `PluginFailed`, `ClusterObjectsNotCreated`, otherwise `EngineError`. Also `ManagedRoleFailed`, `PoolerFailed`, and `HibernatedOutsideOpenEverest` when the [`cnpg.io/hibernation`](https://cloudnative-pg.io/docs/current/declarative_hibernation/) annotation is set on the `Cluster`. |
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

OpenEverest monitoring destinations are platform-wide (install a monitoring extension such as
[monitoring-prometheus](https://github.com/openeverest/monitoring-prometheus), create a
`MonitoringDestination`, list it on `spec.monitoring.destinations`). CloudNativePG metrics: [Monitoring](https://cloudnative-pg.io/docs/current/monitoring/).

What this provider does:

- Every PostgreSQL pod serves the CloudNativePG metrics exporter on port `metrics` (9187,
  `/metrics`), over HTTPS when `spec.components.engine.parameters.monitoring.tls.enabled` is set.
- Once CloudNativePG has initialized the cluster, the provider publishes that endpoint in
  `Instance.status.monitoring.sources.metrics`. The exporter always runs, so adding or removing a
  destination restarts nothing. The endpoint stays published without a destination. PgBouncer's
  metrics endpoint is not published yet.

```yaml
spec:
  monitoring:
    destinations:
      - name: metrics
        destinationRef:
          name: prometheus
```

#### Monitoring user

Some monitoring extensions run agents that log in to PostgreSQL instead of scraping metrics,
such as [monitoring-releem](https://github.com/openeverest/monitoring-releem). While a
destination of such a class (one that requires `connection`) is listed on the Instance:

- The provider creates the `openeverest_monitor` role as a CloudNativePG [managed role](https://cloudnative-pg.io/docs/current/declarative_role_management/). It can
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
and creates it in every database. SQL usage and tuning (`pg_stat_statements.max`, `track`, …)
are covered by the PostgreSQL documentation linked above; set those GUCs in
`spec.components.engine.parameters.postgresql.parameters` (changing `pg_stat_statements.max`
restarts the instances).

The provider also adds exporter queries (ConfigMap `<instance>-pg-stat-statements`, through
`monitoring.customQueriesConfigMap`), so the statistics are scraped with the other metrics:

| Metric | Labels | Content |
|---|---|---|
| `cnpg_pg_stat_statements_top_{calls,exec_seconds,rows,shared_blks_hit,shared_blks_read,temp_blks_written}` | `datname`, `username`, `queryid` | the 20 statements with the most execution time on each instance |
| `cnpg_pg_stat_statements_database_{statements,calls,exec_seconds,rows}` | `datname` | totals per database |
| `cnpg_pg_stat_statements_info_{dealloc,stats_reset_time}` | | statements evicted for lack of room, and the last reset |

Statement metrics carry the `queryid`, never the query text. Each instance (primary and
replicas) tracks the statements it runs.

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

## Connection pooling

Topology overview: [Topologies](../README.md#topologies).

The optional `proxy` component (type `pgbouncer`) creates CloudNativePG `Pooler` resources.
See CloudNativePG
[Connection pooling](https://cloudnative-pg.io/docs/current/connection_pooling/) and
[PgBouncer](https://www.pgbouncer.org/config.html) for Pooler / PgBouncer behaviour.

Provider mapping:

- Creates `<instance>-pooler` of type `rw` (forwards to `<instance>-rw`). The operator refuses a
  Pooler whose name matches a Cluster, so the name carries that suffix. The Pooler's Service
  listens on port 5432 (`listen_port` is fixed by the operator).
- `parameters.readOnly: true` also creates `<instance>-pooler-ro` of type `ro` (needs at least two
  engine replicas; otherwise rejected). `poolMode` is `session` or `transaction` and applies to
  both. Component `replicas` / `resources` map to each Pooler's instances and the `pgbouncer`
  container.
- While set, connection Secret `host` / `uri` point at the rw pooler; with `readOnly`, `host-ro`
  points at the ro pooler. Removing the component deletes both Poolers and restores the PostgreSQL
  Service hosts.
- PgBouncer drops connections to a peer that has been silent for about 15 seconds, so clients get an
  error and can reconnect when the primary is lost without closing its connections.
- Ready/Available gating waits on Pooler pods. With [`tls.mode: requireTLS`](#require-tls) each
  Pooler also sets `client_tls_sslmode=require`. `verify-full` needs a certificate issued for the
  pooler Services ([`tls.issuer`](#with-a-cert-manager-issuer)); CloudNativePG's own CA is not.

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

## Configuration

- **Chart values:** [charts/provider-cloudnative-pg/values.yaml](../charts/provider-cloudnative-pg/values.yaml)
- **Instance parameters:** every value you can set, with its type, constraints and description,
  is in the [parameter reference](reference.md). It is generated by `make generate` from the
  doc comments of the types under [definition/](../definition/), which also make the per-component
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
| `bootstrap.initdb.import` | `engine` | Logical import from an external PostgreSQL server; see [Import a database](#import-a-database) |
| `externalClusters` | `engine` | Source servers for import (and other CNPG external-cluster uses); required with `initdb.import` |
| `bootstrap.volumeSnapshot.name` | `engine` | Start from a VolumeSnapshot instead of an empty database; see [Start from a volume snapshot](#start-from-a-volume-snapshot) |
| `configuration` | `engine` | PostgreSQL parameters in postgresql.conf syntax, merged into `postgresql.parameters`; see [PostgreSQL configuration](#postgresql-configuration) |
| `postgresql` | `engine` | Full CloudNativePG `PostgresConfiguration` (GUCs, sync replicas, …); see [PostgreSQL configuration](https://cloudnative-pg.io/docs/current/postgresql_conf/) |
| `extensions.*` | `engine` | First-class extensions; see [Extensions](#extensions). TimescaleDB (both editions) also defaults `timescaledb.telemetry_level=off` and `max_locks_per_transaction=128` unless set in `postgresql.parameters` |
| `affinity` | `engine` | CloudNativePG `AffinityConfiguration` ([Scheduling](https://cloudnative-pg.io/docs/current/scheduling/)); rejected together with `schedulingPolicy` `affinity`, `nodeSelector` or `tolerations` |
| `managed` | `engine` | [Managed PostgreSQL roles](https://cloudnative-pg.io/docs/current/declarative_role_management/); `managed.services.additional` is rejected together with `engine.service` LoadBalancer / NodePort; those service types are also rejected together with a `proxy` component |
| `resizeInUseVolumes` | `engine` | Allow PVC expansion on running instances |
| `priorityClassName` | `engine` | Kubernetes PriorityClass of the instance pods |
| `tls` | instance (`spec.parameters`) | TLS mode, certificates and issuer; see [Require TLS](#require-tls), [Bring your own CA](#bring-your-own-ca) and [Client certificate authentication](#client-certificate-authentication) |
| `replicationSlots` | `engine` | CloudNativePG `ReplicationSlotsConfiguration` (HA slots, user slot synchronization, logical slot failover); see [Logical replication slot failover](#logical-replication-slot-failover) |
| `pgHBA` | `engine` | `pg_hba.conf` records, one per line; see [Client access rules](#client-access-rules-pg_hba) |
| `monitoring` | `engine` | CloudNativePG [monitoring](https://cloudnative-pg.io/docs/current/monitoring/) configuration (custom queries, metrics TLS, …); `enablePodMonitor` is ignored, see [Monitoring](#monitoring) |
| `monitoring.prometheus` | topology | Deprecated, no effect; see [Monitoring](#monitoring) |

### PostgreSQL configuration

`spec.components.engine.parameters.configuration` sets PostgreSQL parameters
in `postgresql.conf` syntax:

```yaml
spec:
  components:
    engine:
      parameters:
        configuration: |
          max_connections = 200
          shared_buffers = '512MB'
          pgaudit.log = 'ddl, role'
```

- Write one `name = value` per line. The `=` is optional; blank lines and
  `#` comments are ignored. Quote values containing spaces with single quotes.
- The provider merges these values into `postgresql.parameters`, which can
  still be set directly. A parameter set in both fields or more than once in
  `configuration` is rejected.
- Parameters managed by CloudNativePG are rejected unless the supplied value
  matches the value CloudNativePG would set itself.
- CloudNativePG reloads PostgreSQL for settings that support it, and restarts
  instances one at a time for settings that require a restart.

### Import a database

`bootstrap.initdb.import` bootstraps a new instance by logically importing one
or more databases from an existing PostgreSQL server over the network
(`pg_dump` / `pg_restore`), as in CloudNativePG's
[database import](https://cloudnative-pg.io/docs/current/database_import/).
The source is named by `source.externalCluster` and must appear in
`externalClusters` with **`connectionParameters`** (and usually a `password`
Secret). Import runs only at Cluster creation and is immutable afterward;
mutually exclusive with `spec.dataSource` and with `bootstrap.volumeSnapshot`.

```yaml
spec:
  components:
    engine:
      parameters:
        bootstrap:
          initdb:
            database: app
            owner: app
            import:
              type: microservice   # or monolith
              databases:
                - angus
              source:
                externalCluster: source-pg
        externalClusters:
          - name: source-pg
            connectionParameters:
              host: source-pg.example.com
              user: postgres
              dbname: postgres
            password:
              name: source-pg-superuser
              key: password
```

**Privileges.** The configured user must be able to `pg_dump` every listed
database (own the objects, or be a superuser). For CloudNativePG-managed
sources, enable superuser access on the source Cluster (or use an application
owner that owns the data). For `type: monolith`, include every role that owns
imported databases or objects in `roles` (or use `"*"`); otherwise
`pg_restore` fails with `role "…" does not exist`.

Validation of import **type / databases / roles** matches CloudNativePG's
webhook:

- `type: microservice` — exactly one database, no wildcards, no `roles`
- `type: monolith` — at least one database; `"*"` alone may import all
  databases or roles; `postImportApplicationSQL` is not allowed

The provider also enforces (stricter than CNPG's import webhook; aligned with
how CNPG validates recovery / `pg_basebackup` sources, and with what logical
import needs at runtime):

- the named `source.externalCluster` must exist in `externalClusters`
- that entry must have non-empty `connectionParameters` (Barman or plugin
  alone is not enough for logical import)
- each external cluster needs `connectionParameters`, `plugin`, or
  `barmanObjectStore`, and names / SSL Secret selectors cannot contain path
  separators or `..`

See `examples/instance-import.yaml`.

### Bring your own credentials

Set `spec.userSecretRef.name` to a Secret in the Instance namespace to seed the
application database owner's credentials when the Instance is created. The
Secret must contain non-empty `username` and `password` keys. Its username must
match the application database owner: `bootstrap.initdb.owner`, otherwise
`bootstrap.initdb.database`, otherwise `app`.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: orders-db-credentials
type: kubernetes.io/basic-auth
stringData:
  username: app
  password: change-me
---
apiVersion: core.openeverest.io/v1alpha1
kind: Instance
metadata:
  name: orders-db
spec:
  userSecretRef:
    name: orders-db-credentials
  # providerRef, components, and other Instance settings
```

The provider passes the Secret to CloudNativePG as the bootstrap credentials
for `initdb`, or for recovery when `spec.dataSource` is set. The connection
details use the same Secret name. If the Secret is missing, OpenEverest waits
for it; if either key is missing or the username is not the database owner,
validation reports the problem and the Instance is not created.

- If `bootstrap.initdb.secret` is set in the engine parameters, it takes
  precedence; `spec.userSecretRef` is ignored with a warning.
- This applies only when creating the Instance. Adding the reference to an
  existing Instance is ignored with a warning; existing Instances keep the
  credentials CloudNativePG already set.
- The Secret is not owned by the Instance and remains after the Instance is
  deleted. CloudNativePG uses it to keep the owner's password synchronized,
  so updating the Secret's `password` rotates the database password and the
  connection details.
- This does not enable the `postgres` superuser; superuser access remains
  disabled.

### Start from a volume snapshot

`bootstrap.volumeSnapshot.name` starts a new instance from a VolumeSnapshot
of another instance's data volume, in the same namespace, instead of an empty
database. The provider renders CloudNativePG's
`bootstrap.recovery.volumeSnapshots` ([Bootstrap](https://cloudnative-pg.io/docs/current/bootstrap/), [Recovery](https://cloudnative-pg.io/docs/current/recovery/)) with no WAL source: PostgreSQL recovers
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
- VolumeSnapshots left behind by `deletionPolicy: Retain` on a
  [volume snapshot backup](#volume-snapshot-backups) do not carry the
  bootstrap annotation. Add
  `provider-cloudnative-pg.openeverest.io/bootstrap-instance: <instance name>`
  before using one here.

The Branching plugin uses it to make instance branches.

### Synchronous replication

Maps to CloudNativePG
[`postgresql.synchronous`](https://cloudnative-pg.io/docs/current/replication/#synchronous-replication)
(the UI exposes it as the **Synchronous replication** toggle under Resources):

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

Provider rules: `number` must be lower than `replicas` (plus any listed standby names); other
values are rejected before applying the Cluster. For commit behaviour, durability modes, and
`synchronous_standby_names`, see the CloudNativePG documentation linked above.

### Logical replication slot failover

Maps to CloudNativePG
[`replicationSlots`](https://cloudnative-pg.io/docs/current/replication/#logical-decoding-slot-synchronization)
(the UI exposes it as the **Logical replication slot failover** toggle under Resources):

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

Provider behaviour on top of CloudNativePG:

- Requires PostgreSQL 17 or later for native slot synchronization. The provider turns on
  `hot_standby_feedback` and `sync_replication_slots` unless they are set in
  `postgresql.parameters`, and rejects them set to `off`.
- On PostgreSQL 14–16, use the [`pg_failover_slots`](https://github.com/EnterpriseDB/pg_failover_slots) extension from the standard images instead:
  set a `pg_failover_slots.*` parameter in `postgresql.parameters` and the operator preloads it.
- HA replication slots (`highAvailability.enabled`, on by default) must stay on.
  `highAvailability.slotPrefix` cannot change while they are enabled; the provider rejects such a
  change, including removing a custom prefix.
- The rest of `replicationSlots` is passed through (for example
  `synchronizeReplicas.excludePatterns`).

For how synchronized slots, failover subscriptions, and WAL retention interact, see the
CloudNativePG documentation linked above.

### Require TLS

TLS is configured in `spec.parameters.tls`, the same fields on every
OpenEverest provider. CloudNativePG always serves TLS ([SSL connections](https://cloudnative-pg.io/docs/current/ssl_connections/)), but its default
[`pg_hba.conf`](https://www.postgresql.org/docs/current/auth-pg-hba-conf.html) also accepts unencrypted connections. Set `mode: requireTLS` to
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

The connection Secret's `uri` uses `sslmode=require`; `ca.crt` is in the
[connection details](#connection-details) for clients that verify the server.

The UI selects `requireTLS` by default for new instances. Unset means
`preferTLS`, so existing instances keep accepting unencrypted clients until you
change it. When editing an instance, the UI shows the value in its spec,
`preferTLS` when unset, so saving the section doesn't change it.

### Bring your own CA

See also CloudNativePG [Certificates](https://cloudnative-pg.io/docs/current/certificates/)
and [cert-manager](https://cert-manager.io/docs/) ([Issuers](https://cert-manager.io/docs/concepts/issuer/)) for issuing CAs/Issuers.

By default CloudNativePG issues certificates from a CA it creates (`<cluster>-ca`).
In the UI these are the **Certificates** fields of the **TLS** section.

The server certificate comes from, in order of precedence:

1. `tls.certificateSecretName`, a Secret you manage;
2. `tls.issuer`, a cert-manager issuer the provider requests it from;
3. otherwise CloudNativePG's own CA.

The certificate source (`certificateSecretName`, `internalCertificateSecretName`
and `issuer`) can only be set when the instance is created. The certificates
in the Secrets can be renewed at any time, and are loaded without a restart.

#### With a cert-manager issuer

Point `tls.issuer` at an Issuer/ClusterIssuer you manage, and set DNS names clients use:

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

[examples/instance-tls.yaml](../examples/instance-tls.yaml) has a full example. Set
`issuer.group` for an external issuer (for example `awspca.cert-manager.io`).

The provider requests the Certificate `<cluster>-tls` from the issuer (`kind`
is `Issuer`, in the instance's namespace, unless set). It is issued for every
name of the instance's Services, `-rw`, `-r`, `-ro` and the poolers' `-pooler`
and `-pooler-ro`, each as `<service>`, `<service>.<namespace>`,
`<service>.<namespace>.svc` and `<service>.<namespace>.svc.cluster.local`,
plus `additionalNames`. The instance waits until cert-manager has issued it.
The issuer must write its CA certificate to `ca.crt` in the Secret (as
cert-manager's CA and Vault issuers do); an issuer that doesn't, such as ACME,
is refused. The Secret is deleted with the Certificate when the instance is deleted.
`ca.crt` of the [connection details](#connection-details) is the CA clients can use.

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

`tls.internalCertificateSecretName` is optional: a Secret with the client
certificate replicas authenticate to the primary with (`tls.crt`, `tls.key`),
issued to `streaming_replica` (common name) for client authentication. Without
[`clientCASecretName`](#client-certificate-authentication) it must also hold
the CA that signs it (`ca.crt`), which the primary checks it against. Without
it CloudNativePG issues the replication certificate. It can't be combined with
the [`proxy` component](#connection-pooling) unless `clientCASecretName` is
also set (and that Secret holds `ca.key`): CloudNativePG issues PgBouncer's
client certificate with that CA private key.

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
- the replication certificate is issued to `streaming_replica`, and when
  `clientCASecretName` is set it chains to that Secret's `ca.crt`;
- a client CA Secret holds `ca.crt`, and `ca.key` matching it when CloudNativePG
  must sign the replication certificate (or PgBouncer's).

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
| `certificates.replicationTLSSecret` and `clientCASecret` (same Secret) | `internalCertificateSecretName`: one Secret with `tls.crt`, `tls.key` and `ca.crt` |
| `certificates.clientCASecret` (alone, or different from the replication Secret) | `clientCASecretName`; with a separate replication Secret also set `internalCertificateSecretName` |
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

### Client certificate authentication

CloudNativePG verifies client certificates against one client CA
(`ssl_ca_file`). By default that is the CA it creates for the instance, so
application certificates from your company's CA are refused. Set
`tls.clientCASecretName` to a Secret whose `ca.crt` is the CA you trust for
clients (and for replication):

```yaml
spec:
  parameters:
    tls:
      mode: requireTLS
      clientCASecretName: company-client-ca
  components:
    engine:
      parameters:
        managed:
          roles:
            - name: orders_app
              ensure: present
              login: true
              disablePassword: true
        pgHBA: |
          hostssl app orders_app all cert
          host    app orders_app all reject
```

[examples/instance-client-cert.yaml](../examples/instance-client-cert.yaml) has a
full Instance. Issue the role a certificate whose common name is the role
name (`orders_app`), signed by that CA, then connect with it:

```bash
psql "host=orders-db-rw.ns.svc user=orders_app dbname=app sslmode=verify-full \
  sslrootcert=company-ca.crt sslcert=orders_app.crt sslkey=orders_app.key"
```

PostgreSQL maps the certificate's common name to the role. Password login for
that role is refused when `pgHBA` has no password method for it (and
`disablePassword: true` removes any password).

CloudNativePG signs the `streaming_replica` certificate with the same client
CA. How that coexists with your CA:

| You set | Replication | Application client certs |
|---|---|---|
| nothing | CloudNativePG's CA | only certificates that CA signs |
| `clientCASecretName` alone | CloudNativePG signs it with `ca.key` of that Secret (required) | certificates your CA signs |
| `clientCASecretName` and `internalCertificateSecretName` | your Secret, which must chain to that CA's `ca.crt`; `ca.key` optional | certificates your CA signs |
| `internalCertificateSecretName` alone | your Secret; its `ca.crt` is also the client CA | certificates that Secret's CA signs |

With the [`proxy` component](#connection-pooling), CloudNativePG also needs
`ca.key` in the client CA Secret to issue PgBouncer's client certificate. A
replication certificate Secret alone still can't be combined with the proxy.

The certificate source (`clientCASecretName` included) can only be set when
the instance is created. Renew `ca.crt` (and `ca.key` when present) in place;
the provider labels the Secret `cnpg.io/reload` so PostgreSQL loads it without
a restart.

### Client access rules (pg_hba)

`pgHBA` is [`pg_hba.conf`](https://www.postgresql.org/docs/current/auth-pg-hba-conf.html)
records, one per line (UI: **Advanced configuration**). Syntax and auth methods are defined by
PostgreSQL; below is how this provider maps and validates them.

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

- CloudNativePG's own rules come first (local connections, and certificate authentication for
  replication and the pooler), so `pgHBA` can't lock the operator out. Its default rule,
  `host all all all scram-sha-256`, comes last.
- With [`tls.mode: requireTLS`](#require-tls), `hostnossl all all all reject` goes before the
  records, so a `host` record can't admit unencrypted clients.
- Allowed: `host`, `hostssl` and `hostnossl` records; an address that is `all`, `samehost`,
  `samenet`, a CIDR range, an IP address and netmask, or a host name; the methods
  `scram-sha-256`, `md5`, `cert` (`hostssl` only), `ldap`, `radius` and `reject`, with
  `NAME=VALUE` options. The provider refuses the Instance otherwise: `trust` and `password`
  (cleartext), `local` records, `include` directives and `@file` references are not allowed.
- Connections through the [`proxy` component](#connection-pooling) reach PostgreSQL from the
  PgBouncer pods, so address ranges must include them. Network components such as the
  user-management plugin are subject to the records too.
- `pgHBA` replaces `postgresql.pg_hba`, the raw CloudNativePG passthrough; setting both is
  refused.

#### Making it mandatory

[examples/policy-require-tls.yaml](../examples/policy-require-tls.yaml) is a [Kyverno](https://kyverno.io/docs/) `ValidatingPolicy` (tested with Kyverno 1.19) that requires
`spec.parameters.tls.mode: requireTLS` on CloudNativePG Instances. See that file for the policy
behaviour and the ClusterRole it needs.

## Development

Quick start commands: [Development](../README.md#development).

### Layout

| Path | Purpose |
|---|---|
| `cmd/provider/` | Entry point |
| `internal/provider/` | `ProviderInterface` implementation, backup mirror, RBAC markers |
| `internal/cnpg/` | CloudNativePG helpers — TimescaleDB, roles; `barman/` for backup, restore, and schedules |
| `internal/common/` | Component name constants |
| `definition/` | Provider identity, component types, versions, topologies, backup classes |
| `charts/provider-cloudnative-pg/` | Helm chart (`generated/`, the `Chart.yaml` stamp, `templates/_openeverest_contract.tpl` and `templates/openeverest-compat-check.yaml` are produced by `make generate`) |
| `config/rbac/role.yaml` | Generated `ClusterRole` — do not edit |
| `docs/README.md` | This documentation (detailed guides) |
| `docs/reference.md` | Generated parameter reference — do not edit; document fields with doc comments in `definition/` |
| `hack/reference-docs/` | Generator of `docs/reference.md` (run by `make generate`) |
| `test/integration/` | Chainsaw suites: `core/admission`, `core/replicaset`, `extensions/bundled`, `extensions/imagevolume`, `extensions/pg-stat-statements`, `extensions/pgcron-pgrepack`, `extensions/pgpartman`, `import`, `presets`, `tls-only`, `wal-storage`, `volume-snapshot-delete-missing-crd` |
| `test/e2e-cluster/` | Chainsaw e2e suites on the full OpenEverest platform: `backup`, `backup-restore`, `backup-deletion`, `backup-volume-snapshot`, `monitoring` |
| `test/testdata/` | Fixtures shared by the suites (S3Mock object store) |
| `test/e2e/` | Playwright UI tests against the OpenEverest UI |
| `test/vars.sh` | Pinned versions used by tests |
| `examples/` | Example `Instance` resources |
| `dev/` | Tilt dev environment, `.env` configuration, k3d cluster config |
| `.github/workflows/` | CI: lint, build, unit and integration tests, release |

### Testing

- **Unit tests** — `make test`.
- **Integration tests** — chainsaw suites under [test/integration/](../test/integration/).
  Individual suites are also exposed as make targets (`make test-integration-core`,
  `make test-integration-core-replicaset`, `make test-integration-extensions`, …).
  The extension suites run a one-instance PostgreSQL and use each extension through `psql`;
  `extensions/pgcron-pgrepack` and `extensions/pgpartman` run two instances to check that pg_cron
  jobs and pg_partman maintenance resume after a switchover. `extensions/imagevolume`,
  `extensions/pgcron-pgrepack` and `extensions/pgpartman` need Kubernetes
  ImageVolume (1.35+ with containerd 2.1+); the dev
  and CI k3d cluster ([dev/k3d_config.yaml](../dev/k3d_config.yaml)) runs k3s 1.36, so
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
  `volume-snapshot-delete-missing-crd` deletes a `spec.volumeSnapshot` Backup on a
  cluster without the CSI VolumeSnapshot CRDs, so listing snapshots returns NoMatch
  and the Backup must not stay Deleting.
- **E2E cluster tests** — chainsaw suites under [test/e2e-cluster/](../test/e2e-cluster/) that run
  user journeys on the full platform: OpenEverest core (server, controller and CRDs) installed by
  `make install-openeverest`, plus this provider. That is the core release `go.mod` requires.
  While `go.mod` requires a commit of core `main`, set `OPENEVEREST_CHARTS_REF=main` to run core
  `main` instead: the [openeverest/helm-charts](https://github.com/openeverest/helm-charts) chart
  at that ref, the image core's CI publishes from `main`, and the CRDs of the core commit `go.mod`
  requires.
  `backup` (`make test-e2e-cluster-backup`) takes a scheduled and an on-demand backup, checks the
  Instance's ObjectStore and its path in the bucket, and deletes a Backup with its data. It needs
  core, which accepts the BackupClass and the BackupStorage.
  `backup-restore` writes data, takes a Backup, restores it into a new Instance through
  `spec.dataSource`, and checks the data. `backup-deletion` checks that schedule retention reaches
  the Barman ObjectStore, that deleting a `Retain` Backup keeps its objects in the object store, and
  that deleting a `Delete` Backup removes them.
  `backup-volume-snapshot` (`make test-e2e-cluster-backup-volume-snapshot`) takes an
  on-demand Backup with `spec.volumeSnapshot` on CSI hostpath storage, restores it into a
  new Instance through `spec.dataSource`, repeats that with 2 replicas on an idle source
  and checks the snapshot comes from the primary, mirrors a scheduled snapshot Backup, then deletes
  the Backups with `deletionPolicy: Delete` and checks the VolumeSnapshots are gone.
  k3d `local-path` cannot snapshot; the suite and e2e platform run `make install-csi-snapshots`.
  CloudNativePG enables this backup method only when the VolumeSnapshot CRDs exist at
  operator start, so install CSI snapshots before the operator, or let
  `install-csi-snapshots` restart it. The provider watches VolumeSnapshotClass only when
  those CRDs are served at provider start; restart the provider after installing the CRDs
  if it started without them. Online snapshot recovery needs the source Instance WAL
  archive, so the suite also starts S3Mock.
  `monitoring` (`make test-e2e-cluster-monitoring`)
  binds an Instance to a test metrics class, standing in for the extension, and checks the class
  compatibility, the binding, the published endpoint (scraped through the API server's pod
  proxy), that the PodMonitor of earlier releases is deleted and none is created, and that
  dropping the destination deletes the binding. It installs a minimal `PodMonitor` CRD only when
  the Prometheus Operator's is absent. Run with `make test-e2e-cluster`.
- **E2E UI tests** — Playwright tests under [test/e2e/](../test/e2e/) drive the OpenEverest UI: they
  create a PostgreSQL instance through the provider's generated form, wait for it to be Ready, and
  delete it; a second test turns on **Separate WAL storage** and checks the WAL volume. Run with `make test-e2e` (installs Chromium for Playwright) against a UI at `EVEREST_URL` (default
  `http://localhost:8080`, e.g. `kubectl -n everest-system port-forward svc/everest 8080:8080`);
  the test namespace defaults to `e2e-ui` (`E2E_NAMESPACE`) and must exist. Set
  `E2E_SKIP_KUBECTL=true` if the test host cannot reach the cluster API: the CNPG Cluster checks are
  then reported as skipped, and an instance left by a failed test is not deleted.
- **CI** — [.github/workflows/build.yaml](../.github/workflows/build.yaml) runs lint, build, unit
  tests, generated-file verification, and Helm lint;
  [.github/workflows/test.yaml](../.github/workflows/test.yaml) runs the integration suites;
  [.github/workflows/e2e-cluster.yaml](../.github/workflows/e2e-cluster.yaml) runs the e2e cluster
  suites on every pull request; [.github/workflows/e2e.yaml](../.github/workflows/e2e.yaml) runs the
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
| New provider pod running but never `Ready` | It waits until the installed OpenEverest supports this build: the Warning Event in `kubectl describe provider provider-cloudnative-pg` says why |
| `Cluster` created but not reconciled | Confirm CloudNativePG is running ([Troubleshooting](https://cloudnative-pg.io/docs/current/troubleshooting/)); for Barman, confirm [cert-manager](https://cert-manager.io/docs/) is installed |
| `Cluster` created but no pods | Inspect the CloudNativePG `Cluster` status — the failure is upstream in the operator ([Failure modes](https://cloudnative-pg.io/docs/current/failure_modes/)) |
| `BackupConfigured=False` / reason `BarmanPluginMissing` | Install cert-manager, then install/upgrade with `plugin-barman-cloud.enabled=true` (the chart default) |
| `BackupConfigured=False` / reason `VolumeSnapshotRejected` | The named VolumeSnapshotClass is missing. Create it; the provider requeues Instances that named it when VolumeSnapshotClass is watched |
| `BackupConfigured=False` / reason `VolumeSnapshotCRDMissing` | Install the VolumeSnapshot CRDs and snapshot-controller, then restart CloudNativePG and this provider |
| Backup / restore stuck | Check Barman plugin pods, `ObjectStore` / Backup CRs, and BackupStorage credentials. Restoring an online volume snapshot Backup needs the source Instance WAL archive |
