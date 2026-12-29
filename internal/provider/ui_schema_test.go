package provider

import (
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"

	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

// uiFields returns every component of the generated UI schemas that writes a
// path.
func uiFields(t *testing.T) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(providerSpecPath)
	require.NoError(t, err)
	var provider struct {
		Spec struct {
			UISchema map[string]any `json:"uiSchema"`
		} `json:"spec"`
	}
	require.NoError(t, yaml.Unmarshal(data, &provider))
	require.NotEmpty(t, provider.Spec.UISchema)

	var fields []map[string]any
	var walk func(any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if _, ok := n["path"].(string); ok {
				fields = append(fields, n)
			}
			for _, v := range n {
				walk(v)
			}
		case []any:
			for _, v := range n {
				walk(v)
			}
		}
	}
	walk(provider.Spec.UISchema)
	return fields
}

func TestUIExtensionsUseCategoryAccordions(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(providerSpecPath)
	require.NoError(t, err)
	var provider struct {
		Spec struct {
			UISchema map[string]any `json:"uiSchema"`
		} `json:"spec"`
	}
	require.NoError(t, yaml.Unmarshal(data, &provider))

	topology, ok := provider.Spec.UISchema["replicaSet"].(map[string]any)
	require.True(t, ok)
	sections, ok := topology["sections"].(map[string]any)
	require.True(t, ok)
	extensions, ok := sections["extensions"].(map[string]any)
	require.True(t, ok)
	categories, ok := extensions["components"].(map[string]any)
	require.True(t, ok)

	want := map[string][]string{
		"observability":          {"pgaudit", "pgStatStatements", "hypopg"},
		"timeSeriesAnalytics":    {"timescaledb", "timescaledbCommunity", "pgduckdb", "hll", "extraWindowFunctions", "firstLastAgg", "tdigest"},
		"geospatial":             {"postgis", "pgrouting", "q3c"},
		"searchAI":               {"pgvector", "prefix"},
		"dataIntegration":        {"wal2json", "pgjsonschema", "pgcsv"},
		"schedulingMaintenance":  {"pgcron", "pgrepack", "pgpartman"},
		"developmentDiagnostics": {"pgtap", "pgdirtyread", "tablelog", "toastinfo"},
		"graphMaterializedViews": {"pgivm", "age", "documentdb", "pguuidv7", "ip4r", "roaringbitmap", "asn1oid", "debversion", "numeral", "rational", "timestamp9", "unit"},
	}
	require.Len(t, categories, len(want))

	for name, wantToggles := range want {
		category, ok := categories[name].(map[string]any)
		require.True(t, ok, name)
		assert.Equal(t, "accordion", category["groupType"], name)
		components, ok := category["components"].(map[string]any)
		require.True(t, ok, name)
		fields, ok := components["extensionToggles"].(map[string]any)
		require.True(t, ok, name)
		toggles, ok := fields["components"].(map[string]any)
		require.True(t, ok, name)
		require.Len(t, toggles, len(wantToggles), name)
		for _, toggle := range wantToggles {
			assert.Contains(t, toggles, toggle, name)
		}
	}
}

// resourceField matches the paths of CPU, memory and disk quantities: the
// resources of a component, its storage, and the WAL disk.
var resourceField = regexp.MustCompile(
	`^spec\.components\.(\w+)\.(?:resources\.(?:limits|requests)\.(cpu|memory)|storage\.(size)|parameters\.walStorage\.(size))$`)

// wantMemoryUnit is the unit of each component's memory fields: PgBouncer
// needs little memory, and a fraction of a Gi is not a whole number of bytes.
var wantMemoryUnit = map[string]string{
	common.ComponentEngine: "Gi",
	common.ComponentProxy:  "Mi",
}

func quantity(t *testing.T, path string, v any, unit string) resource.Quantity {
	t.Helper()
	n, ok := v.(float64)
	require.True(t, ok, "%s: %v is not a number", path, v)
	q, err := resource.ParseQuantity(strconv.FormatFloat(n, 'f', -1, 64) + unit)
	require.NoError(t, err, "%s writes %v%s", path, n, unit)
	return q
}

// Resource fields are quantity fields: the form holds a number in the field's
// unit and writes a quantity string, so a fractional CPU ("0.5") reaches the
// API as a string it accepts. CPU is in cores (no unit); memory and disk carry
// their unit. The smallest value and the default a component's fields offer
// must pass the provider's own resource validation.
func TestUIResourceFieldsAreQuantities(t *testing.T) {
	t.Parallel()
	minimums := map[string]*corev1.ResourceRequirements{}
	defaults := map[string]*corev1.ResourceRequirements{}
	requirements := func(set map[string]*corev1.ResourceRequirements, component string) *corev1.ResourceRequirements {
		if set[component] == nil {
			set[component] = &corev1.ResourceRequirements{Requests: corev1.ResourceList{}, Limits: corev1.ResourceList{}}
		}
		return set[component]
	}

	var checked int
	for _, field := range uiFields(t) {
		path := field["path"].(string)
		m := resourceField.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		checked++
		component, kind := m[1], m[2]+m[3]+m[4]

		require.Equal(t, "quantity", field["uiType"], path)
		params, _ := field["fieldParams"].(map[string]any)
		validation, _ := field["validation"].(map[string]any)
		assert.NotContains(t, params, "badge", path)
		assert.NotContains(t, params, "badgeToApi", path)

		unit, _ := params["unit"].(string)
		switch kind {
		case "cpu":
			assert.Empty(t, unit, "%s is in cores", path)
			assert.Equal(t, "CPU", params["unitLabel"], path)
			assert.InDelta(t, 0.001, validation["multipleOf"], 0, "%s takes millicore precision, as Validate does", path)
		case "memory":
			assert.Equal(t, wantMemoryUnit[component], unit, path)
		default:
			assert.Equal(t, "Gi", unit, path)
			assert.Equal(t, true, validation["int"], "%s takes whole Gi", path)
		}

		minimum := quantity(t, path, validation["min"], unit)
		assert.Positive(t, minimum.Sign(), "%s min", path)
		var def *resource.Quantity
		if v, ok := params["defaultValue"]; ok {
			q := quantity(t, path, v, unit)
			def = &q
			assert.GreaterOrEqual(t, q.Cmp(minimum), 0, "%s default %s is below its min %s", path, q.String(), minimum.String())
		}

		if kind == "cpu" || kind == "memory" {
			// Requests and limits share their bounds, so one value stands for both.
			name := corev1.ResourceName(kind)
			mins := requirements(minimums, component)
			mins.Requests[name], mins.Limits[name] = minimum, minimum
			if def != nil {
				defs := requirements(defaults, component)
				defs.Requests[name], defs.Limits[name] = *def, *def
			}
		}
	}
	require.Positive(t, checked)

	for name, set := range map[string]map[string]*corev1.ResourceRequirements{"min": minimums, "defaultValue": defaults} {
		for _, component := range []string{common.ComponentEngine, common.ComponentProxy} {
			require.Contains(t, set, component, "%s resources of %s", name, component)
			assert.NoError(t, cnpg.ValidateResources(set[component]), "the %s resources the UI offers for %s", name, component)
		}
		assert.Empty(t, cnpg.ValidateEngineMinimums(enginePath, corev1alpha1.ComponentSpec{Resources: set[common.ComponentEngine]}),
			"the %s engine resources the UI offers", name)
	}
}

// OpenTelemetry UI options and regexes must match ValidateOpenTelemetry:
// CloudNativePG accepts only http/protobuf and grpc, Secret names are
// DNS-1123 subdomains, and Secret keys follow Kubernetes key rules.
func TestUIOpenTelemetryFieldsMatchValidate(t *testing.T) {
	t.Parallel()

	wantProtocol := map[string]bool{"http/protobuf": true, "grpc": true}
	secretName := regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
	secretKey := regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)

	var sawProtocol, sawEndpoint bool
	for _, field := range uiFields(t) {
		path, _ := field["path"].(string)
		validation, _ := field["validation"].(map[string]any)
		params, _ := field["fieldParams"].(map[string]any)
		switch path {
		case "spec.parameters.opentelemetry.endpoint":
			sawEndpoint = true
			regex, _ := validation["regex"].(map[string]any)
			assert.Equal(t, `^(|\S+)$`, regex["pattern"], path)
			in := &corev1alpha1.Instance{}
			in.Spec.Parameters = &runtime.RawExtension{Raw: []byte(`{"opentelemetry":{"endpoint":"https://otel:4318"}}`)}
			assert.Empty(t, cnpg.ValidateOpenTelemetry(in), path)
		case "spec.parameters.opentelemetry.protocol":
			sawProtocol = true
			options, _ := params["options"].([]any)
			got := map[string]bool{}
			for _, opt := range options {
				m, _ := opt.(map[string]any)
				got[m["value"].(string)] = true
			}
			assert.Equal(t, wantProtocol, got, path)
			for protocol := range wantProtocol {
				in := &corev1alpha1.Instance{}
				in.Spec.Parameters = &runtime.RawExtension{Raw: []byte(`{"opentelemetry":{"endpoint":"https://otel:4318","protocol":"` + protocol + `"}}`)}
				assert.Empty(t, cnpg.ValidateOpenTelemetry(in), protocol)
			}
			in := &corev1alpha1.Instance{}
			in.Spec.Parameters = &runtime.RawExtension{Raw: []byte(`{"opentelemetry":{"endpoint":"https://otel:4318","protocol":"http/json"}}`)}
			assert.NotEmpty(t, cnpg.ValidateOpenTelemetry(in))
		case "spec.parameters.opentelemetry.headersSecretRef.name",
			"spec.parameters.opentelemetry.caSecretRef.name",
			"spec.parameters.opentelemetry.clientCertificateSecretName":
			regex, _ := validation["regex"].(map[string]any)
			pattern, _ := regex["pattern"].(string)
			assert.Equal(t, secretName.String(), pattern, path)
		case "spec.parameters.opentelemetry.headersSecretRef.key",
			"spec.parameters.opentelemetry.caSecretRef.key":
			regex, _ := validation["regex"].(map[string]any)
			pattern, _ := regex["pattern"].(string)
			assert.Equal(t, secretKey.String(), pattern, path)
		}
	}
	assert.True(t, sawEndpoint)
	assert.True(t, sawProtocol)
}
