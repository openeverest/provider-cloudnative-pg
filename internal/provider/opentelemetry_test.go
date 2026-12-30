package provider

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-cloudnative-pg/definition"
	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

func otelContext(t *testing.T, objects ...client.Object) *controller.Context {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, cnpgv1.AddToScheme, corev1alpha1.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	instance := &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace, UID: "uid"}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append([]client.Object{instance}, objects...)...).Build()
	return controller.NewContext(context.Background(), cl, instance, common.ProviderName)
}

func TestEnsureOpenTelemetrySecrets(t *testing.T) {
	otel := &definition.OpenTelemetryParameters{
		Endpoint: "https://otel:4318",
		HeadersSecretRef: &definition.OpenTelemetrySecretKeyRef{
			Name: "otel-auth", Key: cnpg.DefaultOpenTelemetryHeadersKey,
		},
		CASecretRef: &definition.OpenTelemetrySecretKeyRef{
			Name: "otel-ca", Key: cnpg.DefaultOpenTelemetryCAKey,
		},
	}

	t.Run("waits for a missing Secret", func(t *testing.T) {
		err := ensureOpenTelemetrySecrets(otelContext(t), otel)
		require.Error(t, err)
		assert.True(t, controller.IsWaitError(err))
		assert.Contains(t, err.Error(), "otel-auth")
	})

	t.Run("rejects a Secret without the key", func(t *testing.T) {
		auth := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "otel-auth", Namespace: testNamespace},
			Data:       map[string][]byte{"token": []byte("secret")},
		}
		err := ensureOpenTelemetrySecrets(otelContext(t, auth), otel)
		require.Error(t, err)
		assert.False(t, controller.IsWaitError(err))
		assert.Contains(t, err.Error(), cnpg.DefaultOpenTelemetryHeadersKey)
	})

	t.Run("accepts Secrets that hold the keys", func(t *testing.T) {
		auth := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "otel-auth", Namespace: testNamespace},
			Data:       map[string][]byte{cnpg.DefaultOpenTelemetryHeadersKey: []byte("Authorization=Bearer%20token")},
		}
		ca := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "otel-ca", Namespace: testNamespace},
			Data:       map[string][]byte{cnpg.DefaultOpenTelemetryCAKey: []byte("-----BEGIN CERTIFICATE-----")},
		}
		require.NoError(t, ensureOpenTelemetrySecrets(otelContext(t, auth, ca), otel))
	})
}

func TestValidateOpenTelemetrySecrets(t *testing.T) {
	otel := &definition.OpenTelemetryParameters{
		HeadersSecretRef: &definition.OpenTelemetrySecretKeyRef{
			Name: "otel-auth", Key: cnpg.DefaultOpenTelemetryHeadersKey,
		},
	}
	auth := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "otel-auth", Namespace: testNamespace},
		Data:       map[string][]byte{"other": []byte("x")},
	}
	errs, err := validateOpenTelemetrySecrets(otelContext(t, auth), otel)
	require.NoError(t, err)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "spec.parameters.opentelemetry.headersSecretRef")
}
