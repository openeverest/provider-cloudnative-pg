package cnpg

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/provider-cloudnative-pg/definition/components"
	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

// Image volumes need extension_control_path, added in PostgreSQL 18.
const imageVolumeMinPostgresMajor = 18

// SQLVersionAnnotationPrefix keys, on the extensions ClusterImageCatalog, the
// CREATE EXTENSION version of each image as <prefix><major>.<extension name>;
// ExtensionConfiguration has no field for it.
const SQLVersionAnnotationPrefix = "sql-version.extensions.openeverest.io/"

// A catalog entry can be limited to a range of PostgreSQL releases, so several
// builds of one extension can coexist for a major (a minor release can break
// the extension ABI, as 18.7 did). The annotations, keyed like the SQL
// version, hold the extension the entry provides when its name differs, and
// the inclusive minimum and exclusive maximum PostgreSQL release (major.minor).
const (
	ExtensionAnnotationPrefix    = "extension.extensions.openeverest.io/"
	SourceAnnotationPrefix       = "source.extensions.openeverest.io/"
	SupportLevelAnnotationPrefix = "support-level.extensions.openeverest.io/"
	MinVersionAnnotationPrefix   = "min-version.extensions.openeverest.io/"
	MaxVersionAnnotationPrefix   = "max-version.extensions.openeverest.io/"
)

// postgresSuperuser is the superuser CloudNativePG runs initdb and the Database
// controller as (not configurable), so it owns the schemas CREATE EXTENSION makes.
const postgresSuperuser = "postgres"

// extension is a first-class toggle under parameters.extensions. Image-volume
// extensions are resolved by name from the extensions ClusterImageCatalog
// rendered by the Helm chart (values extensionCatalog), so admins can change
// or mirror images without upgrading the provider.
type extension struct {
	field  string
	toggle func(*components.ExtensionsSpec) *components.ExtensionToggle
	// catalogEntry names the image-volume entry in the extensions catalog (e.g.
	// timescaledb-oss); empty when the standard operand images already ship the
	// extension.
	catalogEntry             string
	additionalCatalogEntries []string
	// sqlExtension is the CREATE EXTENSION name in the application database (e.g.
	// timescaledb); empty when there is no CREATE EXTENSION or the operator
	// manages it.
	sqlExtension string
	// sqlSchema is the schema the extension is created in; empty for the
	// extension's own or the default schema.
	sqlSchema     string
	sqlExtensions []extensionSQL
	// minPostgresVersion is the oldest PostgreSQL release (major.minor) the
	// extension image runs on, when its binaries need a newer minor than the
	// image-volume major alone guarantees.
	minPostgresVersion string
	// maxPostgresVersion is the first unsupported release (exclusive), used
	// for images compiled for an exact PostgreSQL minor range.
	maxPostgresVersion string
	preloadLibraries   []string
	// defaultParameters apply unless set in parameters.postgresql.parameters.
	defaultParameters map[string]string
	// databaseParameters name parameters that must hold the application
	// database name; they default to it and other values are rejected.
	databaseParameters []string
	// ownerParameters name parameters that default to the application
	// database owner.
	ownerParameters []string
	requires        []string
	// outputPlugin is the logical decoding output plugin the extension provides.
	outputPlugin string
	// conflicts lists extensions that cannot be enabled together with this
	// one, such as the two TimescaleDB editions, which create the same SQL
	// extension from different images.
	conflicts []string
	// bootstrapSQL statements run as the superuser in the application database
	// at initdb, so such extensions can only be enabled when the instance is
	// created.
	bootstrapSQL func(owner string) []string
}

type extensionSQL struct {
	name         string
	catalogEntry string
	schema       string
	version      string
}

// Ordered so that dependencies are created first (postgis before pgrouting).
var firstClassExtensions = []extension{
	{
		field:              "timescaledb",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.TimescaleDB },
		catalogEntry:       "timescaledb-oss",
		sqlExtension:       "timescaledb",
		minPostgresVersion: "18.6",
		maxPostgresVersion: "18.8",
		preloadLibraries:   []string{"timescaledb"},
		conflicts:          []string{"timescaledbCommunity"},
		// From the upstream timescaledb-oss Cluster example.
		defaultParameters: map[string]string{
			"timescaledb.telemetry_level": "off",
			"max_locks_per_transaction":   "128",
		},
	},
	{
		field:        "timescaledbCommunity",
		toggle:       func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.TimescaleDBCommunity },
		catalogEntry: "timescaledb",
		sqlExtension: "timescaledb",
		// Timescale builds the TSL library against the latest minor; 2.30+
		// calls visibilitymap_clear_locked, which PostgreSQL added in 18.6.
		minPostgresVersion: "18.6",
		maxPostgresVersion: "18.8",
		preloadLibraries:   []string{"timescaledb"},
		conflicts:          []string{"timescaledb"},
		defaultParameters: map[string]string{
			"timescaledb.telemetry_level": "off",
			"max_locks_per_transaction":   "128",
		},
	},
	{
		field:        "postgis",
		toggle:       func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PostGIS },
		catalogEntry: "postgis",
		sqlExtension: "postgis",
	},
	{
		field:        "pgrouting",
		toggle:       func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgRouting },
		catalogEntry: "pgrouting",
		sqlExtension: "pgrouting",
		requires:     []string{"postgis"},
	},
	{
		field:        "pgvector",
		toggle:       func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgVector },
		sqlExtension: "vector",
	},
	{
		field:            "pgivm",
		toggle:           func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgIVM },
		catalogEntry:     "pg-ivm",
		sqlExtension:     "pg_ivm",
		preloadLibraries: []string{"pg_ivm"},
	},
	{
		// The operator preloads pgaudit and creates it in every database while a
		// pgaudit.* parameter is set, and drops it otherwise, so it must not be
		// created through the Database resource.
		field:             "pgaudit",
		toggle:            func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgAudit },
		defaultParameters: map[string]string{"pgaudit.log": "ddl, role"},
	},
	{
		// Like pgaudit, managed by the operator through any
		// pg_stat_statements.* parameter. track = top is the PostgreSQL default.
		field:             "pgStatStatements",
		toggle:            func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgStatStatements },
		defaultParameters: map[string]string{pgStatStatementsParameterPrefix + "track": "top"},
	},
	{
		field:        "wal2json",
		toggle:       func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.Wal2JSON },
		catalogEntry: "wal2json",
		outputPlugin: "wal2json",
	},
	{
		field:              "age",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.AGE },
		catalogEntry:       "age",
		sqlExtension:       "age",
		maxPostgresVersion: "19.0",
		// Non-superusers cannot LOAD it from an image volume (only $libdir/plugins).
		preloadLibraries: []string{"age"},
		// CREATE EXTENSION creates ag_catalog as the superuser, and AGE refuses a
		// pre-created one.
		bootstrapSQL: grantOwnerUsageOnSuperuserSchemas,
	},
	{
		field:            "pgcron",
		toggle:           func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgCron },
		catalogEntry:     "pg-cron",
		sqlExtension:     "pg_cron",
		preloadLibraries: []string{"pg_cron"},
		// pg_cron only runs jobs in the database it is created in.
		databaseParameters: []string{"cron.database_name"},
		// Without background workers pg_cron opens libpq connections to
		// localhost, which the CloudNativePG pg_hba rules reject without a password.
		defaultParameters: map[string]string{"cron.use_background_workers": "on"},
		// CREATE EXTENSION creates the cron schema as the superuser, and pg_cron
		// refuses a pre-created one.
		bootstrapSQL: grantOwnerUsageOnSuperuserSchemas,
	},
	{
		field:        "pgrepack",
		toggle:       func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgRepack },
		catalogEntry: "pg-repack",
		sqlExtension: "pg_repack",
	},
	{
		field:              "pgpartman",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgPartman },
		catalogEntry:       "pg-partman",
		sqlExtension:       "pg_partman",
		sqlSchema:          partmanSchema,
		minPostgresVersion: "18.7",
		// The background worker that runs partition maintenance.
		preloadLibraries: []string{"pg_partman_bgw"},
		// It only maintains the databases named here.
		databaseParameters: []string{"pg_partman_bgw.dbname"},
		// Its default role (partman_maintainer) does not exist. As the owner it
		// needs no superuser, and the partitions it creates belong to the owner.
		ownerParameters: []string{"pg_partman_bgw.role"},
		bootstrapSQL:    grantOwnerPartman,
	},
	{
		field:              "pgduckdb",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgDuckDB },
		catalogEntry:       "pg-duckdb",
		sqlExtension:       "pg_duckdb",
		minPostgresVersion: "18.7",
		preloadLibraries:   []string{"pg_duckdb"},
		// Only superusers and members of this role can run queries in DuckDB.
		ownerParameters: []string{"duckdb.postgres_role"},
	},
	{
		field:              "hll",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.HLL },
		catalogEntry:       "hll",
		sqlExtension:       "hll",
		minPostgresVersion: "18.7",
	},
	{
		field:              "hypopg",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.HypoPG },
		catalogEntry:       "hypopg",
		sqlExtension:       "hypopg",
		minPostgresVersion: "18.7",
	},
	{
		field:              "pguuidv7",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgUUIDv7 },
		catalogEntry:       "pg-uuidv7",
		sqlExtension:       "pg_uuidv7",
		minPostgresVersion: "18.7",
	},
	{
		field:              "extraWindowFunctions",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.ExtraWindowFunctions },
		catalogEntry:       "extra-window-functions",
		sqlExtension:       "extra_window_functions",
		minPostgresVersion: "18.7",
	},
	{
		field:              "firstLastAgg",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.FirstLastAgg },
		catalogEntry:       "first-last-agg",
		sqlExtension:       "first_last_agg",
		minPostgresVersion: "18.7",
		maxPostgresVersion: "19.0",
	},
	{
		field:              "ip4r",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.IP4R },
		catalogEntry:       "ip4r",
		sqlExtension:       "ip4r",
		minPostgresVersion: "18.7",
	},
	{
		field:              "roaringbitmap",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.RoaringBitmap },
		catalogEntry:       "roaringbitmap",
		sqlExtension:       "roaringbitmap",
		minPostgresVersion: "18.7",
	},
	{
		field:              "pgtap",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgTAP },
		catalogEntry:       "pgtap",
		sqlExtension:       "pgtap",
		minPostgresVersion: "18.7",
	},
	{
		field:              "pgdirtyread",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgDirtyRead },
		catalogEntry:       "pg-dirtyread",
		sqlExtension:       "pg_dirtyread",
		minPostgresVersion: "18.7",
	},
	{
		field:              "q3c",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.Q3C },
		catalogEntry:       "q3c",
		sqlExtension:       "q3c",
		minPostgresVersion: "18.7",
	},
	{
		field:              "asn1oid",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.ASN1OID },
		catalogEntry:       "asn1oid",
		sqlExtension:       "asn1oid",
		minPostgresVersion: "18.7",
	},
	{
		field:              "debversion",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.DebVersion },
		catalogEntry:       "debversion",
		sqlExtension:       "debversion",
		minPostgresVersion: "18.7",
	},
	{
		field:              "numeral",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.Numeral },
		catalogEntry:       "numeral",
		sqlExtension:       "numeral",
		minPostgresVersion: "18.7",
	},
	{
		field:              "rational",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.Rational },
		catalogEntry:       "rational",
		sqlExtension:       "pg_rational",
		minPostgresVersion: "18.7",
	},
	{
		field:              "tdigest",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.TDigest },
		catalogEntry:       "tdigest",
		sqlExtension:       "tdigest",
		minPostgresVersion: "18.7",
	},
	{
		field:              "timestamp9",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.Timestamp9 },
		catalogEntry:       "timestamp9",
		sqlExtension:       "timestamp9",
		minPostgresVersion: "18.7",
	},
	{
		field:              "unit",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.Unit },
		catalogEntry:       "unit",
		sqlExtension:       "unit",
		minPostgresVersion: "18.7",
	},
	{
		field:              "tablelog",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.TableLog },
		catalogEntry:       "table-log",
		sqlExtension:       "table_log",
		minPostgresVersion: "18.7",
	},
	{
		field:              "pgjsonschema",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgJSONSchema },
		catalogEntry:       "pg-jsonschema",
		sqlExtension:       "pg_jsonschema",
		minPostgresVersion: "18.7",
		maxPostgresVersion: "19.0",
	},
	{
		field:              "pgcsv",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.PgCSV },
		catalogEntry:       "pg-csv",
		sqlExtension:       "pg_csv",
		minPostgresVersion: "18.7",
	},
	{
		field:              "prefix",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.Prefix },
		catalogEntry:       "prefix",
		sqlExtension:       "prefix",
		minPostgresVersion: "18.7",
	},
	{
		field:              "toastinfo",
		toggle:             func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.ToastInfo },
		catalogEntry:       "toastinfo",
		sqlExtension:       "toastinfo",
		minPostgresVersion: "18.7",
	},
	{
		field:                    "documentdb",
		toggle:                   func(e *components.ExtensionsSpec) *components.ExtensionToggle { return e.DocumentDB },
		catalogEntry:             "documentdb",
		sqlExtension:             "documentdb",
		minPostgresVersion:       "18.7",
		maxPostgresVersion:       "19.0",
		additionalCatalogEntries: []string{"pg-cron", "postgis", "rum"},
		sqlExtensions: []extensionSQL{
			{name: "pg_cron", catalogEntry: "pg-cron"},
			{name: "tsm_system_rows"},
			{name: "vector"},
			{name: "postgis", catalogEntry: "postgis"},
			{name: "rum", catalogEntry: "rum", schema: "public"},
			{name: "documentdb_core", catalogEntry: "documentdb", version: "1.2-0"},
			{name: "documentdb_extended_rum", catalogEntry: "documentdb"},
		},
		preloadLibraries:   []string{"pg_cron", "pg_documentdb_core", "pg_documentdb", "pg_documentdb_extended_rum"},
		databaseParameters: []string{"cron.database_name"},
		defaultParameters: map[string]string{
			"cron.use_background_workers":            "on",
			"documentdb.localhost_connection_string": "host=/controller/run",
		},
	},
}

func (e extension) imageEntries() []string {
	entries := make([]string, 0, 1+len(e.additionalCatalogEntries))
	if e.catalogEntry != "" {
		entries = append(entries, e.catalogEntry)
	}
	return append(entries, e.additionalCatalogEntries...)
}

func (e extension) createdSQL() []extensionSQL {
	specs := slices.Clone(e.sqlExtensions)
	if e.sqlExtension != "" {
		specs = append(specs, extensionSQL{
			name: e.sqlExtension, catalogEntry: e.catalogEntry, schema: e.sqlSchema,
		})
	}
	return specs
}

// partmanSchema is the schema pg_partman is created in, as upstream recommends.
const partmanSchema = "partman"

// grantOwnerUsageOnSuperuserSchemas lets the owner use the schemas that CREATE
// EXTENSION later creates as the superuser (ag_catalog, cron). Default
// privileges on schemas cannot be narrowed to one schema, so this covers every
// schema the superuser creates in the application database. It runs only at
// initdb: changing it does not reach existing clusters.
func grantOwnerUsageOnSuperuserSchemas(owner string) []string {
	return []string{"ALTER DEFAULT PRIVILEGES FOR ROLE " + postgresSuperuser + " GRANT USAGE ON SCHEMAS TO " + quoteIdentifier(owner)}
}

// grantOwnerPartman gives the owner what pg_partman needs from a non-superuser:
// CREATE on its schema, where it keeps a template table per partition set, and
// write access to its configuration tables, which CREATE EXTENSION later
// creates as the superuser. pg_partman accepts a pre-created schema, so the
// default privileges are limited to it.
func grantOwnerPartman(owner string) []string {
	return []string{
		"CREATE SCHEMA " + partmanSchema,
		"GRANT ALL ON SCHEMA " + partmanSchema + " TO " + quoteIdentifier(owner),
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + postgresSuperuser + " IN SCHEMA " + partmanSchema + " GRANT ALL ON TABLES TO " + quoteIdentifier(owner),
	}
}

func (e extension) enabled(custom *components.CNPGCustomSpec) bool {
	if custom == nil || custom.Extensions == nil {
		return false
	}
	toggle := e.toggle(custom.Extensions)
	return toggle != nil && toggle.Enabled
}

// creationOnly reports whether the extension can only be enabled when the
// instance is created: bootstrap SQL only runs at initdb, and CloudNativePG
// advises against adding an extension image and a preload library in one rollout.
func (e extension) creationOnly() bool {
	return e.bootstrapSQL != nil || (e.catalogEntry != "" && len(e.preloadLibraries) > 0)
}

func enabledExtensions(custom *components.CNPGCustomSpec) []extension {
	var enabled []extension
	for _, ext := range firstClassExtensions {
		if ext.enabled(custom) {
			enabled = append(enabled, ext)
		}
	}
	return enabled
}

// ValidateExtensions checks that image-volume extensions run on PostgreSQL 18+
// (and their minimum minor), that dependencies are enabled too, that no
// conflicting extensions are enabled together, and that parameters naming the
// extension's database point to the application database. ImageVolume support
// cannot be probed here; the cluster must run Kubernetes 1.35+ (or 1.33/1.34
// with the ImageVolume feature gate).
func ValidateExtensions(custom *components.CNPGCustomSpec, engineVersion, instanceVersion string) error {
	version := postgresVersion(engineVersion, instanceVersion)
	major := PostgresMajor(engineVersion, instanceVersion)
	majorNumber, majorErr := strconv.Atoi(major)
	if majorErr != nil {
		return fmt.Errorf("invalid PostgreSQL major %q: %w", major, majorErr)
	}
	enabled := enabledExtensions(custom)
	for _, ext := range enabled {
		if ext.catalogEntry != "" && majorNumber < imageVolumeMinPostgresMajor {
			return fmt.Errorf(
				"extensions.%s requires PostgreSQL 18 or later (got major %q); set spec.version to a supported 18.x release; also requires Kubernetes ImageVolume (1.35+, or 1.33/1.34 with the ImageVolume feature gate)",
				ext.field, major,
			)
		}
		if ext.minPostgresVersion != "" && !versionAtLeast(version, ext.minPostgresVersion) {
			return fmt.Errorf("extensions.%s requires PostgreSQL %s or later (got %q)", ext.field, ext.minPostgresVersion, version)
		}
		if ext.maxPostgresVersion != "" && versionAtLeast(version, ext.maxPostgresVersion) {
			return fmt.Errorf("extensions.%s requires PostgreSQL earlier than %s (got %q)", ext.field, ext.maxPostgresVersion, version)
		}
		for _, required := range ext.requires {
			if !slices.ContainsFunc(enabled, func(e extension) bool { return e.field == required }) {
				return fmt.Errorf("extensions.%s requires extensions.%s", ext.field, required)
			}
		}
		for _, conflicting := range ext.conflicts {
			if slices.ContainsFunc(enabled, func(e extension) bool { return e.field == conflicting }) {
				return fmt.Errorf("extensions.%s and extensions.%s cannot both be enabled", ext.field, conflicting)
			}
		}
		dbName, _ := applicationDatabaseIdentity(custom)
		for _, name := range ext.databaseParameters {
			if value, set := userParameter(custom, name); set && value != dbName {
				return fmt.Errorf("extensions.%s requires %s to be the application database %q (got %q)", ext.field, name, dbName, value)
			}
		}
	}
	if custom == nil || custom.Extensions == nil {
		return nil
	}
	seenNames := map[string]bool{}
	seenSQLNames := map[string]bool{}
	for _, ext := range enabled {
		for _, name := range ext.imageEntries() {
			seenNames[name] = true
		}
		for _, sql := range ext.createdSQL() {
			seenSQLNames[sql.name] = true
		}
	}
	for _, ext := range custom.Extensions.Custom {
		if ext.Name == "" {
			return fmt.Errorf("extensions.custom name is required")
		}
		if majorNumber < imageVolumeMinPostgresMajor {
			return fmt.Errorf("extensions.custom.%s requires PostgreSQL 18 or later (got major %q)", ext.Name, major)
		}
		if seenNames[ext.Name] {
			return fmt.Errorf("extensions.custom.%s duplicates an enabled extension image name", ext.Name)
		}
		if ext.Image != nil && ext.Image.Reference == "" {
			return fmt.Errorf("extensions.custom.%s image.reference is required when image is set", ext.Name)
		}
		if ext.SQLName != "" && seenSQLNames[ext.SQLName] {
			return fmt.Errorf("extensions.custom.%s duplicates an enabled SQL extension %q", ext.Name, ext.SQLName)
		}
		seenNames[ext.Name] = true
		seenSQLNames[ext.SQLName] = true
	}
	return nil
}

func userParameter(custom *components.CNPGCustomSpec, name string) (string, bool) {
	if custom == nil || custom.PostgresConfiguration == nil {
		return "", false
	}
	value, set := custom.PostgresConfiguration.Parameters[name]
	return value, set
}

func postgresVersion(engineVersion, instanceVersion string) string {
	for _, v := range []string{engineVersion, instanceVersion} {
		if v != "" {
			return v
		}
	}
	// Provider default engine image when version is omitted.
	return common.PostgresDefaultVersion
}

func PostgresMajor(engineVersion, instanceVersion string) string {
	major, _, _ := strings.Cut(postgresVersion(engineVersion, instanceVersion), ".")
	return major
}

// versionAtLeast compares dotted numeric versions ("18.10" >= "18.6"); an
// unparsable component compares as 0.
func versionAtLeast(version, minimum string) bool {
	got, want := strings.Split(version, "."), strings.Split(minimum, ".")
	for i := range max(len(got), len(want)) {
		var g, w int
		if i < len(got) {
			g, _ = strconv.Atoi(got[i])
		}
		if i < len(want) {
			w, _ = strconv.Atoi(want[i])
		}
		if g != w {
			return g > w
		}
	}
	return true
}

// ExtensionImage is a catalog extension entry and its CREATE EXTENSION version.
type ExtensionImage struct {
	Config     cnpgv1.ExtensionConfiguration
	SQLVersion string
}

// ExtensionImages holds the resolved images of the enabled extensions by entry name.
type ExtensionImages map[string]ExtensionImage

// UsesExtensionCatalog reports whether an extension image comes from the
// extensions ClusterImageCatalog.
func UsesExtensionCatalog(custom *components.CNPGCustomSpec) bool {
	if slices.ContainsFunc(enabledExtensions(custom), func(ext extension) bool { return len(ext.imageEntries()) > 0 }) {
		return true
	}
	return custom != nil && custom.Extensions != nil &&
		slices.ContainsFunc(custom.Extensions.Custom, func(ext components.CustomExtension) bool { return ext.Image == nil })
}

// ResolveExtensionImages looks up the enabled image-volume extensions in the
// named ClusterImageCatalog, for the instance's PostgreSQL major and the entry
// whose version range covers the instance's release. The selected entry is
// returned under the extension's name, so the mount path doesn't depend on the
// entry. The catalog is only read when such an extension is enabled.
func ResolveExtensionImages(
	c *controller.Context, catalogName string, custom *components.CNPGCustomSpec, engineVersion, instanceVersion string,
) (ExtensionImages, error) {
	var wanted []extension
	for _, ext := range enabledExtensions(custom) {
		if ext.catalogEntry != "" {
			wanted = append(wanted, ext)
		}
	}
	customExtensions := []components.CustomExtension(nil)
	if custom != nil && custom.Extensions != nil {
		customExtensions = custom.Extensions.Custom
	}
	if len(wanted) == 0 && len(customExtensions) == 0 {
		return nil, nil
	}

	major := PostgresMajor(engineVersion, instanceVersion)
	majorNumber, err := strconv.Atoi(major)
	if err != nil {
		return nil, fmt.Errorf("invalid PostgreSQL major %q: %w", major, err)
	}

	images := ExtensionImages{}
	version := postgresVersion(engineVersion, instanceVersion)

	needsCatalog := len(wanted) > 0 || slices.ContainsFunc(customExtensions, func(ext components.CustomExtension) bool {
		return ext.Image == nil
	})
	var catalog *cnpgv1.ClusterImageCatalog
	var entries []cnpgv1.ExtensionConfiguration
	if needsCatalog {
		catalog = &cnpgv1.ClusterImageCatalog{}
		if err := c.Client().Get(c.Context(), client.ObjectKey{Name: catalogName}, catalog); err != nil {
			return nil, fmt.Errorf("get the extensions ClusterImageCatalog %q: %w", catalogName, err)
		}
		entries, _ = catalog.Spec.FindExtensionsForMajor(majorNumber)
	}
	for _, ext := range wanted {
		var matches []cnpgv1.ExtensionConfiguration
		for _, entry := range entries {
			if catalogEntryMatches(catalog.Annotations, major, entry.Name, ext.catalogEntry, version) {
				matches = append(matches, entry)
			}
		}
		switch len(matches) {
		case 0:
			return nil, fmt.Errorf("extensions.%s: ClusterImageCatalog %q has no %q extension for PostgreSQL %s",
				ext.field, catalogName, ext.catalogEntry, version)
		case 1:
		default:
			names := make([]string, len(matches))
			for i, m := range matches {
				names[i] = m.Name
			}
			return nil, fmt.Errorf("extensions.%s: ClusterImageCatalog %q has overlapping %q extension entries for PostgreSQL %s: %s",
				ext.field, catalogName, ext.catalogEntry, version, strings.Join(names, ", "))
		}
		config := *matches[0].DeepCopy()
		entryName := config.Name
		config.Name = ext.catalogEntry
		images[ext.catalogEntry] = ExtensionImage{
			Config:     config,
			SQLVersion: catalog.Annotations[SQLVersionAnnotationPrefix+major+"."+entryName],
		}
	}
	for _, ext := range enabledExtensions(custom) {
		for _, entryName := range ext.additionalCatalogEntries {
			if _, resolved := images[entryName]; resolved {
				continue
			}
			var matches []cnpgv1.ExtensionConfiguration
			for _, entry := range entries {
				if catalogEntryMatches(catalog.Annotations, major, entry.Name, entryName, version) {
					matches = append(matches, entry)
				}
			}
			if len(matches) != 1 {
				return nil, fmt.Errorf("extensions.%s: ClusterImageCatalog %q has %d matching dependency entries for %q and PostgreSQL %s",
					ext.field, catalogName, len(matches), entryName, version)
			}
			config := *matches[0].DeepCopy()
			originalName := config.Name
			config.Name = entryName
			images[entryName] = ExtensionImage{
				Config:     config,
				SQLVersion: catalog.Annotations[SQLVersionAnnotationPrefix+major+"."+originalName],
			}
		}
	}
	for _, ext := range customExtensions {
		if ext.Image != nil {
			images[ext.Name] = ExtensionImage{
				Config:     customExtensionConfiguration(ext),
				SQLVersion: ext.SQLVersion,
			}
			continue
		}
		var matches []cnpgv1.ExtensionConfiguration
		for _, entry := range entries {
			if catalogEntryMatches(catalog.Annotations, major, entry.Name, ext.Name, version) {
				matches = append(matches, entry)
			}
		}
		if len(matches) != 1 {
			return nil, fmt.Errorf("extensions.custom.%s: ClusterImageCatalog %q has %d matching entries for PostgreSQL %s",
				ext.Name, catalogName, len(matches), version)
		}
		config := *matches[0].DeepCopy()
		entryName := config.Name
		config.Name = ext.Name
		sqlVersion := catalog.Annotations[SQLVersionAnnotationPrefix+major+"."+entryName]
		if ext.SQLVersion != "" {
			sqlVersion = ext.SQLVersion
		}
		images[ext.Name] = ExtensionImage{Config: config, SQLVersion: sqlVersion}
	}
	return images, nil
}

func customExtensionConfiguration(ext components.CustomExtension) cnpgv1.ExtensionConfiguration {
	return cnpgv1.ExtensionConfiguration{
		Name:                 ext.Name,
		ImageVolumeSource:    *ext.Image.DeepCopy(),
		ExtensionControlPath: slices.Clone(ext.ExtensionControlPath),
		DynamicLibraryPath:   slices.Clone(ext.DynamicLibraryPath),
		LdLibraryPath:        slices.Clone(ext.LDLibraryPath),
		BinPath:              slices.Clone(ext.BinPath),
		Env:                  slices.Clone(ext.Env),
	}
}

// catalogEntryMatches reports whether the catalog entry named entryName
// provides extension for PostgreSQL version, per its annotations.
func catalogEntryMatches(annotations map[string]string, major, entryName, extension, version string) bool {
	key := major + "." + entryName
	if cmp.Or(annotations[ExtensionAnnotationPrefix+key], entryName) != extension {
		return false
	}
	if minimum := annotations[MinVersionAnnotationPrefix+key]; minimum != "" && !versionAtLeast(version, minimum) {
		return false
	}
	if maximum := annotations[MaxVersionAnnotationPrefix+key]; maximum != "" && versionAtLeast(version, maximum) {
		return false
	}
	return true
}

// ApplyExtensions mounts the extension images of the enabled extensions and
// sets their shared_preload_libraries, default parameters and bootstrap SQL on
// the Cluster. Entries the user already set in parameters.postgresql win.
func ApplyExtensions(pg *cnpgv1.Cluster, custom *components.CNPGCustomSpec, images ExtensionImages) {
	cfg := &pg.Spec.PostgresConfiguration
	for _, ext := range enabledExtensions(custom) {
		for _, entryName := range ext.imageEntries() {
			if image, ok := images[entryName]; ok && !slices.ContainsFunc(cfg.Extensions, func(e cnpgv1.ExtensionConfiguration) bool { return e.Name == entryName }) {
				cfg.Extensions = append(cfg.Extensions, *image.Config.DeepCopy())
			}
		}

		for _, library := range ext.preloadLibraries {
			if !slices.Contains(cfg.AdditionalLibraries, library) {
				cfg.AdditionalLibraries = append(cfg.AdditionalLibraries, library)
			}
		}

		if (len(ext.defaultParameters) > 0 || len(ext.databaseParameters) > 0 || len(ext.ownerParameters) > 0) && cfg.Parameters == nil {
			cfg.Parameters = map[string]string{}
		}
		for name, value := range ext.defaultParameters {
			if _, set := cfg.Parameters[name]; !set {
				cfg.Parameters[name] = value
			}
		}
		for _, name := range ext.databaseParameters {
			if _, set := cfg.Parameters[name]; !set {
				cfg.Parameters[name], _ = applicationDatabaseIdentity(custom)
			}
		}
		for _, name := range ext.ownerParameters {
			if _, set := cfg.Parameters[name]; !set {
				_, cfg.Parameters[name] = applicationDatabaseIdentity(custom)
			}
		}

		if ext.bootstrapSQL != nil {
			_, owner := applicationDatabaseIdentity(custom)
			if pg.Spec.Bootstrap == nil {
				pg.Spec.Bootstrap = &cnpgv1.BootstrapConfiguration{}
			}
			// Copy: InitDB may point into the decoded Instance parameters.
			initDB := &cnpgv1.BootstrapInitDB{}
			if pg.Spec.Bootstrap.InitDB != nil {
				initDB = pg.Spec.Bootstrap.InitDB.DeepCopy()
			}
			for _, statement := range ext.bootstrapSQL(owner) {
				if !slices.Contains(initDB.PostInitApplicationSQL, statement) {
					initDB.PostInitApplicationSQL = append(initDB.PostInitApplicationSQL, statement)
				}
			}
			pg.Spec.Bootstrap.InitDB = initDB
		}
	}
	if custom == nil || custom.Extensions == nil {
		return
	}
	for _, ext := range custom.Extensions.Custom {
		if image, ok := images[ext.Name]; ok && !slices.ContainsFunc(cfg.Extensions, func(e cnpgv1.ExtensionConfiguration) bool { return e.Name == ext.Name }) {
			cfg.Extensions = append(cfg.Extensions, *image.Config.DeepCopy())
		}
		for _, library := range ext.PreloadLibraries {
			if !slices.Contains(cfg.AdditionalLibraries, library) {
				cfg.AdditionalLibraries = append(cfg.AdditionalLibraries, library)
			}
		}
	}
}

// PostgreSQL 18.6 and later only let replication slots use the output plugins
// listed in output_plugin_libraries. Older minors do not know the parameter and
// would refuse to start with it.
const (
	outputPluginLibrariesParameter  = "output_plugin_libraries"
	outputPluginLibrariesMinVersion = "18.6"
	defaultOutputPluginLibraries    = "pgoutput, test_decoding"
)

// ApplyOutputPlugins adds the output plugins of the enabled extensions to
// output_plugin_libraries, unless it is set in parameters.postgresql.
func ApplyOutputPlugins(pg *cnpgv1.Cluster, custom *components.CNPGCustomSpec, engineVersion, instanceVersion string) {
	if !versionAtLeast(postgresVersion(engineVersion, instanceVersion), outputPluginLibrariesMinVersion) {
		return
	}
	libraries := defaultOutputPluginLibraries
	for _, ext := range enabledExtensions(custom) {
		if ext.outputPlugin != "" {
			libraries += ", " + ext.outputPlugin
		}
	}
	cfg := &pg.Spec.PostgresConfiguration
	if _, set := cfg.Parameters[outputPluginLibrariesParameter]; set || libraries == defaultOutputPluginLibraries {
		return
	}
	if cfg.Parameters == nil {
		cfg.Parameters = map[string]string{}
	}
	cfg.Parameters[outputPluginLibrariesParameter] = libraries
}

// ValidateExtensionsAtCreation rejects enabling a creation-only extension on a
// Cluster that was created without it. The UI disables these toggles on edit;
// this enforces it for API and GitOps clients too.
func ValidateExtensionsAtCreation(c *controller.Context, custom *components.CNPGCustomSpec) error {
	pg := &cnpgv1.Cluster{}
	if err := c.Get(pg, c.Name()); err != nil {
		if controller.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get Cluster: %w", err)
	}

	for _, ext := range enabledExtensions(custom) {
		if !ext.creationOnly() {
			continue
		}
		if !slices.ContainsFunc(pg.Spec.PostgresConfiguration.Extensions, func(e cnpgv1.ExtensionConfiguration) bool { return e.Name == ext.catalogEntry }) {
			return fmt.Errorf("extensions.%s can only be enabled when the instance is created", ext.field)
		}
	}
	if custom == nil || custom.Extensions == nil {
		return nil
	}
	for _, ext := range custom.Extensions.Custom {
		if len(ext.PreloadLibraries) == 0 {
			continue
		}
		if !slices.ContainsFunc(pg.Spec.PostgresConfiguration.Extensions, func(e cnpgv1.ExtensionConfiguration) bool { return e.Name == ext.Name }) {
			return fmt.Errorf("extensions.custom.%s with preloadLibraries can only be enabled when the instance is created", ext.Name)
		}
	}
	return nil
}

func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// ExtensionsDatabaseName is the owned Database object that installs every
// enabled extension. CNPG allows a single Database object per database.
func ExtensionsDatabaseName(instanceName string) string {
	return instanceName + "-extensions"
}

func createdExtensions(custom *components.CNPGCustomSpec) []extension {
	var created []extension
	for _, ext := range enabledExtensions(custom) {
		if ext.sqlExtension != "" {
			created = append(created, ext)
		}
	}
	return created
}

// BuildExtensionsDatabase builds the CNPG Database CR that manages extensions
// and database-level CONNECT privileges in the application database.
func BuildExtensionsDatabase(clusterName string, custom *components.CNPGCustomSpec, images ExtensionImages) *cnpgv1.Database {
	created := createdExtensions(custom)
	var customCreated []components.CustomExtension
	if custom != nil && custom.Extensions != nil {
		customCreated = custom.Extensions.Custom
	}
	connect := managedRoleConnectPermissions(custom)
	if len(created) == 0 &&
		!slices.ContainsFunc(customCreated, func(ext components.CustomExtension) bool { return ext.SQLName != "" }) &&
		len(connect) == 0 {
		return nil
	}

	specs := make([]cnpgv1.ExtensionSpec, 0, len(created)+len(customCreated))
	for _, ext := range created {
		for _, sql := range ext.createdSQL() {
			if slices.ContainsFunc(specs, func(spec cnpgv1.ExtensionSpec) bool { return spec.Name == sql.name }) {
				continue
			}
			version := sql.version
			if version == "" && sql.catalogEntry != "" {
				version = images[sql.catalogEntry].SQLVersion
			}
			specs = append(specs, cnpgv1.ExtensionSpec{
				DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{
					Name:   sql.name,
					Ensure: cnpgv1.EnsurePresent,
				},
				Version: version,
				Schema:  sql.schema,
			})
		}
	}
	for _, ext := range customCreated {
		if ext.SQLName == "" {
			continue
		}
		if slices.ContainsFunc(specs, func(spec cnpgv1.ExtensionSpec) bool { return spec.Name == ext.SQLName }) {
			continue
		}
		specs = append(specs, cnpgv1.ExtensionSpec{
			DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{
				Name:   ext.SQLName,
				Ensure: cnpgv1.EnsurePresent,
			},
			Version: images[ext.Name].SQLVersion,
			Schema:  ext.SQLSchema,
		})
	}

	dbName, owner := applicationDatabaseIdentity(custom)
	var permissions *cnpgv1.DatabasePermissionsSpec
	if len(connect) > 0 {
		permissions = &cnpgv1.DatabasePermissionsSpec{Connect: connect}
	}
	return &cnpgv1.Database{
		Spec: cnpgv1.DatabaseSpec{
			Name:  dbName,
			Owner: owner,
			ClusterRef: corev1.LocalObjectReference{
				Name: clusterName,
			},
			// retain: deleting this CR must not DROP the application database.
			ReclaimPolicy: cnpgv1.DatabaseReclaimRetain,
			Extensions:    specs,
			Permissions:   permissions,
		},
	}
}

func managedRoleConnectPermissions(custom *components.CNPGCustomSpec) []cnpgv1.UsageSpec {
	if custom == nil || custom.Managed == nil {
		return nil
	}
	connect := make([]cnpgv1.UsageSpec, 0, len(custom.Managed.Roles))
	for _, role := range custom.Managed.Roles {
		if role.Ensure == cnpgv1.EnsureAbsent {
			continue
		}
		connect = append(connect, cnpgv1.UsageSpec{Name: role.Name, Type: cnpgv1.GrantUsageSpecType})
	}
	return connect
}

// SyncExtensionsDatabase applies the owned extensions Database CR. Disabling an
// installed extension is rejected by Validate, so nothing is removed here.
func SyncExtensionsDatabase(c *controller.Context, custom *components.CNPGCustomSpec, images ExtensionImages) error {
	db := BuildExtensionsDatabase(c.Name(), custom, images)
	if db == nil {
		return nil
	}

	db.ObjectMeta = c.ObjectMeta(ExtensionsDatabaseName(c.Name()))
	if err := c.Apply(db); err != nil {
		return fmt.Errorf("apply extensions Database: %w", err)
	}
	return nil
}

// ValidateExtensionsNotDisabled rejects turning off an extension the provider
// already created. Dropping it would fail or destroy data (hypertables, vector
// and geometry columns, indexes depend on it).
func ValidateExtensionsNotDisabled(c *controller.Context, custom *components.CNPGCustomSpec) error {
	db := &cnpgv1.Database{}
	if err := c.Get(db, ExtensionsDatabaseName(c.Name())); err != nil {
		if controller.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get extensions Database: %w", err)
	}

	enabledSQL := map[string]bool{}
	for _, ext := range enabledExtensions(custom) {
		for _, sql := range ext.createdSQL() {
			enabledSQL[sql.name] = true
		}
	}
	if custom != nil && custom.Extensions != nil {
		for _, ext := range custom.Extensions.Custom {
			if ext.SQLName != "" {
				enabledSQL[ext.SQLName] = true
			}
		}
	}
	for _, ext := range firstClassExtensions {
		if ext.sqlExtension == "" || enabledSQL[ext.sqlExtension] {
			continue
		}
		// Both TimescaleDB editions create the SQL extension timescaledb, so on
		// an instance with one edition the other edition's toggle is off while
		// timescaledb exists. That is not a disable. Switching editions is
		// rejected by ValidateExtensionsAtCreation (the image changes).
		if slices.ContainsFunc(enabledExtensions(custom), func(e extension) bool { return e.sqlExtension == ext.sqlExtension }) {
			continue
		}
		if slices.ContainsFunc(db.Spec.Extensions, func(e cnpgv1.ExtensionSpec) bool { return e.Name == ext.sqlExtension }) {
			return fmt.Errorf("%sextensions.%s cannot be disabled once enabled", Destructive, ext.field)
		}
	}
	if custom == nil || custom.Extensions == nil {
		return nil
	}
	for _, installed := range db.Spec.Extensions {
		if enabledSQL[installed.Name] {
			continue
		}
		return fmt.Errorf("%sextensions.custom.%s cannot be removed once installed", Destructive, installed.Name)
	}
	return nil
}

// ExtensionsWait says what the application Database CR is waiting for while an
// extension or managed-role database privilege is being reconciled.
func ExtensionsWait(c *controller.Context, custom *components.CNPGCustomSpec) string {
	created := createdExtensions(custom)
	var customSQLNames []string
	if custom != nil && custom.Extensions != nil {
		for _, ext := range custom.Extensions.Custom {
			if ext.SQLName != "" {
				customSQLNames = append(customSQLNames, ext.SQLName)
			}
		}
	}
	db := &cnpgv1.Database{}
	if err := c.Get(db, ExtensionsDatabaseName(c.Name())); err != nil {
		if controller.IsNotFound(err) {
			if len(created) == 0 && len(customSQLNames) == 0 &&
				len(managedRoleConnectPermissions(custom)) == 0 {
				return ""
			}
			return "Waiting for the extensions Database resource"
		}
		return fmt.Sprintf("Waiting to get the extensions Database: %v", err)
	}

	if db.Status.ObservedGeneration != db.Generation {
		return "Waiting for the extensions Database to be reconciled"
	}

	if db.Status.Applied == nil || !*db.Status.Applied {
		return cmp.Or(db.Status.Message, "Waiting for the extensions Database to be applied")
	}

	for _, ext := range created {
		for _, sql := range ext.createdSQL() {
			for _, status := range db.Status.Extensions {
				if status.Name == sql.name && !status.Applied {
					return cmp.Or(status.Message, fmt.Sprintf("Waiting for extension %s to be created", sql.name))
				}
			}
		}
	}
	for _, name := range customSQLNames {
		for _, status := range db.Status.Extensions {
			if status.Name == name && !status.Applied {
				return cmp.Or(status.Message, fmt.Sprintf("Waiting for extension %s to be created", name))
			}
		}
	}
	for _, status := range db.Status.Permissions {
		if !status.Applied {
			return cmp.Or(status.Message, fmt.Sprintf(
				"Waiting for %s on database for role %s", status.Privilege, status.Name,
			))
		}
	}

	return ""
}

func applicationDatabaseIdentity(custom *components.CNPGCustomSpec) (name, owner string) {
	name = cnpgv1.DefaultApplicationDatabaseName
	owner = cnpgv1.DefaultApplicationUserName
	if custom != nil && custom.Bootstrap != nil && custom.Bootstrap.InitDB != nil {
		if custom.Bootstrap.InitDB.Database != "" {
			name = custom.Bootstrap.InitDB.Database
		}
		if custom.Bootstrap.InitDB.Owner != "" {
			owner = custom.Bootstrap.InitDB.Owner
		}
	}
	return name, owner
}
