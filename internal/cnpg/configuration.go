package cnpg

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/postgres"

	"github.com/openeverest/provider-cloudnative-pg/definition/components"
)

// parameterName matches a PostgreSQL configuration parameter name, as the
// CloudNativePG webhook does: a GUC name, optionally namespaced with one dot.
var parameterName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]*(\.[A-Za-z_][A-Za-z0-9_$]*)?$`)

// ApplyConfiguration merges the configuration parameter into
// postgresql.parameters, so everything that reads the user's parameters sees
// both. A parameter set in both is refused.
func ApplyConfiguration(custom *components.CNPGCustomSpec) error {
	if len(custom.Configuration) == 0 {
		return nil
	}
	if custom.PostgresConfiguration == nil {
		custom.PostgresConfiguration = &cnpgv1.PostgresConfiguration{}
	}
	merged := maps.Clone(custom.PostgresConfiguration.Parameters)
	if merged == nil {
		merged = map[string]string{}
	}
	for _, name := range slices.Sorted(maps.Keys(custom.Configuration)) {
		if _, set := merged[name]; set {
			return fmt.Errorf("%s is set in both configuration and postgresql.parameters; keep one", name)
		}
		merged[name] = custom.Configuration[name]
	}
	custom.PostgresConfiguration.Parameters = merged
	return nil
}

// ValidateParameters mirrors the CloudNativePG webhook's checks of
// PostgreSQL parameters: valid names, and no parameter CloudNativePG manages
// itself unless it is set to the value CloudNativePG uses anyway.
func ValidateParameters(params map[string]string, custom *components.CNPGCustomSpec, engineVersion, instanceVersion string) error {
	if len(params) == 0 {
		return nil
	}
	major, _ := strconv.Atoi(postgresMajor(engineVersion, instanceVersion))
	managed := postgres.CreatePostgresqlConfiguration(postgres.ConfigurationInfo{
		Settings:             postgres.CnpgConfigurationSettings,
		MajorVersion:         major,
		UserSettings:         params,
		IsAlterSystemEnabled: custom.PostgresConfiguration != nil && custom.PostgresConfiguration.EnableAlterSystem,
	}).GetConfigurationParameters()

	var rejected []string
	for _, name := range slices.Sorted(maps.Keys(params)) {
		if !parameterName.MatchString(name) {
			return fmt.Errorf("%q is not a valid PostgreSQL parameter name", name)
		}
		if _, fixed := postgres.FixedConfigurationParameters[name]; !fixed {
			continue
		}
		if value, ok := managed[name]; !ok || value != params[name] {
			rejected = append(rejected, name)
		}
	}
	if len(rejected) > 0 {
		return fmt.Errorf("CloudNativePG manages these parameters itself, remove them: %s", strings.Join(rejected, ", "))
	}
	return nil
}
