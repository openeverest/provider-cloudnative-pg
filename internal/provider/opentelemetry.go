package provider

import (
	"fmt"

	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-cloudnative-pg/definition"
	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
)

// ensureOpenTelemetrySecrets waits for the Secrets the OTLP export reads.
// A missing Secret or key would leave the instance pods unable to start.
func ensureOpenTelemetrySecrets(c *controller.Context, otel *definition.OpenTelemetryParameters) error {
	for _, check := range cnpg.OpenTelemetrySecretChecks(otel) {
		secret, err := optionalSecret(c, check.Name)
		if err != nil {
			return fmt.Errorf("get Secret %q: %w", check.Name, err)
		}
		if secret == nil {
			return controller.WaitFor(fmt.Sprintf("Waiting for the Secret %s of %s", check.Name, check.Path))
		}
		for _, key := range check.Keys {
			if len(secret.Data[key]) == 0 {
				return fmt.Errorf("Secret %q has no %s key, which %s needs", check.Name, key, check.Path)
			}
		}
	}
	return nil
}

// validateOpenTelemetrySecrets checks the Secrets the export refers to,
// once they exist: Sync waits for a missing one.
func validateOpenTelemetrySecrets(c *controller.Context, otel *definition.OpenTelemetryParameters) (field.ErrorList, error) {
	var errs field.ErrorList
	for _, check := range cnpg.OpenTelemetrySecretChecks(otel) {
		secret, err := optionalSecret(c, check.Name)
		if err != nil {
			return nil, err
		}
		if secret == nil {
			continue
		}
		for _, key := range check.Keys {
			if len(secret.Data[key]) == 0 {
				errs = append(errs, field.Invalid(check.Path, check.Name,
					fmt.Sprintf("Secret %q has no %s key", check.Name, key)))
			}
		}
	}
	return errs, nil
}
