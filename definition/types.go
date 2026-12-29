// Package definition contains shared types used across the provider definition.
//
// +k8s:openapi-gen=true
package definition

// Parameters defines instance-wide structured parameters that apply to the
// entire cluster (Instance.spec.parameters).
type Parameters struct {
	// TLS configures encryption in transit between clients and the instance.
	// +optional
	TLS *TLSParameters `json:"tls,omitempty"`

	// OpenTelemetry exports the CloudNativePG logs of the PostgreSQL
	// instances and of PgBouncer to an OpenTelemetry collector over OTLP.
	// The same records stay on standard output. Export runs in the
	// background: when the collector is unavailable the records that do
	// not fit in the queue are dropped and PostgreSQL is not blocked.
	// Changing this configuration rolls the instance pods.
	// +optional
	OpenTelemetry *OpenTelemetryParameters `json:"opentelemetry,omitempty"`
}

// OpenTelemetryProtocol is the OTLP transport CloudNativePG 1.31 accepts
// for log export. Empty selects the operator default, http/protobuf.
// +enum
type OpenTelemetryProtocol string

const (
	// OpenTelemetryProtocolHTTP is OTLP/HTTP with protobuf, usually on
	// port 4318. CloudNativePG's default.
	OpenTelemetryProtocolHTTP OpenTelemetryProtocol = "http/protobuf"
	// OpenTelemetryProtocolGRPC is OTLP/gRPC, usually on port 4317.
	OpenTelemetryProtocolGRPC OpenTelemetryProtocol = "grpc"
)

// OpenTelemetrySecretKeyRef names a key of a Secret in the Instance
// namespace.
type OpenTelemetrySecretKeyRef struct {
	// Name of the Secret.
	Name string `json:"name"`

	// Key in the Secret. Empty selects the default documented on the
	// field that holds this reference.
	// +optional
	Key string `json:"key,omitempty"`
}

// OpenTelemetryParameters configures OTLP log export for the PostgreSQL
// instances and, when the proxy component is present, for PgBouncer.
// Authentication headers stay in a Secret: they are never written on the
// Instance.
type OpenTelemetryParameters struct {
	// Endpoint is the collector the logs are sent to, as
	// OTEL_EXPORTER_OTLP_ENDPOINT: a URL, or host:port for gRPC. Setting
	// it enables the export. Prefer https, so the records and the
	// authentication headers are not sent in clear text.
	Endpoint string `json:"endpoint"`

	// Protocol is the OTLP transport: http/protobuf or grpc. Empty
	// selects http/protobuf, CloudNativePG's default. http/json is not
	// supported: CloudNativePG then keeps logging to standard output
	// and does not export.
	// +optional
	Protocol OpenTelemetryProtocol `json:"protocol,omitempty"`

	// HeadersSecretRef names a Secret whose key holds
	// OTEL_EXPORTER_OTLP_HEADERS (key=value pairs, comma-separated,
	// values percent-encoded). Empty key selects
	// OTEL_EXPORTER_OTLP_HEADERS. The header values stay in the Secret.
	// +optional
	HeadersSecretRef *OpenTelemetrySecretKeyRef `json:"headersSecretRef,omitempty"`

	// CASecretRef names a Secret whose key holds the PEM CA certificate
	// of the collector, mounted for OTEL_EXPORTER_OTLP_CERTIFICATE.
	// Empty key selects ca.crt. Use it when the collector is signed by
	// a private CA.
	// +optional
	CASecretRef *OpenTelemetrySecretKeyRef `json:"caSecretRef,omitempty"`

	// ClientCertificateSecretName names a Secret with the client
	// certificate (tls.crt) and key (tls.key) the exporter presents to
	// the collector. Empty means no client certificate.
	// +optional
	ClientCertificateSecretName string `json:"clientCertificateSecretName,omitempty"`
}

// TLSMode controls which client connections must use TLS. CloudNativePG
// always serves TLS and replicates over it, so TLS cannot be turned off.
// +enum
type TLSMode string

const (
	// TLSModePrefer accepts clients with or without TLS. The default.
	TLSModePrefer TLSMode = "preferTLS"
	// TLSModeRequire rejects clients without TLS, at PostgreSQL and at the
	// proxy component's PgBouncer.
	TLSModeRequire TLSMode = "requireTLS"
)

// TLSParameters configures TLS for the instance. The server certificate comes
// from, in order of precedence: certificateSecretName, the cert-manager
// issuer, or else a CA CloudNativePG creates for the instance. Certificates
// and issuer can only be set when the instance is created; the certificates
// in the Secrets can be renewed at any time, without a restart.
type TLSParameters struct {
	// Mode controls which client connections must use TLS: preferTLS or
	// requireTLS. Changing it is applied without a restart.
	// +default="preferTLS"
	// +optional
	Mode TLSMode `json:"mode,omitempty"`

	// CertificateSecretName names a Secret in the instance namespace with the
	// server certificate, followed by any intermediate CA certificates
	// (tls.crt), its private key (tls.key) and the CA certificate clients
	// verify it with (ca.crt). The certificate must be valid for the names
	// clients connect to, such as <instance>-rw.<namespace>.svc. Cannot be
	// combined with issuer or additionalNames.
	// +optional
	CertificateSecretName string `json:"certificateSecretName,omitempty"`

	// InternalCertificateSecretName names a Secret in the instance namespace
	// with the client certificate replicas authenticate to the primary with
	// (tls.crt, tls.key), issued to the streaming_replica user (common name)
	// for client authentication. Without clientCASecretName it is also the
	// client CA (ca.crt): PostgreSQL verifies the certificate against that
	// ca.crt. With clientCASecretName, PostgreSQL verifies it against that
	// Secret's ca.crt instead. Without it CloudNativePG issues the
	// replication certificate. Cannot be combined with the proxy component
	// unless clientCASecretName is also set (and that Secret holds ca.key),
	// because PgBouncer's client certificate is issued with that CA key.
	// +optional
	InternalCertificateSecretName string `json:"internalCertificateSecretName,omitempty"`

	// ClientCASecretName names a Secret in the instance namespace whose ca.crt
	// PostgreSQL trusts for client certificates (ssl_ca_file): application
	// clients using method cert in pgHBA, and the replication certificate.
	// Without internalCertificateSecretName the Secret must also hold ca.key
	// so CloudNativePG can sign the streaming_replica certificate. With both,
	// bring a replication certificate signed by that CA; ca.key is then
	// optional unless the proxy component is used. Cannot name a Secret
	// CloudNativePG would overwrite (<instance>-ca, -server, -replication).
	// +optional
	ClientCASecretName string `json:"clientCASecretName,omitempty"`

	// Issuer is the cert-manager issuer that signs the server certificate,
	// instead of the CA CloudNativePG creates. The provider requests it as
	// the Certificate <instance>-tls and cert-manager renews it. The issuer
	// must write its CA certificate to ca.crt, as the CA and Vault issuers do.
	// +optional
	Issuer *IssuerReference `json:"issuer,omitempty"`

	// AdditionalNames are DNS names the server certificate is valid for
	// besides those of the instance's Services, such as an external name
	// clients connect to. Used with issuer or the certificate CloudNativePG
	// issues; cannot be combined with certificateSecretName, whose
	// certificate carries its own names. Changing them reissues the
	// certificate without a restart.
	// +optional
	AdditionalNames []string `json:"additionalNames,omitempty"`
}

// IssuerKind is the kind of a cert-manager issuer.
// +enum
type IssuerKind string

const (
	// IssuerKindIssuer is an Issuer in the instance namespace.
	IssuerKindIssuer IssuerKind = "Issuer"
	// IssuerKindClusterIssuer is a cluster-wide ClusterIssuer.
	IssuerKindClusterIssuer IssuerKind = "ClusterIssuer"
)

// IssuerReference refers to a cert-manager issuer.
type IssuerReference struct {
	// Name of the issuer.
	Name string `json:"name"`

	// Kind of the issuer: Issuer or ClusterIssuer, or the kind of an
	// external issuer of group.
	// +default="Issuer"
	// +optional
	Kind IssuerKind `json:"kind,omitempty"`

	// Group is the API group of an external issuer, such as
	// awspca.cert-manager.io.
	// +default="cert-manager.io"
	// +optional
	Group string `json:"group,omitempty"`
}
