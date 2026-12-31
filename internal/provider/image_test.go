package provider

import (
	"testing"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"

	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

func TestResolveEngineImage(t *testing.T) {
	const (
		defaultImage = "ghcr.io/cloudnative-pg/postgresql:18.7-standard-trixie"
		v17Image     = "ghcr.io/cloudnative-pg/postgresql:17.10-standard-trixie"
		v19Image     = "ghcr.io/cloudnative-pg/postgresql:19.0-standard-trixie"
		override     = "example.com/custom-pg:1"
	)
	spec := &oecorev1.ProviderSpec{
		Components: map[string]oecorev1.Component{
			common.ComponentEngine: {Type: common.ComponentTypePostgresql},
		},
		ComponentTypes: map[string]oecorev1.ComponentType{
			common.ComponentTypePostgresql: {
				DefaultVersion: "18.7",
				Versions: []oecorev1.ComponentVersion{
					{Version: "17.10", Image: v17Image},
					{Version: "18.7", Image: defaultImage},
					{Version: "19.0", Image: v19Image},
				},
			},
		},
	}

	tests := []struct {
		name   string
		engine oecorev1.ComponentSpec
		want   string
	}{
		{
			name:   "image override wins over version and default",
			engine: oecorev1.ComponentSpec{Image: override, Version: "17.10"},
			want:   override,
		},
		{
			name:   "engine.version selects catalog image",
			engine: oecorev1.ComponentSpec{Version: "17.10"},
			want:   v17Image,
		},
		{
			name:   "PostgreSQL 19 selects catalog image",
			engine: oecorev1.ComponentSpec{Version: "19.0"},
			want:   v19Image,
		},
		{
			name:   "unknown version falls back to default",
			engine: oecorev1.ComponentSpec{Version: "9.6"},
			want:   defaultImage,
		},
		{
			name:   "empty version uses component default",
			engine: oecorev1.ComponentSpec{},
			want:   defaultImage,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveEngineImage(tt.engine, spec)
			if got != tt.want {
				t.Fatalf("resolveEngineImage() = %q, want %q", got, tt.want)
			}
		})
	}
}
