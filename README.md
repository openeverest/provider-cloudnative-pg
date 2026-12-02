# CloudNativePG Provider

> [!WARNING]
> **Beta.** OpenEverest v2 and this provider are under active development. CRD schemas,
> chart values and defaults change frequently, including in breaking ways, and there is no
> supported upgrade path between versions yet. Not for production use.

[![Status](https://img.shields.io/badge/status-beta-yellow)](https://github.com/openeverest/openeverest)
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
provider itself is covered under [Installation](docs/README.md#installation).

| Capability | Status | Notes |
|---|---|---|
| Provisioning | ✅ | |
| Horizontal scaling | ✅ | `spec.components.engine.replicas` |
| Vertical scaling (CPU / memory) | ✅ | `spec.components.engine.resources` |
| Version upgrades | ✅ | of the deployed PostgreSQL version — change `spec.version`; see [Versions](docs/README.md#versions) |
| Custom configuration | ✅ | PostgreSQL GUCs via `spec.components.engine.parameters.postgresql` |
| Bootstrap (`initdb`) | ✅ | database name, owner, and credentials secret |
| Bootstrap from a VolumeSnapshot | ✅ | `bootstrap.volumeSnapshot.name`: start from a snapshot of another instance's volume; see [Start from a volume snapshot](docs/README.md#start-from-a-volume-snapshot) |
| Managed roles | ✅ | CloudNativePG [managed roles](https://cloudnative-pg.io/docs/current/declarative_role_management/) with readiness gating in `Status()` |
| Synchronous replication | ✅ | `parameters.postgresql.synchronous`; see [Synchronous replication](docs/README.md#synchronous-replication) |
| Logical replication slot failover | ✅ | `parameters.replicationSlots.highAvailability.synchronizeLogicalDecoding` (PostgreSQL 17+); see [Logical replication slot failover](docs/README.md#logical-replication-slot-failover) |
| TLS-only connections | ✅ | `spec.parameters.tls.mode: requireTLS` rejects unencrypted client connections; see [Require TLS](docs/README.md#require-tls) |
| Bring your own CA | ✅ | `spec.parameters.tls`: the server certificate from a cert-manager issuer or a Secret, the replication certificate from a Secret; see [Bring your own CA](docs/README.md#bring-your-own-ca) |
| Client access rules (pg_hba) | ✅ | `parameters.pgHBA` declares which clients may connect to which databases as which users; see [Client access rules](docs/README.md#client-access-rules-pg_hba) |
| Connection pooling | ✅ | optional `proxy` component → CloudNativePG [`Pooler`](https://cloudnative-pg.io/docs/current/connection_pooling/) (PgBouncer, type `rw`); `parameters.readOnly` also creates a type `ro` Pooler; see [Connection pooling](docs/README.md#connection-pooling) |
| Pod scheduling | ✅ | `spec.components.engine.schedulingPolicy` (all fields), or `parameters.affinity` — not both |
| Pod priority | ✅ | `parameters.priorityClassName` → CloudNativePG `spec.priorityClassName`; the PriorityClass must exist, and changing it rolls the instance pods |
| Service exposure | ✅ | `spec.components.engine.service` (`serviceType`, `annotations`, `loadBalancerService.sourceRanges`) → CNPG `managed.services.additional` selecting `rw`; see [Service exposure](docs/README.md#service-exposure) |
| Monitoring | ✅ | Metrics of the PostgreSQL pods, and a monitoring user for agents that log in, published for monitoring extensions through `spec.monitoring.destinations`. See [Monitoring](docs/README.md#monitoring) |

### Extensions

First-class toggles under `spec.components.engine.parameters.extensions.<name>.enabled`. The
provider runs `CREATE EXTENSION` for each enabled one in the application database through a
single CNPG `Database` resource (`<instance>-extensions`). Extensions not in the `standard`
operand images are mounted as image volumes: these need PostgreSQL **18** and Kubernetes
ImageVolume (1.35+, or 1.33/1.34 + feature gate), and adding one restarts the instances.

The image-volume images come from a CloudNativePG `ClusterImageCatalog` that the chart renders
from `extensionCatalog` in its values (default: the official CloudNativePG trixie builds plus
AGE, TimescaleDB (both editions), pg_cron, pg_repack and pg_partman from solanicaio/postgresql-extensions). The provider copies the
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
| TimescaleDB OSS | `timescaledb` | ✅ | ❌ creation only ¹ | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), preloaded (builds for 18.6 and 18.7). See [examples/instance-timescaledb.yaml](examples/instance-timescaledb.yaml) and [updating TimescaleDB](#updating-timescaledb) |
| TimescaleDB Community ³ | `timescaledbCommunity` | ✅ | ❌ creation only ¹ | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), preloaded; PostgreSQL **18.6 or later** (builds for 18.6 and 18.7); not together with `timescaledb`. See [examples/instance-timescaledb-community.yaml](examples/instance-timescaledb-community.yaml) |
| PostGIS | `postgis` | ✅ | ✅ restarts | ❌ | Image volume |
| pgRouting | `pgrouting` | ✅ | ✅ restarts | ❌ | Image volume; requires `postgis` |
| pg_ivm | `pgivm` | ✅ | ❌ creation only ¹ | ❌ | Image volume, preloaded |
| wal2json | `wal2json` | ✅ | ✅ restarts | ✅ restarts | Image volume; a logical decoding output plugin (no `CREATE EXTENSION`), added to `output_plugin_libraries` on PostgreSQL 18.6+ unless you set it in `postgresql.parameters` — drop the replication slots that use it before disabling |
| Apache AGE | `age` | ✅ | ❌ creation only ² | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), preloaded. Run `SET search_path = ag_catalog, "$user", public` before using it |
| pg_cron | `pgcron` | ✅ | ❌ creation only ¹ ² | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), preloaded. See [pg_cron](docs/README.md#pg_cron) |
| pg_repack | `pgrepack` | ✅ | ✅ restarts | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions). See [pg_repack](docs/README.md#pg_repack) |
| pg_partman | `pgpartman` | ✅ | ❌ creation only ¹ ² | ❌ | Image volume from [solanicaio/postgresql-extensions](https://github.com/solanicaio/postgresql-extensions), background worker preloaded; PostgreSQL **18.7+**. See [pg_partman](docs/README.md#pg_partman) |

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

#### Updating TimescaleDB

A new TimescaleDB release in the catalog (either edition) updates the extension in place, but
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

Update instances created with TimescaleDB Community 2.31.0 (provider 0.4.1 and earlier) this way:
2.31.0 background jobs, including compression, retention and continuous aggregate policies, fail
on PostgreSQL 18.7 and later. Instances created with TimescaleDB OSS 2.30.1 (provider 0.4.3 and
earlier) usually update to the new release when they restart on the new image. If the status
reports the error above, they keep running 2.30.1, rebuilt for their PostgreSQL minor, until
updated this way.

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
| Backups (on demand) | ✅ | operator-native via the [Barman Cloud Plugin](https://github.com/cloudnative-pg/plugin-barman-cloud); one backup storage per Instance (CNPG supports a single WAL archive) |
| Backup storages | ✅ | the `s3` BackupStorageClass (AWS, MinIO, Ceph and other S3-compatible stores; not GCS); custom CA through `spec.tls.ca`, `insecureSkipVerify` is not supported by Barman |
| Restore | ✅ | from a succeeded Backup via Barman |
| Scheduled backups | ✅ | `spec.backup.storages[].schedules` → CNPG `ScheduledBackup`; mirrored as OpenEverest `Backup` CRs |
| Schedule retention | ✅ | time-based recovery windows are delegated to CNPG/Barman via ObjectStore retentionPolicy; count-based retention is rejected |
| Backup deletion | ✅ | `deletionPolicy: Delete` removes the Barman base backup; `Retain` removes only the CNPG Backup resource |
| PITR | ✅ | restore to a point in time via `spec.dataSource` |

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
  [Validation](docs/README.md#validation). Its serving certificate is generated by the chart and kept across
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
> admission webhooks require [cert-manager](https://cert-manager.io/docs/) in the cluster before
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

The chart runs the bundled CloudNativePG operator highly available by default (`cloudnative-pg.replicaCount: 2`). Details: [Operator high availability](docs/README.md#operator-high-availability).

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

Connection secrets, service exposure, Instance status, monitoring, and query statistics: [Usage](docs/README.md#usage).

## Topologies

| Topology | Default | Description |
|---|---|---|
| `replicaSet` | ✅ | A CloudNativePG primary + standby cluster built from the `engine` component (default 3 instances) |

The `proxy` component is optional. Monitoring is configured on the Instance
(`spec.monitoring.destinations`), not as a component; see [Monitoring](docs/README.md#monitoring).

Optional `proxy` (PgBouncer): [Connection pooling](docs/README.md#connection-pooling).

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

Images follow CloudNativePG recommended practice (official CNPG
[operand images](https://cloudnative-pg.io/docs/current/container_images/), `standard` image type
on Debian `trixie`). The operator must already support the target version — upgrade the
provider chart first.

Configuration, validation, TLS, replication, and related guides: [Configuration](docs/README.md#configuration).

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

Layout, test matrix, and CI: [Development](docs/README.md#development).

## Documentation

- [Provider documentation](docs/README.md) — extensions, backups, TLS, status, configuration, troubleshooting
- [Parameter reference](docs/reference.md) — generated from `definition/` (`make generate`)
- [CloudNativePG documentation](https://cloudnative-pg.io/docs/current/)
- Examples: [examples/](examples/)

## Contributing

Issues and pull requests are welcome. See
[PROVIDER_DEVELOPMENT.md](https://github.com/openeverest/provider-sdk/blob/main/PROVIDER_DEVELOPMENT.md)
and the [OpenEverest Code of Conduct](https://github.com/openeverest/openeverest/blob/main/CODE_OF_CONDUCT.md).

## Security

Report vulnerabilities per the [OpenEverest security policy](https://github.com/openeverest/openeverest/blob/main/SECURITY.md).
Please do not open public issues for security reports.

## License

Apache License 2.0 — see [LICENSE](LICENSE) for details.
