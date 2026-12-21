package provider

// Run `make manifests` to regenerate config/rbac/role.yaml from these markers.
// This file contains kubebuilder RBAC markers for controller-gen.
// See: https://book.kubebuilder.io/reference/markers/rbac

// Base RBAC (required by all providers):
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances/finalizers,verbs=update
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers,verbs=get;list;watch
// Startup gate for builds against an unreleased OpenEverest (provider-runtime):
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,resourceNames=providers.core.openeverest.io,verbs=get
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers/status,resourceNames=provider-cloudnative-pg,verbs=patch
// +kubebuilder:rbac:groups=snapshot.storage.k8s.io,resources=volumesnapshots,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups=snapshot.storage.k8s.io,resources=volumesnapshotclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// A new build stays unready until the installed OpenEverest supports it: the
// runtime reads the versions OpenEverest supports on the Provider CRD, then
// records the version it was built for on its Provider's status. Keep
// resourceNames in sync with common.ProviderName.
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,resourceNames=providers.core.openeverest.io,verbs=get
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers/status,resourceNames=provider-cloudnative-pg,verbs=patch

// =============================================================================
// OPENEVEREST BACKUP RESOURCES
// =============================================================================
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backups,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backups/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backups/finalizers,verbs=update
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupclasses;backupstorageclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupclasses/status,verbs=patch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupstorages,verbs=get;list;watch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=restores,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=restores/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupimports,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupimports/status,verbs=get;update;patch

// =============================================================================
// PROVIDER-SPECIFIC RBAC — Add markers for your operator's resources.
// =============================================================================

// CloudNativePG Pooler CRs (PgBouncer in front of the primary):
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=poolers,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=poolers/status,verbs=get

// CloudNativePG Cluster CRs:
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=clusters,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=clusters/status,verbs=get

// Volumes retained after the Instance is deleted:
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;patch

// CloudNativePG Database CRs (declarative CREATE EXTENSION for first-class extensions):
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=databases,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=databases/status,verbs=get

// CloudNativePG ClusterImageCatalogs (extension images of the first-class extensions):
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=clusterimagecatalogs,verbs=get;list;watch

// CloudNativePG Backup CRs (ProviderManaged backup/restore via Barman Cloud Plugin):
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=backups,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=backups/status,verbs=get
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=scheduledbackups,verbs=get;list;watch;create;update;patch;delete

// Barman Cloud Plugin ObjectStore CRs (one per Instance and BackupStorage, and
// one per Instance restoring from a backup):
// +kubebuilder:rbac:groups=barmancloud.cnpg.io,resources=objectstores,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=barmancloud.cnpg.io,resources=objectstores/status,verbs=get

// Jobs used to delete individual Barman Cloud backups:
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create

// Secrets (CNPG credentials in Status(), connection secret in provider-runtime):
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete

// cert-manager Certificates of tls.issuer, read uncached:
// +kubebuilder:rbac:groups=cert-manager.io,resources=certificates,verbs=get;create;update;patch
// The issuer of tls.issuer, read to tell why a Certificate is not issued:
// +kubebuilder:rbac:groups=cert-manager.io,resources=issuers;clusterissuers,verbs=get

// Pods (the runtime counts labelled component pods into Instance status.components):
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch

// Managed exposure Services (engine.service LoadBalancer / NodePort):
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch

// PgBouncer Deployments the operator creates for a Pooler (readiness in Status()):
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch

// Monitoring contract: the runtime watches the Instances' bindings and the
// destinations and classes they reference, and reads the kube-system
// namespace UID that identifies the cluster in the published sources.
// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringclasses;monitoringdestinations;monitoringbindings,verbs=get;list;watch
// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringbindings/status,verbs=patch
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get

// The PodMonitor earlier releases created, deleted on upgrade:
// +kubebuilder:rbac:groups=monitoring.coreos.com,resources=podmonitors,verbs=delete

// ConfigMaps with the exporter queries for pg_stat_statements:
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;create;update;patch;delete

// Examples for other resources:
//
//   - Access Kubernetes core resources:
//   // +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch
//
//   - Access PVCs (if managing storage):
//   // +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
