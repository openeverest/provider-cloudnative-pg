package cnpg

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type testCert struct {
	cert *x509.Certificate
	key  any
}

func (tc testCert) pem() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tc.cert.Raw})
}

func (tc testCert) pkcs8Key(t *testing.T) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(tc.key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

var serial int64

// issue makes a certificate signed by parent, or self-signed without one.
func issue(t *testing.T, template *x509.Certificate, parent *testCert, rsaKey bool) testCert {
	t.Helper()
	var key any
	var public any
	if rsaKey {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		key, public = k, &k.PublicKey
	} else {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		key, public = k, &k.PublicKey
	}
	serial++
	template.SerialNumber = big.NewInt(serial)
	if template.NotBefore.IsZero() {
		template.NotBefore = time.Now().Add(-time.Hour)
		template.NotAfter = time.Now().Add(24 * time.Hour)
	}
	signer, signerKey := template, key
	if parent != nil {
		signer, signerKey = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, signer, public, signerKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return testCert{cert: cert, key: key}
}

func caTemplate(name string) *x509.Certificate {
	return &x509.Certificate{
		Subject: pkix.Name{CommonName: name}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
}

func serverTemplate(usage x509.ExtKeyUsage, names ...string) *x509.Certificate {
	return &x509.Certificate{
		Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
}

func secret(name string, data map[string][]byte) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, Data: data}
}

func join(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func TestValidateServerCertificate(t *testing.T) {
	hosts := []string{"pg-rw", "pg-rw.ns", "pg-rw.ns.svc", "pg-rw.ns.svc.cluster.local"}
	root := issue(t, caTemplate("Root CA"), nil, false)
	intermediate := issue(t, caTemplate("Intermediate CA"), &root, false)
	leaf := issue(t, serverTemplate(x509.ExtKeyUsageServerAuth, "pg-rw.ns.svc"), &intermediate, true)
	direct := issue(t, serverTemplate(x509.ExtKeyUsageServerAuth, "*.ns.svc"), &root, false)
	clientOnly := issue(t, serverTemplate(x509.ExtKeyUsageClientAuth, "pg-rw.ns.svc"), &root, false)
	otherNames := issue(t, serverTemplate(x509.ExtKeyUsageServerAuth, "db.example.com"), &root, false)
	expiredTemplate := serverTemplate(x509.ExtKeyUsageServerAuth, "pg-rw.ns.svc")
	expiredTemplate.NotBefore, expiredTemplate.NotAfter = time.Now().Add(-48*time.Hour), time.Now().Add(-24*time.Hour)
	expired := issue(t, expiredTemplate, &root, false)

	server := func(c testCert, chain ...[]byte) *corev1.Secret {
		return secret("server", map[string][]byte{"tls.crt": join(append([][]byte{c.pem()}, chain...)...), "tls.key": c.pkcs8Key(t)})
	}
	ca := func(certs ...[]byte) *corev1.Secret { return secret("ca", map[string][]byte{"ca.crt": join(certs...)}) }

	tests := []struct {
		name    string
		server  *corev1.Secret
		ca      *corev1.Secret
		wantErr string
	}{
		{name: "chain to the root", server: server(leaf, intermediate.pem()), ca: ca(root.pem())},
		{name: "signed by the root, wildcard name", server: server(direct), ca: ca(root.pem())},
		{name: "intermediate in ca.crt with its root", server: server(leaf), ca: ca(intermediate.pem(), root.pem())},
		{
			name: "key of another certificate", ca: ca(root.pem()),
			server:  secret("server", map[string][]byte{"tls.crt": leaf.pem(), "tls.key": direct.pkcs8Key(t)}),
			wantErr: "not a certificate and its private key",
		},
		{name: "intermediate missing from tls.crt", server: server(leaf), ca: ca(root.pem()), wantErr: `issued by "CN=Intermediate CA", is not signed by a CA certificate in ca.crt`},
		{name: "only the intermediate in ca.crt", server: server(leaf, intermediate.pem(), root.pem()), ca: ca(intermediate.pem()), wantErr: "holds no root CA certificate"},
		{name: "client certificate", server: server(clientOnly), ca: ca(root.pem()), wantErr: "not for server authentication"},
		{name: "expired", server: server(expired), ca: ca(root.pem()), wantErr: "not valid at this time"},
		{name: "other names", server: server(otherNames), ca: ca(root.pem()), wantErr: "valid for none of the names of the read-write Service"},
		{name: "no ca.crt", server: server(direct), ca: secret("ca", nil), wantErr: "ca.crt of the Secret ca: no PEM certificate"},
		{name: "no key", server: secret("server", map[string][]byte{"tls.crt": direct.pem()}), ca: ca(root.pem()), wantErr: "needs the server certificate in tls.crt and its private key in tls.key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertError(t, ValidateServerCertificate(tt.server, tt.ca, hosts), tt.wantErr)
		})
	}
}

func TestValidateReplicationCertificate(t *testing.T) {
	root := issue(t, caTemplate("Root CA"), nil, false)
	other := issue(t, caTemplate("Other CA"), nil, false)
	client := func(name string) *x509.Certificate {
		return &x509.Certificate{
			Subject: pkix.Name{CommonName: name}, KeyUsage: x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}
	}
	replica := issue(t, client("streaming_replica"), &root, false)
	app := issue(t, client("app"), &root, false)
	serverOnly := issue(t, serverTemplate(x509.ExtKeyUsageServerAuth, "streaming_replica"), &root, false)

	replication := func(c testCert, ca testCert) *corev1.Secret {
		return secret("repl", map[string][]byte{"tls.crt": c.pem(), "tls.key": c.pkcs8Key(t), "ca.crt": ca.pem()})
	}
	tests := []struct {
		name    string
		secret  *corev1.Secret
		wantErr string
	}{
		{name: "streaming_replica signed by ca.crt", secret: replication(replica, root)},
		{name: "another user", secret: replication(app, root), wantErr: `issued to "app"`},
		{name: "server certificate", secret: replication(serverOnly, root), wantErr: "not for client authentication"},
		{name: "signed by another CA", secret: replication(replica, other), wantErr: "is not signed by a CA certificate in ca.crt"},
		{name: "no ca.crt", secret: secret("repl", map[string][]byte{"tls.crt": replica.pem(), "tls.key": replica.pkcs8Key(t)}), wantErr: "no PEM certificate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertError(t, ValidateReplicationCertificate(tt.secret), tt.wantErr)
		})
	}
}

func TestValidateReplicationCertificateAgainst(t *testing.T) {
	root := issue(t, caTemplate("Root CA"), nil, false)
	other := issue(t, caTemplate("Other CA"), nil, false)
	replica := issue(t, &x509.Certificate{
		Subject: pkix.Name{CommonName: "streaming_replica"}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}, &root, false)
	repl := secret("repl", map[string][]byte{"tls.crt": replica.pem(), "tls.key": replica.pkcs8Key(t)})
	assertError(t, ValidateReplicationCertificateAgainst(repl, secret("client-ca", map[string][]byte{"ca.crt": root.pem()})), "")
	assertError(t, ValidateReplicationCertificateAgainst(repl, secret("client-ca", map[string][]byte{"ca.crt": other.pem()})),
		"is not signed by a CA certificate in ca.crt")
}

func TestValidateClientCASecret(t *testing.T) {
	root := issue(t, caTemplate("Root CA"), nil, false)
	other := issue(t, caTemplate("Other CA"), nil, false)
	withKey := secret("client-ca", map[string][]byte{"ca.crt": root.pem(), "ca.key": root.pkcs8Key(t)})
	withoutKey := secret("client-ca", map[string][]byte{"ca.crt": root.pem()})
	wrongKey := secret("client-ca", map[string][]byte{"ca.crt": root.pem(), "ca.key": other.pkcs8Key(t)})
	// Intermediate first, root (with the matching key) second: ca.key must still match.
	chainRootLast := secret("client-ca", map[string][]byte{
		"ca.crt": join(other.pem(), root.pem()),
		"ca.key": root.pkcs8Key(t),
	})

	assertError(t, ValidateClientCASecret(withKey, ""), "")
	assertError(t, ValidateClientCASecret(withoutKey, ""), "")
	assertError(t, ValidateClientCASecret(withKey, ClientCAKeyForReplication), "")
	assertError(t, ValidateClientCASecret(chainRootLast, ClientCAKeyForPooler), "")
	assertError(t, ValidateClientCASecret(withoutKey, ClientCAKeyForReplication),
		"sign the streaming_replica certificate (or set internalCertificateSecretName")
	assertError(t, ValidateClientCASecret(withoutKey, ClientCAKeyForPooler),
		"sign the client certificate PgBouncer authenticates to PostgreSQL with (cnpg_pooler_pgbouncer)")
	assertError(t, ValidateClientCASecret(withoutKey, ClientCAKeyForReplicationAndPooler),
		"sign the streaming_replica certificate and the client certificate PgBouncer")
	assertError(t, ValidateClientCASecret(wrongKey, ClientCAKeyForReplication), "are not a CA certificate and its private key")
	assertError(t, ValidateClientCASecret(secret("client-ca", nil), ""), "no PEM certificate")
}

func assertError(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want one containing %q", err, want)
	}
}
