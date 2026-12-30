package cnpg

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/postgres"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"

	"github.com/openeverest/provider-cloudnative-pg/definition"
)

const (
	otelEndpointEnv     = "OTEL_EXPORTER_OTLP_ENDPOINT"
	otelProtocolEnv     = "OTEL_EXPORTER_OTLP_PROTOCOL"
	otelHeadersEnv      = "OTEL_EXPORTER_OTLP_HEADERS"
	otelCertificateEnv  = "OTEL_EXPORTER_OTLP_CERTIFICATE"
	otelClientCertEnv   = "OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE"
	otelClientKeyEnv    = "OTEL_EXPORTER_OTLP_CLIENT_KEY"
	otelServiceNameEnv  = "OTEL_SERVICE_NAME"
	otelResourceAttrEnv = "OTEL_RESOURCE_ATTRIBUTES"

	// DefaultOpenTelemetryHeadersKey is the Secret key CloudNativePG's
	// logging documentation uses for OTEL_EXPORTER_OTLP_HEADERS.
	DefaultOpenTelemetryHeadersKey = otelHeadersEnv
	// DefaultOpenTelemetryCAKey is the Secret key of a PEM CA certificate.
	DefaultOpenTelemetryCAKey = "ca.crt"
	// OpenTelemetryClientCertKey is the client certificate in a TLS Secret.
	OpenTelemetryClientCertKey = corev1.TLSCertKey
	// OpenTelemetryClientKeyKey is the client key in a TLS Secret.
	OpenTelemetryClientKeyKey = corev1.TLSPrivateKeyKey

	otelProjectedDir     = postgres.ProjectedVolumeDirectory + "/otel"
	otelCAProjectedPath  = otelProjectedDir + "/ca.crt"
	otelCertProjected    = otelProjectedDir + "/tls.crt"
	otelKeyProjected     = otelProjectedDir + "/tls.key"
	otelCAVolumeName     = "otel-ca"
	otelClientVolumeName = "otel-client"
	otelPoolerMountPath  = otelProjectedDir
)

// OpenTelemetryPath is the field path of the OpenTelemetry parameters.
var OpenTelemetryPath = field.NewPath("spec", "parameters", "opentelemetry")

var openTelemetryProtocols = []definition.OpenTelemetryProtocol{
	definition.OpenTelemetryProtocolHTTP,
	definition.OpenTelemetryProtocolGRPC,
}

// OpenTelemetry decodes the OpenTelemetry parameters of in. A nil result
// means the export is not configured.
func OpenTelemetry(in *corev1alpha1.Instance) (*definition.OpenTelemetryParameters, error) {
	var params definition.Parameters
	if raw := in.Spec.Parameters; raw != nil && len(raw.Raw) > 0 {
		if err := json.Unmarshal(raw.Raw, &params); err != nil {
			return nil, fmt.Errorf("decode spec.parameters: %w", err)
		}
	}
	if params.OpenTelemetry == nil {
		return nil, nil
	}
	otel := *params.OpenTelemetry
	if otel.HeadersSecretRef != nil && otel.HeadersSecretRef.Key == "" {
		ref := *otel.HeadersSecretRef
		ref.Key = DefaultOpenTelemetryHeadersKey
		otel.HeadersSecretRef = &ref
	}
	if otel.CASecretRef != nil && otel.CASecretRef.Key == "" {
		ref := *otel.CASecretRef
		ref.Key = DefaultOpenTelemetryCAKey
		otel.CASecretRef = &ref
	}
	return &otel, nil
}

// ValidateOpenTelemetry checks the OpenTelemetry parameters of in on their
// own. CloudNativePG enables export when OTEL_EXPORTER_OTLP_ENDPOINT is set
// and accepts only http/protobuf (the default) and grpc; any other protocol
// leaves the process logging to standard output without exporting.
func ValidateOpenTelemetry(in *corev1alpha1.Instance) field.ErrorList {
	otel, err := OpenTelemetry(in)
	if err != nil {
		return field.ErrorList{field.Invalid(field.NewPath("spec", "parameters"), field.OmitValueType{}, err.Error())}
	}
	if otel == nil {
		return nil
	}

	var errs field.ErrorList
	if strings.TrimSpace(otel.Endpoint) == "" {
		errs = append(errs, field.Required(OpenTelemetryPath.Child("endpoint"),
			"set the collector endpoint to export logs over OTLP"))
	} else if strings.ContainsAny(otel.Endpoint, " \t\n") {
		errs = append(errs, field.Invalid(OpenTelemetryPath.Child("endpoint"), otel.Endpoint,
			"must not contain whitespace"))
	} else if err := validateOpenTelemetryEndpoint(otel.Endpoint); err != nil {
		errs = append(errs, field.Invalid(OpenTelemetryPath.Child("endpoint"), otel.Endpoint, err.Error()))
	}

	if otel.Protocol != "" && !slices.Contains(openTelemetryProtocols, otel.Protocol) {
		errs = append(errs, field.NotSupported(OpenTelemetryPath.Child("protocol"), otel.Protocol, protocolStrings()))
	}

	errs = append(errs, validateOpenTelemetrySecretRef(OpenTelemetryPath.Child("headersSecretRef"), otel.HeadersSecretRef)...)
	errs = append(errs, validateOpenTelemetrySecretRef(OpenTelemetryPath.Child("caSecretRef"), otel.CASecretRef)...)
	if name := otel.ClientCertificateSecretName; name != "" {
		if msgs := validation.IsDNS1123Subdomain(name); len(msgs) > 0 {
			errs = append(errs, field.Invalid(OpenTelemetryPath.Child("clientCertificateSecretName"), name, strings.Join(msgs, "; ")))
		}
	}
	return errs
}

// OpenTelemetryWarnings reports OpenTelemetry settings that are admitted:
// an unencrypted endpoint, and a change that rolls the instance pods.
func OpenTelemetryWarnings(in, old *corev1alpha1.Instance) []string {
	otel, err := OpenTelemetry(in)
	if err != nil || otel == nil {
		return nil
	}
	var warnings []string
	if strings.HasPrefix(strings.ToLower(otel.Endpoint), "http://") {
		warnings = append(warnings, OpenTelemetryPath.Child("endpoint").String()+
			": http sends the log records and the authentication headers in clear text; use https")
	}
	if old == nil {
		return warnings
	}
	before, err := OpenTelemetry(old)
	if err != nil {
		return warnings
	}
	if !openTelemetryEqual(before, otel) {
		warnings = append(warnings, OpenTelemetryPath.String()+
			": changing it restarts the instances one at a time")
	}
	return warnings
}

// ApplyOpenTelemetry sets the Cluster env, Secret references and projected
// files CloudNativePG 1.31 reads to export logs over OTLP. Standard output
// is unchanged. A nil otel leaves the Cluster as it is.
func ApplyOpenTelemetry(pg *cnpgv1.Cluster, otel *definition.OpenTelemetryParameters) {
	if otel == nil {
		return
	}
	pg.Spec.Env = append(pg.Spec.Env, clusterOpenTelemetryEnv(otel)...)
	if sources := openTelemetryProjectedSources(otel); len(sources) > 0 {
		pg.Spec.ProjectedVolumeTemplate = &corev1.ProjectedVolumeSource{Sources: sources}
	}
}

// ApplyOpenTelemetryToPooler sets the pgbouncer container environment and
// volumes CloudNativePG 1.31 reads to export Pooler logs over OTLP. A nil
// otel leaves the Pooler as it is.
func ApplyOpenTelemetryToPooler(pooler *cnpgv1.Pooler, otel *definition.OpenTelemetryParameters) {
	if otel == nil {
		return
	}
	container := poolerPgBouncerContainer(pooler)
	container.Env = append(container.Env, poolerOpenTelemetryEnv(pooler.Name, otel)...)
	if otel.CASecretRef != nil {
		pooler.Spec.Template.Spec.Volumes = append(pooler.Spec.Template.Spec.Volumes, corev1.Volume{
			Name: otelCAVolumeName,
			VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
				SecretName: otel.CASecretRef.Name,
				Items:      []corev1.KeyToPath{{Key: otel.CASecretRef.Key, Path: "ca.crt"}},
			}},
		})
		container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{
			Name: otelCAVolumeName, MountPath: otelPoolerMountPath, ReadOnly: true,
		})
	}
	if otel.ClientCertificateSecretName != "" {
		pooler.Spec.Template.Spec.Volumes = append(pooler.Spec.Template.Spec.Volumes, corev1.Volume{
			Name: otelClientVolumeName,
			VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
				SecretName: otel.ClientCertificateSecretName,
				Items: []corev1.KeyToPath{
					{Key: OpenTelemetryClientCertKey, Path: "tls.crt"},
					{Key: OpenTelemetryClientKeyKey, Path: "tls.key"},
				},
			}},
		})
		container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{
			Name: otelClientVolumeName, MountPath: otelProjectedDir + "/client", ReadOnly: true,
		})
	}
	setPoolerPgBouncerContainer(pooler, container)
}

// OpenTelemetrySecretChecks lists the Secrets and keys the export needs.
func OpenTelemetrySecretChecks(otel *definition.OpenTelemetryParameters) []OpenTelemetrySecretCheck {
	if otel == nil {
		return nil
	}
	var checks []OpenTelemetrySecretCheck
	if otel.HeadersSecretRef != nil {
		checks = append(checks, OpenTelemetrySecretCheck{
			Path: OpenTelemetryPath.Child("headersSecretRef"),
			Name: otel.HeadersSecretRef.Name,
			Keys: []string{otel.HeadersSecretRef.Key},
		})
	}
	if otel.CASecretRef != nil {
		checks = append(checks, OpenTelemetrySecretCheck{
			Path: OpenTelemetryPath.Child("caSecretRef"),
			Name: otel.CASecretRef.Name,
			Keys: []string{otel.CASecretRef.Key},
		})
	}
	if otel.ClientCertificateSecretName != "" {
		checks = append(checks, OpenTelemetrySecretCheck{
			Path: OpenTelemetryPath.Child("clientCertificateSecretName"),
			Name: otel.ClientCertificateSecretName,
			Keys: []string{OpenTelemetryClientCertKey, OpenTelemetryClientKeyKey},
		})
	}
	return checks
}

// OpenTelemetrySecretCheck is one Secret the export mounts or reads.
type OpenTelemetrySecretCheck struct {
	Path *field.Path
	Name string
	Keys []string
}

func clusterOpenTelemetryEnv(otel *definition.OpenTelemetryParameters) []corev1.EnvVar {
	env := []corev1.EnvVar{
		{Name: otelEndpointEnv, Value: otel.Endpoint},
		{Name: otelServiceNameEnv, Value: "$(CLUSTER_NAME)"},
		{Name: otelResourceAttrEnv, Value: "k8s.pod.name=$(POD_NAME),k8s.namespace.name=$(NAMESPACE)"},
	}
	if otel.Protocol != "" {
		env = append(env, corev1.EnvVar{Name: otelProtocolEnv, Value: string(otel.Protocol)})
	}
	env = append(env, openTelemetrySecretEnv(otel, otelCAProjectedPath, otelCertProjected, otelKeyProjected)...)
	return env
}

func poolerOpenTelemetryEnv(poolerName string, otel *definition.OpenTelemetryParameters) []corev1.EnvVar {
	env := []corev1.EnvVar{
		{Name: "K8S_POD_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}},
		{Name: "K8S_NAMESPACE_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.namespace"}}},
		{Name: otelEndpointEnv, Value: otel.Endpoint},
		{Name: otelServiceNameEnv, Value: poolerName},
		{Name: otelResourceAttrEnv, Value: "k8s.pod.name=$(K8S_POD_NAME),k8s.namespace.name=$(K8S_NAMESPACE_NAME)"},
	}
	if otel.Protocol != "" {
		env = append(env, corev1.EnvVar{Name: otelProtocolEnv, Value: string(otel.Protocol)})
	}
	env = append(env, openTelemetrySecretEnv(otel, otelCAProjectedPath, otelProjectedDir+"/client/tls.crt", otelProjectedDir+"/client/tls.key")...)
	return env
}

func openTelemetrySecretEnv(otel *definition.OpenTelemetryParameters, caPath, certPath, keyPath string) []corev1.EnvVar {
	var env []corev1.EnvVar
	if otel.HeadersSecretRef != nil {
		env = append(env, corev1.EnvVar{
			Name: otelHeadersEnv,
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: otel.HeadersSecretRef.Name},
				Key:                  otel.HeadersSecretRef.Key,
			}},
		})
	}
	if otel.CASecretRef != nil {
		env = append(env, corev1.EnvVar{Name: otelCertificateEnv, Value: caPath})
	}
	if otel.ClientCertificateSecretName != "" {
		env = append(env,
			corev1.EnvVar{Name: otelClientCertEnv, Value: certPath},
			corev1.EnvVar{Name: otelClientKeyEnv, Value: keyPath},
		)
	}
	return env
}

func openTelemetryProjectedSources(otel *definition.OpenTelemetryParameters) []corev1.VolumeProjection {
	var sources []corev1.VolumeProjection
	if otel.CASecretRef != nil {
		sources = append(sources, corev1.VolumeProjection{Secret: &corev1.SecretProjection{
			LocalObjectReference: corev1.LocalObjectReference{Name: otel.CASecretRef.Name},
			Items:                []corev1.KeyToPath{{Key: otel.CASecretRef.Key, Path: "otel/ca.crt"}},
		}})
	}
	if otel.ClientCertificateSecretName != "" {
		sources = append(sources, corev1.VolumeProjection{Secret: &corev1.SecretProjection{
			LocalObjectReference: corev1.LocalObjectReference{Name: otel.ClientCertificateSecretName},
			Items: []corev1.KeyToPath{
				{Key: OpenTelemetryClientCertKey, Path: "otel/tls.crt"},
				{Key: OpenTelemetryClientKeyKey, Path: "otel/tls.key"},
			},
		}})
	}
	return sources
}

func poolerPgBouncerContainer(pooler *cnpgv1.Pooler) corev1.Container {
	if pooler.Spec.Template == nil {
		pooler.Spec.Template = &cnpgv1.PodTemplateSpec{}
	}
	for _, container := range pooler.Spec.Template.Spec.Containers {
		if container.Name == "pgbouncer" {
			return container
		}
	}
	return corev1.Container{Name: "pgbouncer"}
}

func setPoolerPgBouncerContainer(pooler *cnpgv1.Pooler, container corev1.Container) {
	containers := pooler.Spec.Template.Spec.Containers
	for i := range containers {
		if containers[i].Name == "pgbouncer" {
			containers[i] = container
			pooler.Spec.Template.Spec.Containers = containers
			return
		}
	}
	pooler.Spec.Template.Spec.Containers = append(containers, container)
}

func validateOpenTelemetryEndpoint(endpoint string) error {
	if strings.Contains(endpoint, "://") {
		u, err := url.Parse(endpoint)
		if err != nil || u.Host == "" {
			return fmt.Errorf("must be a URL with a host, or host:port for gRPC")
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("URL scheme must be http or https")
		}
		return nil
	}
	if strings.Contains(endpoint, "/") {
		return fmt.Errorf("must be a URL with a host, or host:port for gRPC")
	}
	return nil
}

func validateOpenTelemetrySecretRef(path *field.Path, ref *definition.OpenTelemetrySecretKeyRef) field.ErrorList {
	if ref == nil {
		return nil
	}
	var errs field.ErrorList
	if ref.Name == "" {
		errs = append(errs, field.Required(path.Child("name"), ""))
	} else if msgs := validation.IsDNS1123Subdomain(ref.Name); len(msgs) > 0 {
		errs = append(errs, field.Invalid(path.Child("name"), ref.Name, strings.Join(msgs, "; ")))
	}
	if ref.Key != "" {
		if msgs := validation.IsConfigMapKey(ref.Key); len(msgs) > 0 {
			errs = append(errs, field.Invalid(path.Child("key"), ref.Key, strings.Join(msgs, "; ")))
		}
	}
	return errs
}

func protocolStrings() []string {
	out := make([]string, len(openTelemetryProtocols))
	for i, p := range openTelemetryProtocols {
		out[i] = string(p)
	}
	return out
}

func openTelemetryEqual(a, b *definition.OpenTelemetryParameters) bool {
	if a == nil || b == nil {
		return a == b
	}
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}
