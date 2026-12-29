package common

const (
	PostgresDefaultVersion = "18.7"

	// DefaultExtensionCatalog is the extensions ClusterImageCatalog rendered by
	// the Helm chart, unless EXTENSION_CATALOG names another one.
	DefaultExtensionCatalog = "provider-cloudnative-pg-extensions"

	// StorageReclaimPolicyRetain keeps the data volumes when the Instance is
	// deleted; StorageReclaimPolicyDelete removes them with it.
	StorageReclaimPolicyRetain = "Retain"
	StorageReclaimPolicyDelete = "Delete"

	// AnnotationPostgresMajor records on a retained volume the PostgreSQL major
	// version of its data.
	AnnotationPostgresMajor = "cloudnative-pg.providers.openeverest.io/postgres-major"
)
