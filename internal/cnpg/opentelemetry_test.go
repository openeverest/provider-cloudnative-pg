package cnpg

import (
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"

	"github.com/openeverest/provider-cloudnative-pg/definition"
)

func otelInstance(params string) *corev1alpha1.Instance {
	in := &corev1alpha1.Instance{}
	if params != "" {
		in.Spec.Parameters = &runtime.RawExtension{Raw: []byte(params)}
	}
	return in
}

func TestValidateOpenTelemetry(t *testing.T) {
	tests := []struct {
		name    string
		params  string
		wantErr string
	}{
		{name: "unset"},
		{name: "endpoint only", params: `{"opentelemetry":{"endpoint":"https://otel.observability.svc:4318"}}`},
		{name: "grpc host port", params: `{"opentelemetry":{"endpoint":"otel.observability.svc:4317","protocol":"grpc"}}`},
		{name: "headers and CA", params: `{"opentelemetry":{"endpoint":"https://otel:4317","protocol":"grpc","headersSecretRef":{"name":"otel-auth"},"caSecretRef":{"name":"otel-ca"}}}`},
		{name: "missing endpoint", params: `{"opentelemetry":{"protocol":"grpc"}}`, wantErr: "spec.parameters.opentelemetry.endpoint: Required"},
		{name: "unsupported protocol", params: `{"opentelemetry":{"endpoint":"https://otel:4318","protocol":"http/json"}}`, wantErr: `Unsupported value: "http/json"`},
		{name: "whitespace endpoint", params: `{"opentelemetry":{"endpoint":"https://otel:4318 /logs"}}`, wantErr: "must not contain whitespace"},
		{name: "bad URL scheme", params: `{"opentelemetry":{"endpoint":"ftp://otel:4318"}}`, wantErr: "URL scheme must be http or https"},
		{name: "invalid headers secret", params: `{"opentelemetry":{"endpoint":"https://otel:4318","headersSecretRef":{"name":"OTEL_Auth"}}}`, wantErr: "headersSecretRef.name: Invalid"},
		{name: "invalid CA key", params: `{"opentelemetry":{"endpoint":"https://otel:4318","caSecretRef":{"name":"otel-ca","key":"ca/crt"}}}`, wantErr: "caSecretRef.key: Invalid"},
		{name: "invalid client certificate secret", params: `{"opentelemetry":{"endpoint":"https://otel:4318","clientCertificateSecretName":"OTEL_Client"}}`, wantErr: "clientCertificateSecretName: Invalid"},
		{name: "not JSON", params: `{"opentelemetry":[]}`, wantErr: "decode spec.parameters"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertError(t, ValidateOpenTelemetry(otelInstance(tt.params)).ToAggregate(), tt.wantErr)
		})
	}
}

func TestOpenTelemetryDefaultsSecretKeys(t *testing.T) {
	otel, err := OpenTelemetry(otelInstance(`{"opentelemetry":{"endpoint":"https://otel:4318","headersSecretRef":{"name":"otel-auth"},"caSecretRef":{"name":"otel-ca"}}}`))
	require.NoError(t, err)
	require.NotNil(t, otel)
	assert.Equal(t, DefaultOpenTelemetryHeadersKey, otel.HeadersSecretRef.Key)
	assert.Equal(t, DefaultOpenTelemetryCAKey, otel.CASecretRef.Key)
}

func TestApplyOpenTelemetryCluster(t *testing.T) {
	pg := &cnpgv1.Cluster{}
	ApplyOpenTelemetry(pg, &definition.OpenTelemetryParameters{
		Endpoint: "https://otel.observability.svc:4317",
		Protocol: definition.OpenTelemetryProtocolGRPC,
		HeadersSecretRef: &definition.OpenTelemetrySecretKeyRef{
			Name: "otel-auth", Key: DefaultOpenTelemetryHeadersKey,
		},
		CASecretRef: &definition.OpenTelemetrySecretKeyRef{
			Name: "otel-ca", Key: DefaultOpenTelemetryCAKey,
		},
		ClientCertificateSecretName: "otel-client",
	})

	env := envMap(pg.Spec.Env)
	assert.Equal(t, "https://otel.observability.svc:4317", env[otelEndpointEnv].Value)
	assert.Equal(t, "grpc", env[otelProtocolEnv].Value)
	assert.Equal(t, "$(CLUSTER_NAME)", env[otelServiceNameEnv].Value)
	assert.Equal(t, "k8s.pod.name=$(POD_NAME),k8s.namespace.name=$(NAMESPACE)", env[otelResourceAttrEnv].Value)
	require.NotNil(t, env[otelHeadersEnv].ValueFrom)
	require.NotNil(t, env[otelHeadersEnv].ValueFrom.SecretKeyRef)
	assert.Equal(t, "otel-auth", env[otelHeadersEnv].ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, DefaultOpenTelemetryHeadersKey, env[otelHeadersEnv].ValueFrom.SecretKeyRef.Key)
	assert.Empty(t, env[otelHeadersEnv].Value, "headers stay in the Secret")
	assert.Equal(t, otelCAProjectedPath, env[otelCertificateEnv].Value)
	assert.Equal(t, otelCertProjected, env[otelClientCertEnv].Value)
	assert.Equal(t, otelKeyProjected, env[otelClientKeyEnv].Value)

	require.NotNil(t, pg.Spec.ProjectedVolumeTemplate)
	require.Len(t, pg.Spec.ProjectedVolumeTemplate.Sources, 2)
	assert.Equal(t, "otel-ca", pg.Spec.ProjectedVolumeTemplate.Sources[0].Secret.Name)
	assert.Equal(t, []corev1.KeyToPath{{Key: "ca.crt", Path: "otel/ca.crt"}}, pg.Spec.ProjectedVolumeTemplate.Sources[0].Secret.Items)
	assert.Equal(t, "otel-client", pg.Spec.ProjectedVolumeTemplate.Sources[1].Secret.Name)
}

func TestApplyOpenTelemetryPooler(t *testing.T) {
	pooler := &cnpgv1.Pooler{ObjectMeta: metav1.ObjectMeta{Name: "pg-pooler"}}
	pooler.Spec.Template = &cnpgv1.PodTemplateSpec{}
	ApplyOpenTelemetryToPooler(pooler, &definition.OpenTelemetryParameters{
		Endpoint: "http://otel:4318",
		HeadersSecretRef: &definition.OpenTelemetrySecretKeyRef{
			Name: "otel-auth", Key: DefaultOpenTelemetryHeadersKey,
		},
		CASecretRef: &definition.OpenTelemetrySecretKeyRef{
			Name: "otel-ca", Key: DefaultOpenTelemetryCAKey,
		},
	})

	require.Len(t, pooler.Spec.Template.Spec.Containers, 1)
	container := pooler.Spec.Template.Spec.Containers[0]
	assert.Equal(t, "pgbouncer", container.Name)
	env := envMap(container.Env)
	assert.Equal(t, "http://otel:4318", env[otelEndpointEnv].Value)
	assert.Equal(t, "pg-pooler", env[otelServiceNameEnv].Value)
	assert.Equal(t, "k8s.pod.name=$(K8S_POD_NAME),k8s.namespace.name=$(K8S_NAMESPACE_NAME)", env[otelResourceAttrEnv].Value)
	require.NotNil(t, env[otelHeadersEnv].ValueFrom.SecretKeyRef)
	assert.Equal(t, "otel-auth", env[otelHeadersEnv].ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, otelCAProjectedPath, env[otelCertificateEnv].Value)
	assert.Empty(t, env[otelProtocolEnv].Value, "unset protocol leaves CloudNativePG's http/protobuf default")

	require.Len(t, pooler.Spec.Template.Spec.Volumes, 1)
	assert.Equal(t, otelCAVolumeName, pooler.Spec.Template.Spec.Volumes[0].Name)
	require.Len(t, container.VolumeMounts, 1)
	assert.Equal(t, otelPoolerMountPath, container.VolumeMounts[0].MountPath)
}

func TestOpenTelemetryWarnings(t *testing.T) {
	in := otelInstance(`{"opentelemetry":{"endpoint":"http://otel:4318"}}`)
	assert.Contains(t, OpenTelemetryWarnings(in, nil)[0], "clear text")

	old := otelInstance(`{"opentelemetry":{"endpoint":"https://otel:4318"}}`)
	updated := otelInstance(`{"opentelemetry":{"endpoint":"https://otel:4317","protocol":"grpc"}}`)
	assert.Contains(t, OpenTelemetryWarnings(updated, old)[0], "restarts the instances")
}

func envMap(env []corev1.EnvVar) map[string]corev1.EnvVar {
	out := make(map[string]corev1.EnvVar, len(env))
	for _, e := range env {
		out[e.Name] = e
	}
	return out
}
