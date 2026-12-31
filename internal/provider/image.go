package provider

import (
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"

	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

// resolveEngineImage picks the Cluster image: an explicit engine.Image override,
// else the catalog image for engine.Version, else the component default.
func resolveEngineImage(engine oecorev1.ComponentSpec, spec *oecorev1.ProviderSpec) string {
	if engine.Image != "" {
		return engine.Image
	}
	if engine.Version != "" {
		if image := controller.GetImageForVersion(spec, common.ComponentEngine, engine.Version); image != "" {
			return image
		}
	}
	return controller.GetDefaultImageForComponent(spec, common.ComponentEngine)
}
