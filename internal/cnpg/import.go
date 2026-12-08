package cnpg

import (
	"fmt"
	"slices"
	"strings"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/openeverest/provider-cloudnative-pg/definition/components"
)

const pathComponentMsg = "cannot contain a path separator or a '..' component"

// ValidateImportBootstrap checks initdb.import and the externalClusters it
// needs. Import type, databases, and roles mirror CloudNativePG's validating
// webhook. The named source.externalCluster must exist (CNPG checks that for
// recovery and pg_basebackup, not for import — import fails at runtime with
// "missing external cluster" otherwise) and must have connectionParameters
// (logical import connects over the network; barman/plugin alone is not enough).
// path is the engine parameters.
func ValidateImportBootstrap(path *field.Path, custom *components.CNPGCustomSpec, hasDataSource bool) field.ErrorList {
	if custom == nil {
		return nil
	}
	var errs field.ErrorList
	imp := importConfiguration(custom)
	externalPath := path.Child("externalClusters")
	if imp == nil {
		if hasDataSource && len(custom.ExternalClusters) > 0 {
			errs = append(errs, field.Invalid(externalPath, field.OmitValueType{},
				"externalClusters and spec.dataSource are mutually exclusive: recovery supplies its own external cluster"))
			return errs
		}
		errs = append(errs, ValidateExternalClusters(externalPath, custom.ExternalClusters)...)
		return errs
	}

	importPath := path.Child("bootstrap", "initdb", "import")
	if hasDataSource {
		errs = append(errs, field.Invalid(importPath, field.OmitValueType{},
			"bootstrap.initdb.import and spec.dataSource are mutually exclusive"))
	}
	if custom.Bootstrap != nil && custom.Bootstrap.VolumeSnapshot != nil {
		errs = append(errs, field.Invalid(importPath, field.OmitValueType{},
			"bootstrap.initdb.import and bootstrap.volumeSnapshot are mutually exclusive"))
	}

	errs = append(errs, ValidateImport(importPath, imp)...)
	errs = append(errs, ValidateExternalClusters(externalPath, custom.ExternalClusters)...)
	errs = append(errs, validateImportSource(importPath, externalPath, imp, custom.ExternalClusters)...)
	return errs
}

func importConfiguration(custom *components.CNPGCustomSpec) *cnpgv1.Import {
	if custom.Bootstrap == nil || custom.Bootstrap.InitDB == nil {
		return nil
	}
	return custom.Bootstrap.InitDB.Import
}

// ValidateImportImmutable checks that bootstrap.initdb.import is unchanged once
// the Cluster exists. Import only runs at bootstrap; rewriting it later would
// have no effect (same create-only rule as bootstrap.volumeSnapshot).
func ValidateImportImmutable(c *controller.Context, custom *components.CNPGCustomSpec) error {
	pg := &cnpgv1.Cluster{}
	err := c.Get(pg, c.Name())
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !equality.Semantic.DeepEqual(importConfiguration(custom), bootstrapImport(pg)) {
		return fmt.Errorf("bootstrap.initdb.import is immutable")
	}
	return nil
}

func bootstrapImport(pg *cnpgv1.Cluster) *cnpgv1.Import {
	if pg.Spec.Bootstrap == nil || pg.Spec.Bootstrap.InitDB == nil {
		return nil
	}
	return pg.Spec.Bootstrap.InitDB.Import
}

// ValidateImport mirrors CloudNativePG's validateImport webhook rules for
// microservice and monolith imports.
func ValidateImport(path *field.Path, importSpec *cnpgv1.Import) field.ErrorList {
	if importSpec == nil {
		return nil
	}
	switch importSpec.Type {
	case cnpgv1.MicroserviceSnapshotType:
		return validateMicroserviceImport(path, importSpec)
	case cnpgv1.MonolithSnapshotType:
		return validateMonolithImport(path, importSpec)
	default:
		return field.ErrorList{field.Invalid(path.Child("type"), importSpec.Type, "Unrecognized import type")}
	}
}

func validateMicroserviceImport(path *field.Path, s *cnpgv1.Import) field.ErrorList {
	var errs field.ErrorList
	if len(s.Databases) != 1 {
		errs = append(errs, field.Invalid(path.Child("databases"), s.Databases,
			"You need to specify a single database for the `microservice` import type"))
	}
	if len(s.Roles) != 0 {
		errs = append(errs, field.Invalid(path.Child("roles"), s.Roles,
			"You cannot specify roles to import for the `microservice` import type"))
	}
	if len(s.Databases) == 1 && strings.Contains(s.Databases[0], "*") {
		errs = append(errs, field.Invalid(path.Child("databases").Index(0), s.Databases[0],
			"You cannot specify any wildcard for the `microservice` import type"))
	}
	return errs
}

func validateMonolithImport(path *field.Path, s *cnpgv1.Import) field.ErrorList {
	var errs field.ErrorList
	if len(s.Databases) < 1 {
		errs = append(errs, field.Invalid(path.Child("databases"), s.Databases,
			"You need to specify at least a database for the `monolith` import type"))
	}
	if len(s.Databases) > 1 && slices.Contains(s.Databases, "*") {
		errs = append(errs, field.Invalid(path.Child("databases"), s.Databases,
			"Wildcard import cannot be used along other database names"))
	}
	if len(s.Roles) > 1 && slices.Contains(s.Roles, "*") {
		errs = append(errs, field.Invalid(path.Child("roles"), s.Roles,
			"Wildcard import cannot be used along other role names"))
	}
	if len(s.PostImportApplicationSQL) > 0 {
		errs = append(errs, field.Invalid(path.Child("postImportApplicationSQL"), s.PostImportApplicationSQL,
			"postImportApplicationSQL is not allowed for the `monolith` import type"))
	}
	return errs
}

func validateImportSource(importPath, externalPath *field.Path, importSpec *cnpgv1.Import, externalClusters []cnpgv1.ExternalCluster) field.ErrorList {
	name := importSpec.Source.ExternalCluster
	sourcePath := importPath.Child("source", "externalCluster")
	if name == "" {
		return field.ErrorList{field.Required(sourcePath, "the name of the externalCluster used for import")}
	}
	for i := range externalClusters {
		if externalClusters[i].Name != name {
			continue
		}
		// Logical import uses libpq connectionParameters; Barman/plugin alone
		// is enough for CNPG's generic externalClusters check but not for import.
		if len(externalClusters[i].ConnectionParameters) == 0 {
			return field.ErrorList{field.Required(externalPath.Index(i).Child("connectionParameters"),
				"connectionParameters are required for bootstrap.initdb.import (logical import connects over the network)")}
		}
		return nil
	}
	return field.ErrorList{field.Invalid(sourcePath, name, fmt.Sprintf("External cluster %v not found", name))}
}

// ValidateExternalClusters mirrors CloudNativePG's validateExternalClusters
// webhook: unique names, a connection source, and safe path components for the
// name and SSL Secret selectors.
func ValidateExternalClusters(path *field.Path, externalClusters []cnpgv1.ExternalCluster) field.ErrorList {
	var errs field.ErrorList
	names := make(map[string]struct{}, len(externalClusters))
	for i := range externalClusters {
		ecPath := path.Index(i)
		errs = append(errs, validateExternalCluster(ecPath, &externalClusters[i])...)
		names[externalClusters[i].Name] = struct{}{}
	}
	if len(names) != len(externalClusters) {
		errs = append(errs, field.Invalid(path, field.OmitValueType{},
			"the list of external clusters contains duplicate values"))
	}
	return errs
}

func validateExternalCluster(path *field.Path, externalCluster *cnpgv1.ExternalCluster) field.ErrorList {
	var errs field.ErrorList
	if externalCluster.ConnectionParameters == nil &&
		externalCluster.BarmanObjectStore == nil &&
		externalCluster.PluginConfiguration == nil {
		errs = append(errs, field.Required(path,
			"one of connectionParameters, plugin and barmanObjectStore is required"))
	}
	if isUnsafePathComponent(externalCluster.Name) {
		errs = append(errs, field.Invalid(path.Child("name"), externalCluster.Name, pathComponentMsg))
	}
	for _, s := range []struct {
		name     string
		selector *corev1.SecretKeySelector
	}{
		{"sslCert", externalCluster.SSLCert},
		{"sslKey", externalCluster.SSLKey},
		{"sslRootCert", externalCluster.SSLRootCert},
	} {
		if s.selector == nil {
			continue
		}
		if isUnsafePathComponent(s.selector.Name) {
			errs = append(errs, field.Invalid(path.Child(s.name, "name"), s.selector.Name, pathComponentMsg))
		}
		if isUnsafePathComponent(s.selector.Key) {
			errs = append(errs, field.Invalid(path.Child(s.name, "key"), s.selector.Key, pathComponentMsg))
		}
	}
	return errs
}

// isUnsafePathComponent reports whether a value would escape a directory join,
// matching CloudNativePG's webhook rule for external cluster names and SSL
// Secret selectors.
func isUnsafePathComponent(value string) bool {
	return value == "." || value == ".." || strings.ContainsAny(value, `/\`)
}
