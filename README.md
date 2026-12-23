# CloudNativePG Provider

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
| `main` | `2.0.0-alpha.2` | `1.31.x` | `1.35+` |
| `0.5.x` | `2.0.0-alpha.2` | `1.31.x` | `1.35+` |
| `0.4.x` | `2.0.0-alpha.1` | `1.30.x` | `1.34` – `1.36` |
| `0.2.x` | `2.0.0-dev.2` | `1.29.x` | `1.35` – `1.34` |


Each chart also names the OpenEverest it is built for, in the `openeverest.io/contract-version`
annotation of its `Chart.yaml`, which `make generate` writes. A Helm install on an OpenEverest
that does not serve that version fails, and a build applied any other way waits, unready, until
OpenEverest serves it; see [Installation](#installation).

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
| Extensions | ✅ | Managed extensions through UI/API controls, plus catalog-backed or direct OCI image extensions through API/GitOps; see [Extensions](docs/README.md#extensions) |
| Bootstrap (`initdb`) | ✅ | database name, owner, and credentials secret |
| Bootstrap import (`initdb.import`) | ✅ | logical import via `pg_dump`/`pg_restore` from an `externalClusters` source; see [Import a database](docs/README.md#import-a-database) |
| Bootstrap from a VolumeSnapshot | ✅ | `bootstrap.volumeSnapshot.name`: start from a snapshot of another instance's volume; see [Start from a volume snapshot](docs/README.md#start-from-a-volume-snapshot) |
| Backup (on-demand and scheduled) | ✅ | `spec.backup` via the `cnpg-barman-plugin` BackupClass and S3 BackupStorages; see [Backup storages](docs/README.md#backup-storages) |
| Volume snapshot backup | ✅ | on-demand Backup with `spec.volumeSnapshot`, and `spec.backup.volumeSnapshot.schedules`; CloudNativePG online/hot defaults; see [Volume snapshot backups](docs/README.md#volume-snapshot-backups) |
| Restore from a Backup | ✅ | `spec.dataSource.type: Backup` restores a Barman backup or a volume snapshot Backup; see [examples/instance-restore.yaml](examples/instance-restore.yaml) and [Volume snapshot backups](docs/README.md#volume-snapshot-backups) |
| Point-in-time recovery (PITR) | ✅ | `spec.dataSource.type: PointInTime` with WAL archiving (`storages[].pitr.enabled`); see [examples/instance-pitr.yaml](examples/instance-pitr.yaml) |
| Managed roles | ✅ | CloudNativePG [managed roles](https://cloudnative-pg.io/docs/current/declarative_role_management/) via `parameters.managed.roles`, with readiness gating in `Status()` |
| Database users and roles ([plugin-user-management](https://github.com/openeverest/plugin-user-management)) | ✅ | `InstanceUser` / `InstanceDatabase` reconciled through CloudNativePG `DatabaseRole` (CNPG 1.30+); install the plugin separately |
| Synchronous replication | ✅ | `parameters.postgresql.synchronous`; see [Synchronous replication](docs/README.md#synchronous-replication) |
| Logical replication slot failover | ✅ | `parameters.replicationSlots.highAvailability.synchronizeLogicalDecoding` (PostgreSQL 17+); see [Logical replication slot failover](docs/README.md#logical-replication-slot-failover) |
| TLS-only connections | ✅ | `spec.parameters.tls.mode: requireTLS` rejects unencrypted client connections; see [Require TLS](docs/README.md#require-tls) |
| Bring your own CA | ✅ | `spec.parameters.tls`: the server certificate from a cert-manager issuer or a Secret, the replication certificate from a Secret; see [Bring your own CA](docs/README.md#bring-your-own-ca) |
| Client certificate (mTLS) | ✅ | `spec.parameters.tls.clientCASecretName` trusts an external client CA; combine with `pgHBA` method `cert`; see [Client certificate authentication](docs/README.md#client-certificate-authentication) |
| Client access rules (pg_hba) | ✅ | `parameters.pgHBA` declares which clients may connect to which databases as which users; see [Client access rules](docs/README.md#client-access-rules-pg_hba) |
| Connection pooling | ✅ | optional `proxy` component → CloudNativePG [`Pooler`](https://cloudnative-pg.io/docs/current/connection_pooling/) (PgBouncer, type `rw`); `parameters.readOnly` also creates a type `ro` Pooler; see [Connection pooling](docs/README.md#connection-pooling) |
| Pod scheduling | ✅ | `spec.components.engine.schedulingPolicy` (all fields), or `parameters.affinity` — not both |
| Pod priority | ✅ | `parameters.priorityClassName` → CloudNativePG `spec.priorityClassName`; the PriorityClass must exist, and changing it rolls the instance pods |
| Stop and start | ✅ | `spec.lifecycle.runPolicy: Stopped` hibernates the CloudNativePG Cluster and scales PgBouncer to zero while keeping the volumes |
| Maintenance approval | ✅ | Pod-driving engine image, resource, scheduling, configuration and extension changes stay at the live spec until `spec.maintenance` allows the rollout |
| Service exposure | ✅ | `spec.components.engine.service` (`serviceType`, `annotations`, `loadBalancerService.sourceRanges`) → CNPG `managed.services.additional` selecting `rw`; see [Service exposure](docs/README.md#service-exposure) |
| Monitoring | ✅ | Metrics of the PostgreSQL pods, and a monitoring user for agents that log in, published for monitoring extensions through `spec.monitoring.destinations`. See [Monitoring](docs/README.md#monitoring) |


## Installation

The provider chart is published as an OCI artifact:

```bash
helm install provider-cloudnative-pg \
  oci://ghcr.io/openeverest/charts/provider-cloudnative-pg \
  --version 0.5.2 \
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

With Helm or Flux, the install fails, before anything is applied, when the OpenEverest in the
cluster does not serve the OpenEverest the chart is built for, and the error names the
OpenEverest it needs. Argo CD, and any tool that applies pre-rendered manifests, renders the
chart without reading the cluster, so that check passes there. Whichever tool applies it, a new
build of the provider that the installed OpenEverest does not support stays running but unready
until OpenEverest does, with a Warning Event on the `Provider` that says why (see
[Troubleshooting](docs/README.md#troubleshooting)). Under the default `RollingUpdate` strategy, the previous
build, if any, keeps serving meanwhile.

To install anyway, set `compatibility.acknowledge.coreVersion` to the OpenEverest version the
cluster runs, which the error also names. The chart writes it on the `Provider`, its
`BackupClass` and the presets as `openeverest.io/compatibility-acknowledged`, and the provider
reads it on its `Provider` at startup, so it lets a held build start too. It holds on that
release and on later ones that keep its contract, such as its patch releases, and expires with
the first OpenEverest release that changes the contract, which is checked again.

The chart sets no annotation for any tool itself: `openeverest.annotations` adds annotations to
the `Provider`, its `BackupClass` and the presets, such as `argocd.argoproj.io/sync-wave: "-1"`
to have Argo CD apply them before the provider's `Deployment` and the bundled CloudNativePG
operator.

Upgrade and uninstall:

```bash
helm upgrade provider-cloudnative-pg \
  oci://ghcr.io/openeverest/charts/provider-cloudnative-pg --version 0.5.2
helm uninstall provider-cloudnative-pg --namespace everest-system
```

On `helm upgrade`, a pre-upgrade hook checks the target Provider catalog and the
running CloudNativePG operator before Helm changes the release. It blocks removed
engine versions, unsupported provider paths, operator downgrades, and upgrades
that skip a CloudNativePG minor. If the running operator cannot be identified,
the hook reports a warning rather than guessing.

Uninstalling the chart does **not** delete running `Instance` resources or their data.

The chart runs the bundled CloudNativePG operator highly available by default (`cloudnative-pg.replicaCount: 2`). Details: [Operator high availability](docs/README.md#operator-high-availability).

The default operator configuration enables in-place instance-manager updates, so
ordinary operator-only upgrades do not recreate database Pods. CloudNativePG
1.31 still requires one-time rolling updates because it changes the instance Pod
definition (liveness termination grace and ServiceAccount token mounting). Plan a
maintenance window for an upgrade from 1.30 to 1.31, keep the operator replicas
and PDB enabled, and optionally set
`cloudnative-pg.config.data.CLUSTERS_ROLLOUT_DELAY` and
`INSTANCES_ROLLOUT_DELAY` to spread the rollout. The pre-upgrade hook applies the
pinned 1.31 CRDs after preflight succeeds and before the new operator starts.

Disruptive Instance changes are exposed as `status.pendingMaintenance`. Approve one
by copying its `approvalToken` to `spec.maintenance.approved`, or set
`spec.maintenance.autoApproveUpTo` for a standing tolerance. A one-node cluster
classifies a pod rollout as downtime; a multi-node rolling change is classified
as a rolling restart. PostgreSQL major upgrades are always classified as downtime.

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
[on-demand volume snapshot backup](examples/backup-ondemand-volume-snapshot.yaml),
[restore](examples/instance-restore.yaml),
[restore from a volume snapshot Backup](examples/instance-restore-volume-snapshot.yaml),
[PITR](examples/instance-pitr.yaml),
[pooler](examples/instance-pooler.yaml),
[stop/start lifecycle](examples/instance-stopped.yaml),
[service exposure](examples/instance-services.yaml), and
[bring your own CA](examples/instance-tls.yaml).

### Stop an instance

Stop an instance's compute and keep its data with
`spec.lifecycle.runPolicy: Stopped`; set it to `Running` to start it:

```bash
kubectl patch instance my-instance --type merge \
  -p '{"spec":{"lifecycle":{"runPolicy":"Stopped"}}}'
```

The provider sets CloudNativePG's `cnpg.io/hibernation: "on"` annotation and scales PgBouncer to
zero. It reports `Stopping`, then `Stopped` once the Cluster and proxy have no compute, and
`Starting` after the Instance returns to `Running`. Scheduled backups, disruptive maintenance and
new Backups or Restores wait while the Instance is stopped.

Connection secrets, service exposure, Instance status, monitoring, and query statistics: [Usage](docs/README.md#usage).

### Data retention

The engine component's `storageReclaimPolicy` parameter controls what happens to an Instance's
volumes (PGDATA, WAL and tablespaces, of every replica) when the Instance is deleted:

| Value | Behaviour |
|---|---|
| `Delete` (default) | The PVCs are deleted with the Instance. |
| `Retain` | The PVCs are kept. An Instance created with the same name in the same namespace uses them again, data included. |

```yaml
spec:
  components:
    engine:
      type: postgresql
      parameters:
        storageReclaimPolicy: Retain
```

In the UI this is **Data on deletion**, under the storage class. Set it before deleting the
Instance, and keep it in the spec of the re-created one, or that data is deleted with it.
Retained PVCs take up storage until you delete them:

```bash
kubectl delete pvc -n <namespace> -l cnpg.io/cluster=<instance>
```

Scaling down still deletes the removed replica's volumes, whatever the policy. Deleting the
namespace deletes everything in it. `Delete` applies to the volumes the Instance is using, and the
StorageClass `reclaimPolicy` decides whether the underlying disk outlives its PVC. No Secrets or
keys are kept: none is needed to read the data.

**Re-creating an Instance.** Use the same PostgreSQL major version and the same volume layout
(`walStorage`, tablespaces) as before, with at least as many replicas: the volumes of any extra
replicas are deleted. Set the storage sizes no smaller than the retained volumes. The data is used
as it is, so the database keeps its roles and databases, while passwords and certificates that
the Instance generates are new (the connection details carry the new ones). Don't set
`dataSource` or an import.

If the volumes can't be used safely, the Instance creates no database and leaves them untouched;
its status says why:

- Another PostgreSQL major or volume layout: match the previous spec.
- `never fully initialized`: a replica was still being created when the Instance was deleted.
  Delete the named PVC, along with the other volumes of that replica (same
  `cnpg.io/instanceName` label).
- A volume belongs to another object, or lacks CloudNativePG's metadata: resolve the conflict,
  or use another Instance name.

To start empty under the same name, delete the PVCs with the command above. To recover data that
can't be re-attached, don't delete them: take a `VolumeSnapshot` of the PGDATA PVC and
[start a new Instance from it](docs/README.md#start-from-a-volume-snapshot) (this needs a
CSI driver with snapshot support and no separate WAL volume), or mount the volume in a pod and
copy the files.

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
| `19.0` | | `19.0` (`ghcr.io/cloudnative-pg/postgresql:19.0-standard-trixie`) |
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
make generate           # RBAC, provider spec, Helm chart sync, OpenEverest stamp
make run                # run the provider locally against the cluster (without the admission webhook)
make test               # unit tests
make test-integration   # chainsaw suites under test/integration/
make test-e2e-cluster-backup # backup e2e-cluster suite against S3Mock (needs OpenEverest core)
make test-e2e-cluster-backup-volume-snapshot # CSI volumeSnapshot backup suite (needs install-csi-snapshots)
make dev-down
```

To work against a cluster you already have — kind, GKE, a shared OpenEverest Tilt cluster —
skip `make dev-up` and point Tilt at it:

```bash
cp dev/.env.example dev/.env   # set K8S_CONTEXT, and DOCKER_REGISTRY_URL for a remote registry
tilt up -f dev/Tiltfile
```

`make help` lists every target. `make verify` fails when generated files are stale or the chart
is not stamped with the OpenEverest the provider is built against — run `make generate` and
commit the result.

To release, run `make bump VERSION=X.Y.Z`, commit the result through a pull request, merge it,
then tag `vX.Y.Z` on that commit; a pre-release needs its own bump commit. The release workflow
fails before building anything unless the tag matches the committed `appVersion`.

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
