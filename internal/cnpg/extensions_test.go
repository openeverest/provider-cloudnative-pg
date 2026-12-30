package cnpg

import (
	"cmp"
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/AlekSi/pointer"
	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/provider-cloudnative-pg/definition/components"
)

var on = &components.ExtensionToggle{Enabled: true}

func TestExtensionRestartWarningsPgStatStatements(t *testing.T) {
	path := field.NewPath("extensions")
	unset := withExtensions(components.ExtensionsSpec{})
	tests := []struct {
		name         string
		old, updated *components.CNPGCustomSpec
		want         []string
	}{
		{
			name:    "disabled while unset, which is on by default",
			old:     unset,
			updated: withExtensions(components.ExtensionsSpec{PgStatStatements: off}),
			want:    []string{"extensions.pgStatStatements.enabled: Disabling pgStatStatements restarts the instances"},
		},
		{name: "unset on both sides", old: nil, updated: unset},
		{name: "set on explicitly from unset", old: unset, updated: withExtensions(components.ExtensionsSpec{PgStatStatements: on})},
		{name: "unset again after off keeps it off", old: withExtensions(components.ExtensionsSpec{PgStatStatements: off}), updated: unset},
		{
			name:    "enabled again",
			old:     withExtensions(components.ExtensionsSpec{PgStatStatements: off}),
			updated: withExtensions(components.ExtensionsSpec{PgStatStatements: on}),
			want:    []string{"extensions.pgStatStatements.enabled: Enabling pgStatStatements restarts the instances"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExtensionRestartWarnings(tt.old, tt.updated, path); !slices.Equal(got, tt.want) {
				t.Errorf("warnings = %q, want %q", got, tt.want)
			}
		})
	}
}

func withExtensions(extensions components.ExtensionsSpec) *components.CNPGCustomSpec {
	return &components.CNPGCustomSpec{Extensions: &extensions}
}

func withBootstrapDatabase(custom *components.CNPGCustomSpec, name string) *components.CNPGCustomSpec {
	custom.Bootstrap = &components.BootstrapConfiguration{InitDB: &cnpgv1.BootstrapInitDB{Database: name, Owner: name}}
	return custom
}

func withCronDatabase(custom *components.CNPGCustomSpec, name string) *components.CNPGCustomSpec {
	custom.PostgresConfiguration = &cnpgv1.PostgresConfiguration{Parameters: map[string]string{"cron.database_name": name}}
	return custom
}

func newExtensionsTestContext(t *testing.T, objects ...client.Object) (*controller.Context, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{cnpgv1.AddToScheme, corev1alpha1.AddToScheme, corev1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	instance := &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns", UID: "uid"}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	return controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg"), cl
}

// extensionsDatabase is the Database CR as left by a previous Sync, with the
// given extensions created (or still pending when applied is false).
func extensionsDatabase(generation, observedGeneration int64, applied bool, sqlNames ...string) *cnpgv1.Database {
	db := &cnpgv1.Database{
		ObjectMeta: metav1.ObjectMeta{
			Name:       ExtensionsDatabaseName("pg"),
			Namespace:  "ns",
			Generation: generation,
		},
		Status: cnpgv1.DatabaseStatus{
			ObservedGeneration: observedGeneration,
			Applied:            pointer.To(applied),
		},
	}
	for _, name := range sqlNames {
		db.Spec.Extensions = append(db.Spec.Extensions, cnpgv1.ExtensionSpec{
			DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: name, Ensure: cnpgv1.EnsurePresent},
		})
		db.Status.Extensions = append(db.Status.Extensions, cnpgv1.DatabaseObjectStatus{Name: name, Applied: applied})
	}
	return db
}

func TestValidateExtensions(t *testing.T) {
	tests := []struct {
		name            string
		custom          *components.CNPGCustomSpec
		engineVersion   string
		instanceVersion string
		wantErr         bool
	}{
		{name: "none enabled on PG 17", engineVersion: "17.10"},
		{name: "image volume on PG 18", custom: withExtensions(components.ExtensionsSpec{PostGIS: on}), engineVersion: "18.4"},
		{name: "image volume on PG 19", custom: withExtensions(components.ExtensionsSpec{PostGIS: on}), engineVersion: "19.0"},
		{name: "image volume on PG 18 from spec.version", custom: withExtensions(components.ExtensionsSpec{PostGIS: on}), instanceVersion: "18.4"},
		{name: "image volume on PG 17", custom: withExtensions(components.ExtensionsSpec{PgIVM: on}), engineVersion: "17.10", wantErr: true},
		{name: "image volume on the default version (PG 18)", custom: withExtensions(components.ExtensionsSpec{Wal2JSON: on})},
		{name: "timescaledb community on the default version", custom: withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on})},
		{name: "bundled extensions on PG 14", custom: withExtensions(components.ExtensionsSpec{PgVector: on, PgAudit: on}), engineVersion: "14.23"},
		{name: "pgrouting with postgis", custom: withExtensions(components.ExtensionsSpec{PostGIS: on, PgRouting: on}), engineVersion: "18.4"},
		{name: "pgrouting without postgis", custom: withExtensions(components.ExtensionsSpec{PgRouting: on}), engineVersion: "18.4", wantErr: true},
		{name: "timescaledb community on PG 18.6", custom: withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on}), engineVersion: "18.6"},
		{name: "timescaledb community on PG 18.10", custom: withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on}), engineVersion: "18.10", wantErr: true},
		{name: "timescaledb oss on PG 18.6", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on}), engineVersion: "18.6"},
		{name: "timescaledb oss on PG 18.7", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on}), engineVersion: "18.7"},
		{name: "timescaledb oss on PG 18.8", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on}), engineVersion: "18.8", wantErr: true},
		{name: "timescaledb oss on PG 19", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on}), engineVersion: "19.0", wantErr: true},
		{name: "timescaledb oss on PG 18.4", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on}), engineVersion: "18.4", wantErr: true},
		{name: "timescaledb community on PG 18.6 from spec.version", custom: withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on}), instanceVersion: "18.6"},
		{name: "timescaledb community on PG 18.4", custom: withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on}), engineVersion: "18.4", wantErr: true},
		{name: "both timescaledb editions", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on, TimescaleDBCommunity: on}), engineVersion: "18.6", wantErr: true},
		{name: "pg_cron and pg_repack on PG 18", custom: withExtensions(components.ExtensionsSpec{PgCron: on, PgRepack: on}), engineVersion: "18.4"},
		{name: "pg_cron on PG 19", custom: withExtensions(components.ExtensionsSpec{PgCron: on}), engineVersion: "19.0"},
		{name: "pg_repack on PG 19", custom: withExtensions(components.ExtensionsSpec{PgRepack: on}), engineVersion: "19.0"},
		{name: "pg_repack on PG 17", custom: withExtensions(components.ExtensionsSpec{PgRepack: on}), engineVersion: "17.10", wantErr: true},
		{name: "pg_cron in the application database", custom: withCronDatabase(withExtensions(components.ExtensionsSpec{PgCron: on}), "app"), engineVersion: "18.4"},
		{name: "pg_cron in the custom application database", custom: withCronDatabase(withBootstrapDatabase(withExtensions(components.ExtensionsSpec{PgCron: on}), "jobs"), "jobs"), engineVersion: "18.4"},
		{name: "pg_cron in another database", custom: withCronDatabase(withExtensions(components.ExtensionsSpec{PgCron: on}), "postgres"), engineVersion: "18.4", wantErr: true},
		{name: "cron.database_name without pg_cron", custom: withCronDatabase(withExtensions(components.ExtensionsSpec{PgVector: on}), "postgres"), engineVersion: "18.4"},
		{name: "pg_partman on PG 18", custom: withExtensions(components.ExtensionsSpec{PgPartman: on}), engineVersion: "18.7"},
		{name: "pg_partman on PG 19", custom: withExtensions(components.ExtensionsSpec{PgPartman: on}), engineVersion: "19.0"},
		{name: "AGE on PG 19", custom: withExtensions(components.ExtensionsSpec{AGE: on}), engineVersion: "19.0", wantErr: true},
		{name: "first-last-agg on PG 19", custom: withExtensions(components.ExtensionsSpec{FirstLastAgg: on}), engineVersion: "19.0", wantErr: true},
		{name: "pg-jsonschema on PG 19", custom: withExtensions(components.ExtensionsSpec{PgJSONSchema: on}), engineVersion: "19.0", wantErr: true},
		{name: "DocumentDB on PG 19", custom: withExtensions(components.ExtensionsSpec{DocumentDB: on}), engineVersion: "19.0", wantErr: true},
		{name: "pg_partman on PG 18.6", custom: withExtensions(components.ExtensionsSpec{PgPartman: on}), engineVersion: "18.6", wantErr: true},
		{name: "pg_partman on PG 17", custom: withExtensions(components.ExtensionsSpec{PgPartman: on}), engineVersion: "17.6", wantErr: true},
		{name: "pg_partman worker in the application database", custom: withParameters(withExtensions(components.ExtensionsSpec{PgPartman: on}), map[string]string{"pg_partman_bgw.dbname": "app"}), engineVersion: "18.7"},
		{name: "pg_partman worker in another database", custom: withParameters(withExtensions(components.ExtensionsSpec{PgPartman: on}), map[string]string{"pg_partman_bgw.dbname": "app,postgres"}), engineVersion: "18.7", wantErr: true},
		{name: "pg_duckdb on PG 18.7", custom: withExtensions(components.ExtensionsSpec{PgDuckDB: on}), engineVersion: "18.7"},
		{name: "pg_duckdb on PG 18.6", custom: withExtensions(components.ExtensionsSpec{PgDuckDB: on}), engineVersion: "18.6", wantErr: true},
		{name: "pg_duckdb on PG 17", custom: withExtensions(components.ExtensionsSpec{PgDuckDB: on}), engineVersion: "17.6", wantErr: true},
		{name: "pg_partman worker as another role", custom: withParameters(withExtensions(components.ExtensionsSpec{PgPartman: on}), map[string]string{"pg_partman_bgw.role": "maintainer"}), engineVersion: "18.7"},
		{name: "custom extension on PG 18.7", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{Name: "custom"}}}), engineVersion: "18.7"},
		{name: "custom extension on PG 19", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{Name: "custom"}}}), engineVersion: "19.0"},
		{name: "custom extension on PG 17", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{Name: "custom"}}}), engineVersion: "17.10", wantErr: true},
		{name: "custom extension missing name", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{}}}), engineVersion: "18.7", wantErr: true},
		{name: "custom direct image missing reference", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{Name: "custom", Image: &corev1.ImageVolumeSource{}}}}), engineVersion: "18.7", wantErr: true},
		{name: "custom duplicate first-class image", custom: withExtensions(components.ExtensionsSpec{PostGIS: on, Custom: []components.CustomExtension{{Name: "postgis"}}}), engineVersion: "18.7", wantErr: true},
		{name: "documentdb on PG 18.7", custom: withExtensions(components.ExtensionsSpec{DocumentDB: on}), engineVersion: "18.7"},
		{name: "documentdb on PG 18.6", custom: withExtensions(components.ExtensionsSpec{DocumentDB: on}), engineVersion: "18.6", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateExtensions(tt.custom, tt.engineVersion, tt.instanceVersion)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateExtensions() error = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

// Extensions creating the same SQL extension come from different images and
// must declare each other as conflicts, or both could be enabled.
func TestExtensionsSharingSQLNameConflict(t *testing.T) {
	for i, a := range firstClassExtensions {
		for _, b := range firstClassExtensions[i+1:] {
			if a.sqlExtension == "" || a.sqlExtension != b.sqlExtension {
				continue
			}
			if !slices.Contains(a.conflicts, b.field) || !slices.Contains(b.conflicts, a.field) {
				t.Errorf("extensions.%s and extensions.%s both create %q but do not declare each other in conflicts", a.field, b.field, a.sqlExtension)
			}
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	tests := []struct {
		version, minimum string
		want             bool
	}{
		{"18.6", "18.6", true},
		{"18.10", "18.6", true},
		{"18.6.1", "18.6", true},
		{"19", "18.6", true},
		{"18.4", "18.6", false},
		{"18", "18.6", false},
		{"17.10", "18.6", false},
	}
	for _, tt := range tests {
		if got := versionAtLeast(tt.version, tt.minimum); got != tt.want {
			t.Errorf("versionAtLeast(%q, %q) = %t, want %t", tt.version, tt.minimum, got, tt.want)
		}
	}
}

func TestApplyExtensionsTimescaleDBCommunity(t *testing.T) {
	pg := &cnpgv1.Cluster{}
	images := ExtensionImages{"timescaledb": {Config: cnpgv1.ExtensionConfiguration{Name: "timescaledb"}}}
	ApplyExtensions(pg, withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on}), images)

	cfg := pg.Spec.PostgresConfiguration
	if len(cfg.Extensions) != 1 || cfg.Extensions[0].Name != "timescaledb" {
		t.Errorf("extension images = %+v, want timescaledb", cfg.Extensions)
	}
	if want := []string{"timescaledb"}; !slices.Equal(cfg.AdditionalLibraries, want) {
		t.Errorf("shared_preload_libraries = %v, want %v", cfg.AdditionalLibraries, want)
	}
	if got := cfg.Parameters["timescaledb.telemetry_level"]; got != "off" {
		t.Errorf("timescaledb.telemetry_level = %q, want off", got)
	}

	db := BuildExtensionsDatabase("pg", withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on}), ExtensionImages{"timescaledb": {SQLVersion: "2.31.0"}})
	want := cnpgv1.ExtensionSpec{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "timescaledb", Ensure: cnpgv1.EnsurePresent}, Version: "2.31.0"}
	if len(db.Spec.Extensions) != 1 || db.Spec.Extensions[0] != want {
		t.Errorf("extensions = %+v, want %+v", db.Spec.Extensions, want)
	}
}

func TestApplyExtensions(t *testing.T) {
	pg := &cnpgv1.Cluster{}
	pg.Spec.PostgresConfiguration.Parameters = map[string]string{"max_locks_per_transaction": "512"}
	pg.Spec.PostgresConfiguration.AdditionalLibraries = []string{"pg_stat_statements"}

	postgis := cnpgv1.ExtensionConfiguration{Name: "postgis", LdLibraryPath: []string{"system"}}
	images := ExtensionImages{
		"timescaledb-oss": {Config: cnpgv1.ExtensionConfiguration{Name: "timescaledb-oss"}},
		"postgis":         {Config: postgis},
		"pg-ivm":          {Config: cnpgv1.ExtensionConfiguration{Name: "pg-ivm"}},
	}
	ApplyExtensions(pg, withExtensions(components.ExtensionsSpec{
		TimescaleDB: on, PostGIS: on, PgIVM: on, PgVector: on, PgAudit: on,
	}), images)

	cfg := pg.Spec.PostgresConfiguration
	var names []string
	for _, e := range cfg.Extensions {
		names = append(names, e.Name)
	}
	if want := []string{"timescaledb-oss", "postgis", "pg-ivm"}; !slices.Equal(names, want) {
		t.Errorf("extension images = %v, want %v", names, want)
	}
	if !slices.Equal(cfg.Extensions[1].LdLibraryPath, postgis.LdLibraryPath) {
		t.Errorf("postgis ld_library_path = %v, want the catalog entry", cfg.Extensions[1].LdLibraryPath)
	}
	if want := []string{"pg_stat_statements", "timescaledb", "pg_ivm"}; !slices.Equal(cfg.AdditionalLibraries, want) {
		t.Errorf("shared_preload_libraries = %v, want %v", cfg.AdditionalLibraries, want)
	}
	for name, want := range map[string]string{
		"max_locks_per_transaction":   "512",
		"timescaledb.telemetry_level": "off",
		"pgaudit.log":                 "ddl, role",
	} {
		if got := cfg.Parameters[name]; got != want {
			t.Errorf("parameter %s = %q, want %q", name, got, want)
		}
	}

	untouched := &cnpgv1.Cluster{}
	ApplyExtensions(untouched, nil, nil)
	if cfg := untouched.Spec.PostgresConfiguration; cfg.Extensions != nil || cfg.AdditionalLibraries != nil || cfg.Parameters != nil {
		t.Errorf("expected no changes without extensions, got %+v", cfg)
	}
	if untouched.Spec.Bootstrap != nil {
		t.Errorf("expected no bootstrap without extensions, got %+v", untouched.Spec.Bootstrap)
	}
}

func TestApplyExtensionsBootstrapSQL(t *testing.T) {
	ages := ExtensionImages{"age": {Config: cnpgv1.ExtensionConfiguration{Name: "age"}}}
	pg := &cnpgv1.Cluster{}
	ApplyExtensions(pg, withExtensions(components.ExtensionsSpec{AGE: on}), ages)
	if pg.Spec.Bootstrap == nil || pg.Spec.Bootstrap.InitDB == nil {
		t.Fatalf("expected initdb bootstrap, got %+v", pg.Spec.Bootstrap)
	}
	if want := []string{`ALTER DEFAULT PRIVILEGES FOR ROLE postgres GRANT USAGE ON SCHEMAS TO "app"`}; !slices.Equal(pg.Spec.Bootstrap.InitDB.PostInitApplicationSQL, want) {
		t.Errorf("postInitApplicationSQL = %q, want %q", pg.Spec.Bootstrap.InitDB.PostInitApplicationSQL, want)
	}

	custom := withExtensions(components.ExtensionsSpec{AGE: on})
	userInitDB := &cnpgv1.BootstrapInitDB{Database: "graphs", Owner: "graph\"er", PostInitApplicationSQL: []string{"SELECT 1"}}
	custom.Bootstrap = &components.BootstrapConfiguration{InitDB: userInitDB}
	pg = &cnpgv1.Cluster{}
	pg.Spec.Bootstrap = &cnpgv1.BootstrapConfiguration{InitDB: userInitDB}
	ApplyExtensions(pg, custom, ages)
	ApplyExtensions(pg, custom, ages)
	want := []string{"SELECT 1", `ALTER DEFAULT PRIVILEGES FOR ROLE postgres GRANT USAGE ON SCHEMAS TO "graph""er"`}
	if got := pg.Spec.Bootstrap.InitDB.PostInitApplicationSQL; !slices.Equal(got, want) {
		t.Errorf("postInitApplicationSQL = %q, want %q", got, want)
	}
	if len(userInitDB.PostInitApplicationSQL) != 1 {
		t.Errorf("user initdb mutated: %q", userInitDB.PostInitApplicationSQL)
	}
}

func TestApplyExtensionsPgCron(t *testing.T) {
	images := ExtensionImages{
		"pg-cron": {Config: cnpgv1.ExtensionConfiguration{Name: "pg-cron"}, SQLVersion: "1.6"},
		"age":     {Config: cnpgv1.ExtensionConfiguration{Name: "age"}},
	}
	custom := withBootstrapDatabase(withExtensions(components.ExtensionsSpec{PgCron: on, AGE: on}), "jobs")
	pg := &cnpgv1.Cluster{}
	ApplyExtensions(pg, custom, images)

	cfg := pg.Spec.PostgresConfiguration
	if want := []string{"age", "pg_cron"}; !slices.Equal(cfg.AdditionalLibraries, want) {
		t.Errorf("shared_preload_libraries = %v, want %v", cfg.AdditionalLibraries, want)
	}
	for name, want := range map[string]string{
		"cron.database_name":          "jobs",
		"cron.use_background_workers": "on",
	} {
		if got := cfg.Parameters[name]; got != want {
			t.Errorf("parameter %s = %q, want %q", name, got, want)
		}
	}
	// AGE and pg_cron share the grant, so it is added once.
	if want := []string{`ALTER DEFAULT PRIVILEGES FOR ROLE postgres GRANT USAGE ON SCHEMAS TO "jobs"`}; !slices.Equal(pg.Spec.Bootstrap.InitDB.PostInitApplicationSQL, want) {
		t.Errorf("postInitApplicationSQL = %q, want %q", pg.Spec.Bootstrap.InitDB.PostInitApplicationSQL, want)
	}

	db := BuildExtensionsDatabase("pg", custom, images)
	if db.Spec.Name != "jobs" {
		t.Errorf("database = %q, want jobs", db.Spec.Name)
	}
	want := cnpgv1.ExtensionSpec{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "pg_cron", Ensure: cnpgv1.EnsurePresent}, Version: "1.6"}
	if !slices.Contains(db.Spec.Extensions, want) {
		t.Errorf("extensions = %+v, want %+v", db.Spec.Extensions, want)
	}

	userSet := withCronDatabase(withExtensions(components.ExtensionsSpec{PgCron: on}), "app")
	userSet.PostgresConfiguration.Parameters["cron.use_background_workers"] = "off"
	pg = &cnpgv1.Cluster{}
	pg.Spec.PostgresConfiguration = *userSet.PostgresConfiguration
	ApplyExtensions(pg, userSet, images)
	if got := pg.Spec.PostgresConfiguration.Parameters["cron.use_background_workers"]; got != "off" {
		t.Errorf("cron.use_background_workers = %q, want the user's off", got)
	}
}

func TestApplyOutputPlugins(t *testing.T) {
	userSet := withExtensions(components.ExtensionsSpec{Wal2JSON: on})
	userSet.PostgresConfiguration = &cnpgv1.PostgresConfiguration{Parameters: map[string]string{"output_plugin_libraries": "pgoutput"}}
	tests := []struct {
		name    string
		custom  *components.CNPGCustomSpec
		version string
		want    string
		wantSet bool
	}{
		{name: "wal2json on 18.6", custom: withExtensions(components.ExtensionsSpec{Wal2JSON: on}), version: "18.6", want: "pgoutput, test_decoding, wal2json", wantSet: true},
		{name: "wal2json on 18.10", custom: withExtensions(components.ExtensionsSpec{Wal2JSON: on}), version: "18.10", want: "pgoutput, test_decoding, wal2json", wantSet: true},
		{name: "wal2json on 18.4, which lacks the parameter", custom: withExtensions(components.ExtensionsSpec{Wal2JSON: on}), version: "18.4"},
		{name: "no output plugin extension", custom: withExtensions(components.ExtensionsSpec{PostGIS: on}), version: "18.7"},
		{name: "set by the user", custom: userSet, version: "18.7", want: "pgoutput", wantSet: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pg := &cnpgv1.Cluster{}
			if tt.custom.PostgresConfiguration != nil {
				pg.Spec.PostgresConfiguration = *tt.custom.PostgresConfiguration.DeepCopy()
			}
			ApplyOutputPlugins(pg, tt.custom, tt.version, "")
			got, set := pg.Spec.PostgresConfiguration.Parameters["output_plugin_libraries"]
			if set != tt.wantSet || got != tt.want {
				t.Errorf("output_plugin_libraries = %q (set %t), want %q (set %t)", got, set, tt.want, tt.wantSet)
			}
		})
	}
}

func TestApplyExtensionsPgPartman(t *testing.T) {
	images := ExtensionImages{"pg-partman": {Config: cnpgv1.ExtensionConfiguration{Name: "pg-partman"}, SQLVersion: "5.5.0"}}
	custom := withBootstrapDatabase(withExtensions(components.ExtensionsSpec{PgPartman: on}), "events")
	pg := &cnpgv1.Cluster{}
	ApplyExtensions(pg, custom, images)
	ApplyExtensions(pg, custom, images)
	cfg := pg.Spec.PostgresConfiguration
	if len(cfg.Extensions) != 1 || cfg.Extensions[0].Name != "pg-partman" {
		t.Errorf("extensions = %+v, want pg-partman once", cfg.Extensions)
	}
	if want := []string{"pg_partman_bgw"}; !slices.Equal(cfg.AdditionalLibraries, want) {
		t.Errorf("shared_preload_libraries = %v, want %v", cfg.AdditionalLibraries, want)
	}
	for name, want := range map[string]string{
		"pg_partman_bgw.dbname": "events",
		"pg_partman_bgw.role":   "events",
	} {
		if got := cfg.Parameters[name]; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	wantSQL := []string{
		"CREATE SCHEMA partman",
		`GRANT ALL ON SCHEMA partman TO "events"`,
		`ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA partman GRANT ALL ON TABLES TO "events"`,
	}
	if got := pg.Spec.Bootstrap.InitDB.PostInitApplicationSQL; !slices.Equal(got, wantSQL) {
		t.Errorf("postInitApplicationSQL = %q, want %q", got, wantSQL)
	}

	db := BuildExtensionsDatabase("my-pg", custom, images)
	want := cnpgv1.ExtensionSpec{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "pg_partman", Ensure: cnpgv1.EnsurePresent}, Version: "5.5.0", Schema: "partman"}
	if len(db.Spec.Extensions) != 1 || db.Spec.Extensions[0] != want {
		t.Errorf("Database extensions = %+v, want %+v", db.Spec.Extensions, want)
	}

	userSet := withParameters(withExtensions(components.ExtensionsSpec{PgPartman: on}), map[string]string{"pg_partman_bgw.role": "maintainer"})
	pg = &cnpgv1.Cluster{}
	pg.Spec.PostgresConfiguration.Parameters = map[string]string{"pg_partman_bgw.role": "maintainer"}
	ApplyExtensions(pg, userSet, images)
	if got := pg.Spec.PostgresConfiguration.Parameters["pg_partman_bgw.role"]; got != "maintainer" {
		t.Errorf("pg_partman_bgw.role = %q, want the user's maintainer", got)
	}
}

func TestApplyExtensionsPgDuckDB(t *testing.T) {
	images := ExtensionImages{"pg-duckdb": {Config: cnpgv1.ExtensionConfiguration{Name: "pg-duckdb"}, SQLVersion: "1.2.2"}}
	custom := withBootstrapDatabase(withExtensions(components.ExtensionsSpec{PgDuckDB: on}), "analytics")
	pg := &cnpgv1.Cluster{}
	ApplyExtensions(pg, custom, images)
	ApplyExtensions(pg, custom, images)
	cfg := pg.Spec.PostgresConfiguration
	if len(cfg.Extensions) != 1 || cfg.Extensions[0].Name != "pg-duckdb" {
		t.Errorf("extensions = %+v, want pg-duckdb once", cfg.Extensions)
	}
	if want := []string{"pg_duckdb"}; !slices.Equal(cfg.AdditionalLibraries, want) {
		t.Errorf("shared_preload_libraries = %v, want %v", cfg.AdditionalLibraries, want)
	}
	if got := cfg.Parameters["duckdb.postgres_role"]; got != "analytics" {
		t.Errorf("duckdb.postgres_role = %q, want the owner analytics", got)
	}

	db := BuildExtensionsDatabase("my-pg", custom, images)
	want := cnpgv1.ExtensionSpec{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "pg_duckdb", Ensure: cnpgv1.EnsurePresent}, Version: "1.2.2"}
	if len(db.Spec.Extensions) != 1 || db.Spec.Extensions[0] != want {
		t.Errorf("Database extensions = %+v, want %+v", db.Spec.Extensions, want)
	}

	userSet := withParameters(withExtensions(components.ExtensionsSpec{PgDuckDB: on}), map[string]string{"duckdb.postgres_role": "analysts"})
	pg = &cnpgv1.Cluster{}
	pg.Spec.PostgresConfiguration.Parameters = map[string]string{"duckdb.postgres_role": "analysts"}
	ApplyExtensions(pg, userSet, images)
	if got := pg.Spec.PostgresConfiguration.Parameters["duckdb.postgres_role"]; got != "analysts" {
		t.Errorf("duckdb.postgres_role = %q, want the user's analysts", got)
	}
}

func TestApplyExtensionsPgRepack(t *testing.T) {
	images := ExtensionImages{"pg-repack": {Config: cnpgv1.ExtensionConfiguration{Name: "pg-repack"}, SQLVersion: "1.5.3"}}
	custom := withExtensions(components.ExtensionsSpec{PgRepack: on})
	pg := &cnpgv1.Cluster{}
	ApplyExtensions(pg, custom, images)

	cfg := pg.Spec.PostgresConfiguration
	if len(cfg.Extensions) != 1 || cfg.Extensions[0].Name != "pg-repack" {
		t.Errorf("extension images = %+v, want pg-repack", cfg.Extensions)
	}
	if cfg.AdditionalLibraries != nil || cfg.Parameters != nil || pg.Spec.Bootstrap != nil {
		t.Errorf("expected only the image, got %+v, bootstrap %+v", cfg, pg.Spec.Bootstrap)
	}

	db := BuildExtensionsDatabase("pg", custom, images)
	want := cnpgv1.ExtensionSpec{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "pg_repack", Ensure: cnpgv1.EnsurePresent}, Version: "1.5.3"}
	if len(db.Spec.Extensions) != 1 || db.Spec.Extensions[0] != want {
		t.Errorf("extensions = %+v, want %+v", db.Spec.Extensions, want)
	}
}

func TestValidateExtensionsAtCreation(t *testing.T) {
	age := withExtensions(components.ExtensionsSpec{AGE: on})
	clusterWith := func(images ...string) *cnpgv1.Cluster {
		pg := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns"}}
		for _, image := range images {
			pg.Spec.PostgresConfiguration.Extensions = append(pg.Spec.PostgresConfiguration.Extensions, cnpgv1.ExtensionConfiguration{Name: image})
		}
		return pg
	}
	tests := []struct {
		name       string
		custom     *components.CNPGCustomSpec
		cluster    *cnpgv1.Cluster
		wantReject bool
	}{
		{name: "new instance", custom: age},
		{name: "created with age", custom: age, cluster: clusterWith("age")},
		{name: "enabled on an existing instance", custom: age, cluster: clusterWith("pg-ivm"), wantReject: true},
		{name: "pg_ivm enabled on an existing instance", custom: withExtensions(components.ExtensionsSpec{PgIVM: on}), cluster: clusterWith(), wantReject: true},
		{name: "timescaledb enabled on an existing instance", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on}), cluster: clusterWith("postgis"), wantReject: true},
		{name: "created with timescaledb and pg_ivm", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on, PgIVM: on}), cluster: clusterWith("timescaledb-oss", "pg-ivm")},
		{name: "created with timescaledb community", custom: withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on}), cluster: clusterWith("timescaledb")},
		{name: "switched from timescaledb to community", custom: withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on}), cluster: clusterWith("timescaledb-oss"), wantReject: true},
		{name: "switched from community to timescaledb", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on}), cluster: clusterWith("timescaledb"), wantReject: true},
		{name: "other extensions on an existing instance", custom: withExtensions(components.ExtensionsSpec{PostGIS: on, PgRouting: on, Wal2JSON: on, PgVector: on, PgAudit: on}), cluster: clusterWith()},
		{name: "pg_cron enabled on an existing instance", custom: withExtensions(components.ExtensionsSpec{PgCron: on}), cluster: clusterWith(), wantReject: true},
		{name: "created with pg_cron", custom: withExtensions(components.ExtensionsSpec{PgCron: on}), cluster: clusterWith("pg-cron")},
		{name: "pg_repack enabled on an existing instance", custom: withExtensions(components.ExtensionsSpec{PgRepack: on}), cluster: clusterWith()},
		{name: "pg_partman enabled on an existing instance", custom: withExtensions(components.ExtensionsSpec{PgPartman: on}), cluster: clusterWith(), wantReject: true},
		{name: "pg_duckdb enabled on an existing instance", custom: withExtensions(components.ExtensionsSpec{PgDuckDB: on}), cluster: clusterWith(), wantReject: true},
		{name: "created with pg_duckdb", custom: withExtensions(components.ExtensionsSpec{PgDuckDB: on}), cluster: clusterWith("pg-duckdb")},
		{name: "created with pg_partman", custom: withExtensions(components.ExtensionsSpec{PgPartman: on}), cluster: clusterWith("pg-partman")},
		{name: "custom preload on existing instance", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{Name: "custom", PreloadLibraries: []string{"custom"}}}}), cluster: clusterWith(), wantReject: true},
		{name: "created with custom preload", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{Name: "custom", PreloadLibraries: []string{"custom"}}}}), cluster: clusterWith("custom")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var objects []client.Object
			if tt.cluster != nil {
				objects = append(objects, tt.cluster)
			}
			c, _ := newExtensionsTestContext(t, objects...)
			err := ValidateExtensionsAtCreation(c, tt.custom)
			if gotReject := err != nil; gotReject != tt.wantReject {
				t.Fatalf("rejected = %t, want %t (err: %v)", gotReject, tt.wantReject, err)
			}
		})
	}
}

func TestResolveExtensionImages(t *testing.T) {
	catalog := &cnpgv1.ClusterImageCatalog{
		ObjectMeta: metav1.ObjectMeta{
			Name: "extensions",
			Annotations: map[string]string{
				SQLVersionAnnotationPrefix + "18.age":              "1.8.0",
				SQLVersionAnnotationPrefix + "18.pg-cron":          "1.6",
				MinVersionAnnotationPrefix + "18.pg-cron":          "18.7",
				SQLVersionAnnotationPrefix + "18.pg-cron-pre-18-7": "1.5",
				ExtensionAnnotationPrefix + "18.pg-cron-pre-18-7":  "pg-cron",
				MaxVersionAnnotationPrefix + "18.pg-cron-pre-18-7": "18.7",
				ExtensionAnnotationPrefix + "18.pg-repack-a":       "pg-repack",
				ExtensionAnnotationPrefix + "18.pg-repack-b":       "pg-repack",
				MaxVersionAnnotationPrefix + "18.pg-repack-b":      "18.7",
				SQLVersionAnnotationPrefix + "19.pg-cron":          "1.6",
			},
		},
		Spec: cnpgv1.ImageCatalogSpec{Images: []cnpgv1.CatalogImage{
			{Major: 17, Image: "pg:17", Extensions: []cnpgv1.ExtensionConfiguration{{Name: "pg-ivm"}}},
			{Major: 18, Image: "pg:18", Extensions: []cnpgv1.ExtensionConfiguration{
				{Name: "age", ImageVolumeSource: corev1.ImageVolumeSource{Reference: "registry.example/age:1.8.0"}},
				{Name: "wal2json"},
				{Name: "pg-cron", ImageVolumeSource: corev1.ImageVolumeSource{Reference: "registry.example/pg-cron:new"}},
				{Name: "pg-cron-pre-18-7", ImageVolumeSource: corev1.ImageVolumeSource{Reference: "registry.example/pg-cron:old"}},
				{Name: "pg-repack-a"},
				{Name: "pg-repack-b"},
				{Name: "postgis"},
				{Name: "rum"},
				{Name: "documentdb"},
			}},
			{Major: 19, Image: "pg:19", Extensions: []cnpgv1.ExtensionConfiguration{
				{Name: "pg-cron", ImageVolumeSource: corev1.ImageVolumeSource{Reference: "registry.example/pg-cron:19"}},
			}},
		}},
	}
	cron := func(reference string) cnpgv1.ExtensionConfiguration {
		return cnpgv1.ExtensionConfiguration{Name: "pg-cron", ImageVolumeSource: corev1.ImageVolumeSource{Reference: reference}}
	}
	tests := []struct {
		name       string
		custom     *components.CNPGCustomSpec
		catalog    string
		version    string
		want       ExtensionImages
		wantErr    bool
		noCatalogs bool
	}{
		{name: "no image extensions need no catalog", custom: withExtensions(components.ExtensionsSpec{PgVector: on}), noCatalogs: true},
		{
			name:   "entries and SQL versions",
			custom: withExtensions(components.ExtensionsSpec{AGE: on, Wal2JSON: on, PgVector: on}),
			want: ExtensionImages{
				"age":      {Config: catalog.Spec.Images[1].Extensions[0], SQLVersion: "1.8.0"},
				"wal2json": {Config: catalog.Spec.Images[1].Extensions[1]},
			},
		},
		{
			name: "build for releases before the maximum, under the extension name", custom: withExtensions(components.ExtensionsSpec{PgCron: on}),
			version: "18.6", want: ExtensionImages{"pg-cron": {Config: cron("registry.example/pg-cron:old"), SQLVersion: "1.5"}},
		},
		{
			name: "build from the minimum", custom: withExtensions(components.ExtensionsSpec{PgCron: on}),
			version: "18.7", want: ExtensionImages{"pg-cron": {Config: cron("registry.example/pg-cron:new"), SQLVersion: "1.6"}},
		},
		{
			name: "minimum compares numerically", custom: withExtensions(components.ExtensionsSpec{PgCron: on}),
			version: "18.10", want: ExtensionImages{"pg-cron": {Config: cron("registry.example/pg-cron:new"), SQLVersion: "1.6"}},
		},
		{
			name: "PostgreSQL 19 build", custom: withExtensions(components.ExtensionsSpec{PgCron: on}),
			version: "19.0", want: ExtensionImages{"pg-cron": {Config: cron("registry.example/pg-cron:19"), SQLVersion: "1.6"}},
		},
		{name: "overlapping entries", custom: withExtensions(components.ExtensionsSpec{PgRepack: on}), version: "18.6", wantErr: true},
		{
			name: "range leaves one entry", custom: withExtensions(components.ExtensionsSpec{PgRepack: on}), version: "18.7",
			want: ExtensionImages{"pg-repack": {Config: cnpgv1.ExtensionConfiguration{Name: "pg-repack"}}},
		},
		{name: "missing for the major", custom: withExtensions(components.ExtensionsSpec{PgIVM: on}), wantErr: true},
		{name: "missing catalog", custom: withExtensions(components.ExtensionsSpec{AGE: on}), catalog: "other", wantErr: true},
		{
			name: "custom catalog entry",
			custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{
				Name:       "age",
				SQLVersion: "1.8.1",
			}}}),
			want: ExtensionImages{
				"age": {Config: cnpgv1.ExtensionConfiguration{
					Name:              "age",
					ImageVolumeSource: corev1.ImageVolumeSource{Reference: "registry.example/age:1.8.0"},
				}, SQLVersion: "1.8.1"},
			},
		},
		{
			name: "custom direct image needs no catalog",
			custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{
				Name:             "custom",
				Image:            &corev1.ImageVolumeSource{Reference: "registry.example/custom@sha256:0123"},
				SQLVersion:       "1.2",
				PreloadLibraries: []string{"custom"},
			}}}),
			noCatalogs: true,
			want: ExtensionImages{
				"custom": {Config: cnpgv1.ExtensionConfiguration{
					Name:              "custom",
					ImageVolumeSource: corev1.ImageVolumeSource{Reference: "registry.example/custom@sha256:0123"},
				}, SQLVersion: "1.2"},
			},
		},
		{
			name:    "documentdb resolves dependency images",
			custom:  withExtensions(components.ExtensionsSpec{DocumentDB: on}),
			version: "18.7",
			want: ExtensionImages{
				"documentdb": {Config: cnpgv1.ExtensionConfiguration{Name: "documentdb"}},
				"pg-cron":    {Config: cnpgv1.ExtensionConfiguration{Name: "pg-cron", ImageVolumeSource: corev1.ImageVolumeSource{Reference: "registry.example/pg-cron:new"}}, SQLVersion: "1.6"},
				"postgis":    {Config: cnpgv1.ExtensionConfiguration{Name: "postgis"}},
				"rum":        {Config: cnpgv1.ExtensionConfiguration{Name: "rum"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var objects []client.Object
			if !tt.noCatalogs {
				objects = append(objects, catalog.DeepCopy())
			}

			c, _ := newExtensionsTestContext(t, objects...)
			name := cmp.Or(tt.catalog, "extensions")
			got, err := ResolveExtensionImages(c, name, tt.custom, cmp.Or(tt.version, "18.4"), "")
			if (err != nil) != tt.wantErr {
				t.Fatalf("ResolveExtensionImages() error = %v, wantErr %t", err, tt.wantErr)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ResolveExtensionImages() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestApplyAndBuildCustomExtensions(t *testing.T) {
	custom := withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{
		Name:             "catalog-extension",
		SQLName:          "catalog_sql",
		SQLVersion:       "2.1",
		SQLSchema:        "public",
		PreloadLibraries: []string{"catalog_sql"},
	}}})
	images := ExtensionImages{
		"catalog-extension": {
			Config: cnpgv1.ExtensionConfiguration{
				Name:              "catalog-extension",
				ImageVolumeSource: corev1.ImageVolumeSource{Reference: "registry.example/catalog@sha256:0123"},
			},
		},
	}

	pg := &cnpgv1.Cluster{}
	ApplyExtensions(pg, custom, images)
	if len(pg.Spec.PostgresConfiguration.Extensions) != 1 ||
		pg.Spec.PostgresConfiguration.Extensions[0].Name != "catalog-extension" {
		t.Fatalf("custom extension not mounted: %+v", pg.Spec.PostgresConfiguration.Extensions)
	}
	if !slices.Contains(pg.Spec.PostgresConfiguration.AdditionalLibraries, "catalog_sql") {
		t.Fatalf("custom preload library not added: %v", pg.Spec.PostgresConfiguration.AdditionalLibraries)
	}

	db := BuildExtensionsDatabase("pg", custom, ExtensionImages{
		"catalog-extension": {SQLVersion: "2.1"},
	})
	if db == nil || len(db.Spec.Extensions) != 1 {
		t.Fatalf("custom extension database = %+v", db)
	}
	got := db.Spec.Extensions[0]
	if got.Name != "catalog_sql" || got.Version != "2.1" || got.Schema != "public" {
		t.Fatalf("custom extension spec = %+v", got)
	}
}

func TestApplyAndBuildDocumentDB(t *testing.T) {
	custom := withExtensions(components.ExtensionsSpec{DocumentDB: on})
	images := ExtensionImages{
		"documentdb": {Config: cnpgv1.ExtensionConfiguration{Name: "documentdb"}, SQLVersion: "1.2-0"},
		"pg-cron":    {Config: cnpgv1.ExtensionConfiguration{Name: "pg-cron"}, SQLVersion: "1.6"},
		"postgis":    {Config: cnpgv1.ExtensionConfiguration{Name: "postgis"}, SQLVersion: "3.7.0"},
		"rum":        {Config: cnpgv1.ExtensionConfiguration{Name: "rum"}, SQLVersion: "1.3"},
	}

	pg := &cnpgv1.Cluster{}
	ApplyExtensions(pg, custom, images)
	wantImages := []string{"documentdb", "pg-cron", "postgis", "rum"}
	for _, name := range wantImages {
		if !slices.ContainsFunc(pg.Spec.PostgresConfiguration.Extensions, func(config cnpgv1.ExtensionConfiguration) bool { return config.Name == name }) {
			t.Errorf("DocumentDB did not mount %s: %+v", name, pg.Spec.PostgresConfiguration.Extensions)
		}
	}
	for _, library := range []string{"pg_cron", "pg_documentdb_core", "pg_documentdb", "pg_documentdb_extended_rum"} {
		if !slices.Contains(pg.Spec.PostgresConfiguration.AdditionalLibraries, library) {
			t.Errorf("DocumentDB did not preload %s", library)
		}
	}

	db := BuildExtensionsDatabase("pg", custom, images)
	wantSQL := []string{"pg_cron", "tsm_system_rows", "vector", "postgis", "rum", "documentdb_core", "documentdb_extended_rum", "documentdb"}
	if len(db.Spec.Extensions) != len(wantSQL) {
		t.Fatalf("DocumentDB SQL extensions = %+v", db.Spec.Extensions)
	}
	for i, name := range wantSQL {
		if db.Spec.Extensions[i].Name != name {
			t.Errorf("DocumentDB extension %d = %q, want %q", i, db.Spec.Extensions[i].Name, name)
		}
	}
	if db.Spec.Extensions[4].Schema != "public" || db.Spec.Extensions[5].Version != "1.2-0" {
		t.Errorf("DocumentDB SQL metadata = %+v", db.Spec.Extensions)
	}
}

func TestBuildExtensionsDatabase(t *testing.T) {
	if db := BuildExtensionsDatabase("my-pg", withExtensions(components.ExtensionsSpec{PgAudit: on, Wal2JSON: on}), nil); db != nil {
		t.Fatalf("expected no Database for extensions without CREATE EXTENSION, got %+v", db)
	}

	images := ExtensionImages{
		"postgis":   {SQLVersion: "3.6.4"},
		"pgrouting": {SQLVersion: "4.0.1"},
	}
	db := BuildExtensionsDatabase("my-pg", withExtensions(components.ExtensionsSpec{
		PgRouting: on, PostGIS: on, PgVector: on, PgAudit: on,
	}), images)
	if db.Spec.Name != "app" || db.Spec.Owner != "app" || db.Spec.ClusterRef.Name != "my-pg" {
		t.Fatalf("unexpected identity: name=%q owner=%q cluster=%q", db.Spec.Name, db.Spec.Owner, db.Spec.ClusterRef.Name)
	}
	if db.Spec.ReclaimPolicy != cnpgv1.DatabaseReclaimRetain {
		t.Fatalf("expected reclaim retain, got %q", db.Spec.ReclaimPolicy)
	}
	want := []cnpgv1.ExtensionSpec{
		{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "postgis", Ensure: cnpgv1.EnsurePresent}, Version: "3.6.4"},
		{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "pgrouting", Ensure: cnpgv1.EnsurePresent}, Version: "4.0.1"},
		{DatabaseObjectSpec: cnpgv1.DatabaseObjectSpec{Name: "vector", Ensure: cnpgv1.EnsurePresent}},
	}
	if len(db.Spec.Extensions) != len(want) {
		t.Fatalf("extensions = %+v, want %+v", db.Spec.Extensions, want)
	}
	for i := range want {
		if db.Spec.Extensions[i] != want[i] {
			t.Errorf("extension %d = %+v, want %+v", i, db.Spec.Extensions[i], want[i])
		}
	}

	custom := withExtensions(components.ExtensionsSpec{PgVector: on})
	custom.Bootstrap = &components.BootstrapConfiguration{
		InitDB: &cnpgv1.BootstrapInitDB{Database: "embeddings", Owner: "ml"},
	}
	db = BuildExtensionsDatabase("my-pg", custom, nil)
	if db.Spec.Name != "embeddings" || db.Spec.Owner != "ml" {
		t.Fatalf("unexpected identity: name=%q owner=%q", db.Spec.Name, db.Spec.Owner)
	}

	custom.Managed = &cnpgv1.ManagedConfiguration{Roles: []cnpgv1.RoleConfiguration{
		{Name: "reporting", Ensure: cnpgv1.EnsurePresent},
		{Name: "retired", Ensure: cnpgv1.EnsureAbsent},
	}}
	db = BuildExtensionsDatabase("my-pg", custom, nil)
	wantConnect := []cnpgv1.UsageSpec{
		{Name: "reporting", Type: cnpgv1.GrantUsageSpecType},
	}
	if db.Spec.Permissions == nil || !reflect.DeepEqual(db.Spec.Permissions.Connect, wantConnect) {
		t.Fatalf("managed role permissions = %+v, want %+v", db.Spec.Permissions, wantConnect)
	}

	custom.Managed = &cnpgv1.ManagedConfiguration{Roles: []cnpgv1.RoleConfiguration{
		{Name: "retired", Ensure: cnpgv1.EnsureAbsent},
	}}
	custom.Extensions = nil
	if db := BuildExtensionsDatabase("my-pg", custom, nil); db != nil {
		t.Fatalf("expected no Database for absent managed roles only, got %+v", db)
	}
}

func TestSyncExtensionsDatabase(t *testing.T) {
	c, cl := newExtensionsTestContext(t)
	if err := SyncExtensionsDatabase(c, withExtensions(components.ExtensionsSpec{PgVector: on}), nil); err != nil {
		t.Fatalf("SyncExtensionsDatabase: %v", err)
	}

	db := &cnpgv1.Database{}
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "pg-extensions"}, db); err != nil {
		t.Fatalf("get Database: %v", err)
	}
	if len(db.Spec.Extensions) != 1 || db.Spec.Extensions[0].Name != "vector" {
		t.Errorf("extensions = %+v, want vector", db.Spec.Extensions)
	}
	if len(db.OwnerReferences) != 1 || db.OwnerReferences[0].Name != "pg" {
		t.Errorf("ownerReferences = %+v, want the Instance", db.OwnerReferences)
	}

	c, cl = newExtensionsTestContext(t)
	managed := &components.CNPGCustomSpec{Managed: &cnpgv1.ManagedConfiguration{
		Roles: []cnpgv1.RoleConfiguration{{Name: "cert_user"}},
	}}
	if err := SyncExtensionsDatabase(c, managed, nil); err != nil {
		t.Fatalf("SyncExtensionsDatabase with managed roles: %v", err)
	}
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "pg-extensions"}, db); err != nil {
		t.Fatalf("get managed-role Database: %v", err)
	}
	if db.Spec.Permissions == nil || len(db.Spec.Permissions.Connect) != 1 ||
		db.Spec.Permissions.Connect[0].Name != "cert_user" {
		t.Errorf("managed role permissions = %+v", db.Spec.Permissions)
	}

	c, cl = newExtensionsTestContext(t)
	if err := SyncExtensionsDatabase(c, nil, nil); err != nil {
		t.Fatalf("SyncExtensionsDatabase without extensions: %v", err)
	}
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "pg-extensions"}, db); err == nil {
		t.Error("expected no Database without extensions")
	}
}

func TestValidateExtensionsNotDisabled(t *testing.T) {
	tests := []struct {
		name       string
		custom     *components.CNPGCustomSpec
		created    []string
		wantReject bool
	}{
		{name: "never enabled"},
		{name: "enabling on a fresh instance", custom: withExtensions(components.ExtensionsSpec{PgVector: on})},
		{name: "enabling one more", custom: withExtensions(components.ExtensionsSpec{TimescaleDB: on, PgVector: on}), created: []string{"timescaledb"}},
		{name: "kept", custom: withExtensions(components.ExtensionsSpec{PgVector: on}), created: []string{"vector"}},
		{name: "pgvector disabled", created: []string{"vector"}, wantReject: true},
		{name: "timescaledb disabled, pgvector kept", custom: withExtensions(components.ExtensionsSpec{PgVector: on}), created: []string{"timescaledb", "vector"}, wantReject: true},
		{name: "timescaledb kept by the community edition", custom: withExtensions(components.ExtensionsSpec{TimescaleDBCommunity: on}), created: []string{"timescaledb"}},
		{name: "operator-managed pgaudit disabled", custom: withExtensions(components.ExtensionsSpec{PgVector: on}), created: []string{"vector"}},
		{name: "documentdb keeps postgis dependency", custom: withExtensions(components.ExtensionsSpec{DocumentDB: on}), created: []string{"postgis", "rum", "documentdb"}},
		{name: "custom kept", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{Name: "custom", SQLName: "custom"}}}), created: []string{"custom"}},
		{name: "custom entry for a toggle's extension kept", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{Name: "pgvector", SQLName: "vector"}}}), created: []string{"vector"}},
		{name: "custom entry for a toggle's extension removed", custom: withExtensions(components.ExtensionsSpec{Custom: []components.CustomExtension{{Name: "h3", SQLName: "h3"}}}), created: []string{"h3", "vector"}, wantReject: true},
		{name: "custom removed", custom: withExtensions(components.ExtensionsSpec{}), created: []string{"custom"}, wantReject: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var objects []client.Object
			if tt.created != nil {
				objects = append(objects, extensionsDatabase(1, 1, true, tt.created...))
			}
			c, _ := newExtensionsTestContext(t, objects...)
			err := ValidateExtensionsNotDisabled(c, tt.custom)
			if gotReject := err != nil; gotReject != tt.wantReject {
				t.Fatalf("rejected = %t, want %t (err: %v)", gotReject, tt.wantReject, err)
			}
		})
	}
}

func TestExtensionsWait(t *testing.T) {
	pgvector := withExtensions(components.ExtensionsSpec{PgVector: on})
	managed := &components.CNPGCustomSpec{Managed: &cnpgv1.ManagedConfiguration{
		Roles: []cnpgv1.RoleConfiguration{{Name: "reporting"}},
	}}
	pendingPermission := extensionsDatabase(1, 1, true)
	pendingPermission.Status.Permissions = []cnpgv1.DatabasePermissionStatus{{
		Privilege: "CONNECT", Name: "reporting", Applied: false,
	}}
	tests := []struct {
		name        string
		custom      *components.CNPGCustomSpec
		db          *cnpgv1.Database
		wantBlocked bool
	}{
		{name: "no extensions enabled"},
		{name: "only extensions without CREATE EXTENSION", custom: withExtensions(components.ExtensionsSpec{PgAudit: on})},
		{name: "Database missing", custom: pgvector, wantBlocked: true},
		{name: "status from a previous generation", custom: pgvector, db: extensionsDatabase(2, 1, true, "vector"), wantBlocked: true},
		{name: "extension not applied", custom: pgvector, db: extensionsDatabase(1, 1, false, "vector"), wantBlocked: true},
		{name: "extension applied", custom: pgvector, db: extensionsDatabase(1, 1, true, "vector")},
		{name: "managed role Database missing", custom: managed, wantBlocked: true},
		{name: "managed role permission pending", custom: managed, db: pendingPermission, wantBlocked: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var objects []client.Object
			if tt.db != nil {
				objects = append(objects, tt.db)
			}
			c, _ := newExtensionsTestContext(t, objects...)
			wait := ExtensionsWait(c, tt.custom)
			if blocked := wait != ""; blocked != tt.wantBlocked {
				t.Fatalf("blocked = %t, want %t (waiting for: %q)", blocked, tt.wantBlocked, wait)
			}
		})
	}
}
