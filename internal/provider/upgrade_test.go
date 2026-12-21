package provider

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
)

func TestCheckUpgradeOperatorCompatibility(t *testing.T) {
	tests := []struct {
		name         string
		target       string
		deployment   *appsv1.Deployment
		wantSeverity controller.UpgradeSeverity
		wantReason   string
	}{
		{
			name:       "same minor patch upgrade",
			target:     "1.31.0",
			deployment: operatorDeployment("ghcr.io/cloudnative-pg/cloudnative-pg:1.31.0"),
		},
		{
			name:       "adjacent minor upgrade",
			target:     "1.31.0",
			deployment: operatorDeployment("ghcr.io/cloudnative-pg/cloudnative-pg:v1.30.2@sha256:abcdef"),
		},
		{
			name:         "operator downgrade blocked",
			target:       "1.30.2",
			deployment:   operatorDeployment("ghcr.io/cloudnative-pg/cloudnative-pg:1.31.0"),
			wantSeverity: controller.UpgradeError,
			wantReason:   reasonOperatorUpgradeUnsupported,
		},
		{
			name:         "skipped minor blocked",
			target:       "1.31.0",
			deployment:   operatorDeployment("ghcr.io/cloudnative-pg/cloudnative-pg:1.29.1"),
			wantSeverity: controller.UpgradeError,
			wantReason:   reasonOperatorUpgradeUnsupported,
		},
		{
			name:         "major change blocked",
			target:       "2.0.0",
			deployment:   operatorDeployment("ghcr.io/cloudnative-pg/cloudnative-pg:1.31.0"),
			wantSeverity: controller.UpgradeError,
			wantReason:   reasonOperatorUpgradeUnsupported,
		},
		{
			name:         "missing deployment warns",
			target:       "1.31.0",
			wantSeverity: controller.UpgradeWarning,
			wantReason:   reasonOperatorUpgradeUnverified,
		},
		{
			name:         "invalid image version warns",
			target:       "1.31.0",
			deployment:   operatorDeployment("ghcr.io/cloudnative-pg/cloudnative-pg:latest"),
			wantSeverity: controller.UpgradeWarning,
			wantReason:   reasonOperatorUpgradeUnverified,
		},
		{
			name:         "missing target warns",
			deployment:   operatorDeployment("ghcr.io/cloudnative-pg/cloudnative-pg:1.30.2"),
			wantSeverity: controller.UpgradeWarning,
			wantReason:   reasonOperatorUpgradeUnverified,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(targetOperatorVersionEnv, tt.target)
			t.Setenv(operatorDeploymentNameEnv, defaultOperatorDeployment)
			t.Setenv(providerNamespaceEnv, "provider-system")

			var objects []client.Object
			if tt.deployment != nil {
				objects = append(objects, tt.deployment)
			}
			h := upgradeHookContext(t, objects...)
			issues := New().CheckUpgrade(h, nil, nil)

			if tt.wantReason == "" {
				assert.Empty(t, issues)
				return
			}
			require.Len(t, issues, 1)
			assert.Equal(t, tt.wantSeverity, issues[0].Severity)
			assert.Equal(t, tt.wantReason, issues[0].Reason)
		})
	}
}

func TestOperatorImageVersion(t *testing.T) {
	assert.Equal(t, "1.31.0", operatorImageVersion("ghcr.io/cloudnative-pg/cloudnative-pg:v1.31.0@sha256:abc"))
	assert.Equal(t, "1.31.0", operatorImageVersion("registry.example:5000/cloudnative-pg:1.31.0"))
	assert.Empty(t, operatorImageVersion("ghcr.io/cloudnative-pg/cloudnative-pg"))
}

func upgradeHookContext(t *testing.T, objects ...client.Object) *controller.HookContext {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, appsv1.AddToScheme(scheme))
	return controller.NewHookContext(context.Background(),
		fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build(),
		"provider-cloudnative-pg",
	)
}

func operatorDeployment(image string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: defaultOperatorDeployment, Namespace: "provider-system"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "manager", Image: image}},
		}}},
	}
}
