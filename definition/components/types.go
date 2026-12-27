// Package components contains custom spec types for provider component types.
//
// Each struct here corresponds to a component type defined in versions.yaml
// and is converted to an OpenAPI schema during generation.
// Add fields when a component type needs custom configuration beyond
// what the base Instance spec provides.
//
// +k8s:openapi-gen=true
package components

import (
	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1 "k8s.io/api/core/v1"
)

// CNPGCustomSpec defines custom configuration for postgresql components.
// Add fields here when the postgresql component type needs custom configuration
// beyond what the base Instance spec provides.
type CNPGCustomSpec struct {
	// StorageReclaimPolicy controls what happens to the data volumes (PGDATA,
	// WAL and tablespaces) when the Instance is deleted. Delete (the default)
	// removes them with the Instance; Retain keeps them, to be used again by an
	// Instance of the same name and namespace. Scaling down removes the volumes
	// of the removed replicas either way.
	// +kubebuilder:validation:Enum=Retain;Delete
	StorageReclaimPolicy string `json:"storageReclaimPolicy,omitempty"`

	// PriorityClassName sets the Kubernetes PriorityClass of the instance pods.
	// The PriorityClass must exist; changing it rolls the instance pods.
	PriorityClassName string `json:"priorityClassName,omitempty"`

	// PgHBA declares which clients may connect to which databases as which
	// users: pg_hba.conf records, one per line, such as
	//
	//   hostssl orders orders_app 10.0.0.0/8 scram-sha-256
	//   host    orders all        all        reject
	//
	// Blank lines and # comments are ignored. Records are checked in order,
	// after the operator's own rules (replication, pooler, metrics) and before
	// the default rule that lets every user in with a password, so end with a
	// reject record to allow only what is listed. Records may be host, hostssl
	// or hostnossl with the methods scram-sha-256, md5, cert, ldap, radius or
	// reject; trust is not allowed. Cannot be combined with postgresql.pg_hba.
	// Applied by CNPG with a configuration reload, no restart.
	PgHBA string `json:"pgHBA,omitempty"`

	// Configuration sets PostgreSQL parameters in postgresql.conf syntax, one
	// per line, such as
	//
	//   max_connections = 200
	//   shared_buffers = '512MB'
	//
	// The "=" is optional, blank lines and # comments are ignored, and values
	// with blanks are single-quoted. The parameters are added to
	// postgresql.parameters; a parameter cannot be set in both, nor twice.
	// Parameters CloudNativePG manages itself (port, archive_mode, ssl, ...)
	// are refused. CNPG reloads PostgreSQL, or restarts the instances for
	// parameters that need it.
	Configuration string `json:"configuration,omitempty"`

	// WALStorage provisions a separate WAL PVC per PostgreSQL instance using
	// CNPG's native storage configuration. Once enabled it cannot be removed.
	WALStorage *cnpgv1.StorageConfiguration `json:"walStorage,omitempty"`

	// ResizeInUseVolumes lets CNPG grow the data volumes of running instances
	// when the engine's storage size increases; the StorageClass must allow
	// volume expansion. Unset keeps CNPG's default, true.
	ResizeInUseVolumes *bool `json:"resizeInUseVolumes,omitempty"`

	// PVCTemplate is the template of the data volumes' PersistentVolumeClaims
	// (CNPG storage.pvcTemplate), for settings the Instance doesn't have, such
	// as accessModes or volumeAttributesClassName. The engine's storage size
	// and storageClass take precedence over the template's.
	PersistentVolumeClaimTemplate *corev1.PersistentVolumeClaimSpec `json:"pvcTemplate,omitempty"`

	// Affinity is CNPG's scheduling configuration of the instance pods:
	// anti-affinity between instances, node selector, tolerations and
	// additional affinity rules. Cannot be combined with the engine's
	// schedulingPolicy affinity, nodeSelector or tolerations, which also set it,
	// or with strictZoneAntiAffinity.
	Affinity *cnpgv1.AffinityConfiguration `json:"affinity,omitempty"`

	// StrictZoneAntiAffinity requires each instance in a different availability
	// zone (topology.kubernetes.io/zone) via CNPG's generated pod anti-affinity.
	// Off by default: with fewer zones than replicas, pods stay Pending. Cannot
	// be combined with affinity, or with schedulingPolicy affinity, nodeSelector
	// or tolerations (those disable CNPG's generated anti-affinity). Changing it
	// rolls the instance pods.
	StrictZoneAntiAffinity bool `json:"strictZoneAntiAffinity,omitempty"`

	// PostgreSQL is CNPG's PostgreSQL configuration: parameters
	// (postgresql.conf), pg_hba and pg_ident records, synchronous
	// replication, shared_preload_libraries, LDAP and more. CNPG manages a
	// fixed set of parameters itself and rejects them here. The provider adds
	// the parameters of configuration, the records of spec.parameters.tls.mode
	// and pgHBA, the parameters and libraries of enabled extensions and
	// replication slot settings. pg_hba cannot be combined with pgHBA. CNPG
	// reloads PostgreSQL, or restarts the instances for parameters that need
	// it.
	PostgresConfiguration *cnpgv1.PostgresConfiguration `json:"postgresql,omitempty"`

	// Managed is CNPG's declarative management of PostgreSQL roles
	// (managed.roles) and of the instance's Services (managed.services). The
	// Instance is Provisioning until CNPG has reconciled every role, and
	// Failed while one cannot be.
	Managed *cnpgv1.ManagedConfiguration `json:"managed,omitempty"`

	// Bootstrap sets how a new instance is initialized. Only read at
	// creation, and ignored when the Instance restores a backup
	// (spec.dataSource).
	Bootstrap *BootstrapConfiguration `json:"bootstrap,omitempty"`

	// ExternalClusters lists PostgreSQL servers this instance can reach as
	// sources. Required when bootstrap.initdb.import is set: the import's
	// source.externalCluster must name an entry here with connectionParameters
	// (logical import connects over the network) and usually a password Secret.
	// Ignored when the Instance restores a backup (spec.dataSource), which
	// supplies its own external cluster for recovery.
	ExternalClusters []cnpgv1.ExternalCluster `json:"externalClusters,omitempty"`

	// Monitoring configures CNPG's metrics exporter on port 9187 of every
	// instance pod: custom queries, the default queries, TLS and relabeling.
	// The provider adds the queries of pg_stat_statements when that extension
	// is enabled. To have the Prometheus Operator scrape the instance, use
	// spec.topology.parameters.monitoring.prometheus instead of the deprecated
	// enablePodMonitor, which cannot be combined with it.
	Monitoring *cnpgv1.MonitoringConfiguration `json:"monitoring,omitempty"`

	// ReplicationSlots configures CNPG replication slots: the physical slots of
	// the HA standbys, synchronization of user-defined physical slots to the
	// standbys, and failover of logical decoding slots
	// (highAvailability.synchronizeLogicalDecoding). With synchronizeLogicalDecoding
	// on PostgreSQL 17+, the provider turns on hot_standby_feedback and
	// sync_replication_slots unless they are set explicitly.
	// highAvailability.slotPrefix cannot change while HA slots are enabled.
	ReplicationSlots *cnpgv1.ReplicationSlotsConfiguration `json:"replicationSlots,omitempty"`

	// Extensions configures first-class PostgreSQL extensions managed by this provider.
	Extensions *ExtensionsSpec `json:"extensions,omitempty"`
}

// ExtensionsSpec lists optional extensions the provider can install and enable.
// Image-volume extensions are mounted from the images in the provider's
// extensions ClusterImageCatalog (Helm values extensionCatalog) and need
// PostgreSQL 18 or later plus Kubernetes ImageVolume support (1.35+, or 1.33/1.34 with
// the ImageVolume feature gate); adding one rolls the instance pods.
type ExtensionsSpec struct {
	// Custom adds image-volume extensions without requiring a provider release.
	// An entry with image.reference mounts that image directly; otherwise the
	// provider resolves name from the configured ClusterImageCatalog.
	Custom []CustomExtension `json:"custom,omitempty"`

	// TimescaleDB (image volume, Apache-2.0 edition) runs CREATE EXTENSION
	// timescaledb in the application database. Cannot be turned off once enabled.
	TimescaleDB *ExtensionToggle `json:"timescaledb,omitempty"`

	// TimescaleDBCommunity (image volume, Community Edition) is TimescaleDB with
	// the Timescale License (TSL) components such as compression and continuous
	// aggregates. The TSL is not open source: it allows internal use but
	// prohibits offering TimescaleDB to third parties as a database service.
	// Requires PostgreSQL 18.6 or 18.7 (each has its own build matched to the
	// database version); cannot be combined with timescaledb. Can
	// only be enabled at creation; cannot be turned off.
	TimescaleDBCommunity *ExtensionToggle `json:"timescaledbCommunity,omitempty"`

	// PgVector runs CREATE EXTENSION vector in the application database. It ships
	// in the CloudNativePG standard images (PostgreSQL 14+), so no image change or
	// restart is needed. Cannot be turned off once enabled.
	PgVector *ExtensionToggle `json:"pgvector,omitempty"`

	// PgAudit enables audit logging. It ships in the standard images; the operator
	// preloads and creates it in every database while a pgaudit.* parameter is
	// set, so the provider defaults pgaudit.log to "ddl, role". Can be turned off.
	PgAudit *ExtensionToggle `json:"pgaudit,omitempty"`

	// PgStatStatements tracks planning and execution statistics of all SQL
	// statements (pg_stat_statements) and exports the top statements as
	// metrics. It ships in the standard images; the operator preloads and
	// creates it in every database while a pg_stat_statements.* parameter is
	// set, so the provider defaults pg_stat_statements.track to "top". Enabled
	// by default on new instances; instances created without it keep it off
	// until it is enabled. Turning it on or off restarts the instances.
	PgStatStatements *ExtensionToggle `json:"pgStatStatements,omitempty"`

	// PostGIS (image volume) runs CREATE EXTENSION postgis in the application
	// database. Cannot be turned off once enabled.
	PostGIS *ExtensionToggle `json:"postgis,omitempty"`

	// PgRouting (image volume) runs CREATE EXTENSION pgrouting in the application
	// database. Requires postgis. Cannot be turned off once enabled.
	PgRouting *ExtensionToggle `json:"pgrouting,omitempty"`

	// PgIVM (image volume) preloads pg_ivm and runs CREATE EXTENSION pg_ivm in the
	// application database. Cannot be turned off once enabled.
	PgIVM *ExtensionToggle `json:"pgivm,omitempty"`

	// Wal2JSON (image volume) makes the wal2json logical decoding output plugin
	// available to replication slots. There is no CREATE EXTENSION.
	Wal2JSON *ExtensionToggle `json:"wal2json,omitempty"`

	// AGE (image volume, Apache AGE graph database) preloads age, runs CREATE
	// EXTENSION age in the application database and grants its owner USAGE on
	// ag_catalog. Can only be enabled at creation; cannot be turned off.
	AGE *ExtensionToggle `json:"age,omitempty"`

	// PgCron (image volume) preloads pg_cron, sets cron.database_name to the
	// application database and cron.use_background_workers to on, runs CREATE
	// EXTENSION pg_cron there and grants its owner USAGE on the cron schema, so
	// the owner can schedule jobs. Jobs run on the primary only. Can only be
	// enabled at creation; cannot be turned off.
	PgCron *ExtensionToggle `json:"pgcron,omitempty"`

	// PgRepack (image volume) runs CREATE EXTENSION pg_repack in the
	// application database. The pg_repack client is in the instance pods at
	// /extensions/pg-repack/bin/pg_repack and runs as the superuser. Cannot be
	// turned off once enabled.
	PgRepack *ExtensionToggle `json:"pgrepack,omitempty"`

	// PgPartman (image volume) preloads the pg_partman background worker, runs
	// CREATE EXTENSION pg_partman in the partman schema of the application
	// database and grants its owner the privileges to manage partitions. The
	// worker runs maintenance for that database as the owner
	// (pg_partman_bgw.dbname and pg_partman_bgw.role), on the primary only.
	// Requires PostgreSQL 18.7 or later. Can only be enabled at creation; cannot be
	// turned off.
	PgPartman *ExtensionToggle `json:"pgpartman,omitempty"`

	// PgDuckDB (image volume) preloads pg_duckdb, which runs analytical
	// queries in the embedded DuckDB engine and reads Parquet, CSV and JSON
	// from object storage, and runs CREATE EXTENSION pg_duckdb in the
	// application database. Only superusers and members of
	// duckdb.postgres_role can run queries in DuckDB; the provider defaults
	// it to the application owner. Requires PostgreSQL 18.7+. Can only be
	// enabled at creation; cannot be turned off.
	PgDuckDB *ExtensionToggle `json:"pgduckdb,omitempty"`

	// HLL provides HyperLogLog sketching data types for approximate distinct
	// counts. Requires PostgreSQL 18.7+. Cannot be turned off once enabled.
	HLL *ExtensionToggle `json:"hll,omitempty"`

	// HypoPG creates hypothetical indexes for EXPLAIN planning. Requires
	// PostgreSQL 18.7+. Cannot be turned off once enabled.
	HypoPG *ExtensionToggle `json:"hypopg,omitempty"`

	// PgUUIDv7 provides functions for UUIDv7 values. Requires PostgreSQL
	// 18.7+. Cannot be turned off once enabled.
	PgUUIDv7 *ExtensionToggle `json:"pguuidv7,omitempty"`

	// ExtraWindowFunctions adds window functions that skip null values.
	// Requires PostgreSQL 18.7+. Cannot be turned off once enabled.
	ExtraWindowFunctions *ExtensionToggle `json:"extraWindowFunctions,omitempty"`

	// FirstLastAgg adds first() and last() ordered aggregates. Requires
	// PostgreSQL 18.7+. Cannot be turned off once enabled.
	FirstLastAgg *ExtensionToggle `json:"firstLastAgg,omitempty"`

	// IP4R provides IPv4 and IPv6 range types. Requires PostgreSQL 18.7+.
	// Cannot be turned off once enabled.
	IP4R *ExtensionToggle `json:"ip4r,omitempty"`

	// RoaringBitmap provides compressed integer sets. Requires PostgreSQL
	// 18.7+. Cannot be turned off once enabled.
	RoaringBitmap *ExtensionToggle `json:"roaringbitmap,omitempty"`

	// PgTAP provides SQL-based database testing. Requires PostgreSQL 18.7+.
	// Cannot be turned off once enabled.
	PgTAP *ExtensionToggle `json:"pgtap,omitempty"`

	// PgDirtyRead allows reading dead tuple versions. Requires PostgreSQL
	// 18.7+. Cannot be turned off once enabled.
	PgDirtyRead *ExtensionToggle `json:"pgdirtyread,omitempty"`

	// Q3C provides spherical coordinate indexes for sky-survey data. Requires
	// PostgreSQL 18.7+. Cannot be turned off once enabled.
	Q3C *ExtensionToggle `json:"q3c,omitempty"`

	// ASN1OID adds an ASN.1 object identifier type. Requires PostgreSQL 18.7+.
	ASN1OID *ExtensionToggle `json:"asn1oid,omitempty"`

	// DebVersion adds Debian package version values. Requires PostgreSQL 18.7+.
	DebVersion *ExtensionToggle `json:"debversion,omitempty"`

	// Numeral adds word and Roman numeral types. Requires PostgreSQL 18.7+.
	Numeral *ExtensionToggle `json:"numeral,omitempty"`

	// Rational adds exact rational-number values. Requires PostgreSQL 18.7+.
	Rational *ExtensionToggle `json:"rational,omitempty"`

	// TDigest provides approximate quantile aggregates. Requires PostgreSQL 18.7+.
	TDigest *ExtensionToggle `json:"tdigest,omitempty"`

	// Timestamp9 provides nanosecond timestamp values. Requires PostgreSQL 18.7+.
	Timestamp9 *ExtensionToggle `json:"timestamp9,omitempty"`

	// Unit provides SI units and conversions. Requires PostgreSQL 18.7+.
	Unit *ExtensionToggle `json:"unit,omitempty"`

	// TableLog records table changes for point-in-time inspection. Requires
	// PostgreSQL 18.7+.
	TableLog *ExtensionToggle `json:"tablelog,omitempty"`

	PgJSONSchema *ExtensionToggle `json:"pgjsonschema,omitempty"`
	PgCSV        *ExtensionToggle `json:"pgcsv,omitempty"`
	Prefix       *ExtensionToggle `json:"prefix,omitempty"`
	ToastInfo    *ExtensionToggle `json:"toastinfo,omitempty"`
	// DocumentDB provides BSON documents and MongoDB-compatible data APIs.
	// Requires PostgreSQL 18.7+ and automatically enables its image and SQL
	// dependencies.
	DocumentDB *ExtensionToggle `json:"documentdb,omitempty"`
}

// CustomExtension configures a catalog-backed or direct image-volume extension.
// SQLName is optional for images that provide plugins or client tools only.
type CustomExtension struct {
	// Name is the extension image/configuration name in the CNPG Cluster.
	Name string `json:"name"`
	// Image mounts this OCI image directly instead of resolving Name from the
	// provider's ClusterImageCatalog.
	Image *corev1.ImageVolumeSource `json:"image,omitempty"`
	// SQLName runs CREATE EXTENSION with this name in the application database.
	// Empty mounts the image without creating a SQL extension.
	SQLName string `json:"sqlName,omitempty"`
	// SQLVersion selects the extension control-file version.
	SQLVersion string `json:"sqlVersion,omitempty"`
	// SQLSchema is the optional schema passed to CREATE EXTENSION.
	SQLSchema string `json:"sqlSchema,omitempty"`
	// PreloadLibraries lists libraries appended to shared_preload_libraries.
	PreloadLibraries []string `json:"preloadLibraries,omitempty"`
	// ExtensionControlPath adds directories to extension_control_path.
	ExtensionControlPath []string `json:"extension_control_path,omitempty"`
	// DynamicLibraryPath adds directories to dynamic_library_path.
	DynamicLibraryPath []string `json:"dynamic_library_path,omitempty"`
	// LDLibraryPath adds directories to ld_library_path.
	LDLibraryPath []string `json:"ld_library_path,omitempty"`
	// BinPath adds directories to the PostgreSQL process PATH.
	BinPath []string `json:"bin_path,omitempty"`
	// Env adds environment variables to the PostgreSQL process.
	Env []cnpgv1.ExtensionEnvVar `json:"env,omitempty"`
}

// ExtensionToggle switches a first-class extension on.
type ExtensionToggle struct {
	// Enabled turns the extension on. Whether it can be turned off again,
	// or only enabled at creation, depends on the extension.
	Enabled bool `json:"enabled"`
}

// BootstrapConfiguration sets how a new instance is initialized: an empty
// database (initdb), a logical import into that database, or a VolumeSnapshot
// of another instance.
type BootstrapConfiguration struct {
	// InitDB is CNPG's initdb bootstrap: the application database and its
	// owner (both CNPG's default, app, when unset; set both or neither), the
	// Secret with the owner's password, locale and encoding, SQL to run
	// after initialization, and optional import of databases from an
	// externalClusters entry (initdb.import). Import is only applied at
	// creation and cannot change once the Cluster exists.
	InitDB *cnpgv1.BootstrapInitDB `json:"initdb,omitempty"`
	// VolumeSnapshot starts the instance from a VolumeSnapshot of another
	// instance's data volume, in the same namespace, instead of an empty
	// database. The snapshot must hold PGDATA and its WAL (no walStorage) and
	// can be crash-consistent: PostgreSQL recovers it from its own pg_wal, as
	// after a crash. On storage whose snapshots are copy-on-write clones, such
	// as ZFS, the instance starts in seconds whatever the size. Only read at
	// creation; initdb's database and owner name the existing application
	// database and owner. Mutually exclusive with initdb.import.
	VolumeSnapshot *VolumeSnapshotSource `json:"volumeSnapshot,omitempty"`
}

// VolumeSnapshotSource names a VolumeSnapshot in the Instance's namespace.
type VolumeSnapshotSource struct {
	// Name of the VolumeSnapshot.
	Name string `json:"name"`
}

// PgBouncerParameters is the proxy component's configuration.
// The provider always creates a Pooler of type rw. With ReadOnly it also
// creates one of type ro. Instance count and pod resources come from the
// component's replicas and resources and apply to each Pooler.
type PgBouncerParameters struct {
	// PoolMode is the PgBouncer pool mode. CloudNativePG accepts session and
	// transaction. Empty selects the operator default, session.
	PoolMode string `json:"poolMode,omitempty"`

	// ReadOnly also creates a CloudNativePG Pooler of type ro that forwards to
	// the replicas. host-ro in the connection Secret then points at that
	// Pooler's Service. Requires at least two engine replicas, because the
	// cluster's -ro Service has no endpoints with a single instance.
	ReadOnly bool `json:"readOnly,omitempty"`
}
