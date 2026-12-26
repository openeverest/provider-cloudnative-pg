package barman

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/AlekSi/pointer"
	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	barmancloudv1 "github.com/cloudnative-pg/plugin-barman-cloud/api/v1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestArchiveObjectStoreName(t *testing.T) {
	barmanPlugin := func(enabled *bool) cnpgv1.PluginConfiguration {
		return cnpgv1.PluginConfiguration{
			Name:       PluginName,
			Enabled:    enabled,
			Parameters: map[string]string{PluginParameterObjectStore: "s3"},
		}
	}

	tests := []struct {
		name    string
		plugins []cnpgv1.PluginConfiguration
		want    string
	}{
		{name: "enabled plugin", plugins: []cnpgv1.PluginConfiguration{barmanPlugin(pointer.To(true))}, want: "s3"},
		{name: "plugin enabled by default", plugins: []cnpgv1.PluginConfiguration{barmanPlugin(nil)}, want: "s3"},
		{name: "disabled plugin", plugins: []cnpgv1.PluginConfiguration{barmanPlugin(pointer.To(false))}},
		{name: "no plugins"},
		{
			name: "only other plugins",
			plugins: []cnpgv1.PluginConfiguration{{
				Name:       "other.example.com",
				Parameters: map[string]string{PluginParameterObjectStore: "s3"},
			}},
		},
		{
			name: "barman plugin after another plugin",
			plugins: []cnpgv1.PluginConfiguration{
				{Name: "other.example.com"},
				barmanPlugin(pointer.To(true)),
			},
			want: "s3",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := &cnpgv1.Cluster{Spec: cnpgv1.ClusterSpec{Plugins: tt.plugins}}
			if got := ArchiveObjectStoreName(cluster); got != tt.want {
				t.Fatalf("ArchiveObjectStoreName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestObjectStoreCRDMissing(t *testing.T) {
	if got := ObjectStoreCRDMissing(nil); got != nil {
		t.Fatalf("nil error mapped to %+v", got)
	}
	if got := ObjectStoreCRDMissing(apierrors.NewNotFound(schema.GroupResource{Resource: "objectstores"}, "s3")); got != nil {
		t.Fatalf("NotFound mapped to %+v", got)
	}
	noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: barmancloudv1.GroupVersion.Group, Kind: "ObjectStore"}}
	got := ObjectStoreCRDMissing(noMatch)
	if got == nil || got.Reason != ReasonBarmanPluginMissing {
		t.Fatalf("NoMatch = %+v, want Reason %q", got, ReasonBarmanPluginMissing)
	}
}

// noMatchObjectStoreClient returns NoMatch for ObjectStore Gets to simulate a
// cluster without the Barman Cloud Plugin CRDs.
type noMatchObjectStoreClient struct {
	client.Client
}

func (c noMatchObjectStoreClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*barmancloudv1.ObjectStore); ok {
		return &meta.NoKindMatchError{
			GroupKind: schema.GroupKind{Group: barmancloudv1.GroupVersion.Group, Kind: "ObjectStore"},
		}
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func TestSyncBackupInfrastructureMissingCRD(t *testing.T) {
	instance := backupInstance("pg", "uid-1", "s3")
	_, base := storageTestContext(t, instance, testBackupStorage("s3", minioParameters, nil))
	ctx := controller.NewContext(context.Background(), noMatchObjectStoreClient{Client: base}, instance, "provider-cloudnative-pg")

	_, err := SyncBackupInfrastructure(ctx)
	bce := controller.AsBackupConfigError(err)
	if bce == nil || bce.Reason != ReasonBarmanPluginMissing {
		t.Fatalf("error = %v, want BackupConfigError reason %q", err, ReasonBarmanPluginMissing)
	}
}

// serverError is a 500 without a reason, the form the API server gives to an
// error it has no type for.
func serverError(message string) error {
	return &apierrors.StatusError{ErrStatus: metav1.Status{
		Status: metav1.StatusFailure, Code: http.StatusInternalServerError, Message: message,
	}}
}

// errOldPlugin is what Kubernetes 1.34 returns for an ObjectStore with
// s3AddressingStyle when the plugin v0.15.0 CRD is installed.
var errOldPlugin = serverError("failed to create typed patch object " +
	"(ns/pg-s3-f69be086; barmancloud.cnpg.io/v1, Kind=ObjectStore): " +
	".spec.configuration.s3AddressingStyle: field not declared in schema")

func TestObjectStoreFieldUnsupported(t *testing.T) {
	const fieldError = ".spec.configuration.s3AddressingStyle: field not declared in schema"
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "no error"},
		{name: "old plugin", err: errOldPlugin, want: true},
		{name: "old plugin, wrapped", err: fmt.Errorf("apply: %w", errOldPlugin), want: true},
		{name: "bad request", err: apierrors.NewBadRequest(fieldError), want: true},
		{name: "non-API error", err: errors.New(fieldError)},
		{name: "nested field", err: serverError(".spec.other" + fieldError)},
		{name: "mixed failure", err: serverError(".spec.unknown: field not declared in schema\n" + fieldError)},
		{name: "timeout quoting the field", err: serverError("request timed out processing " + fieldError)},
		{name: "forbidden", err: &apierrors.StatusError{ErrStatus: metav1.Status{Code: http.StatusForbidden, Message: fieldError}}},
		{
			name: "different unknown field",
			err:  serverError(".spec.configuration.destinatonPath: field not declared in schema"),
		},
		{
			name: "same field but invalid value",
			err:  serverError(".spec.configuration.s3AddressingStyle: invalid value"),
		},
		{name: "other server error", err: serverError("etcdserver: request timed out")},
		{name: "not found", err: apierrors.NewNotFound(schema.GroupResource{Resource: "objectstores"}, "s3")},
		{name: "network error", err: errors.New("connection refused")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := objectStoreFieldUnsupported(tt.err); got != tt.want {
				t.Fatalf("objectStoreFieldUnsupported(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// failingApplyClient fails writes to the named ObjectStore or region Secret.
type failingApplyClient struct {
	client.Client
	name string
	err  error
}

func (c failingApplyClient) Apply(ctx context.Context, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
	if o, ok := obj.(interface{ GetName() string }); ok && o.GetName() == c.name {
		return c.err
	}
	return c.Client.Apply(ctx, obj, opts...)
}

func TestSyncBackupInfrastructureOldPlugin(t *testing.T) {
	const virtualHostParameters = `{"region":"eu-west-1","endpointURL":"https://s3.example.com"}`
	// storageReason returns why a storage is not usable, "" when it is.
	storageReason := func(t *testing.T, ctx *controller.Context, name string) string {
		t.Helper()
		resolved, err := ctx.BackupStorages()
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range resolved {
			if s.Name() == name {
				return s.Reason
			}
		}
		t.Fatalf("storage %q is not resolved", name)
		return ""
	}

	t.Run("rejects only the storage the plugin does not support", func(t *testing.T) {
		instance := backupInstance("pg", "uid-1", "s3", "other")
		_, base := storageTestContext(t, instance,
			testBackupStorage("s3", minioParameters, nil), testBackupStorage("other", virtualHostParameters, nil))
		ctx, _ := storageTestContextWithClient(
			failingApplyClient{Client: base, name: ObjectStoreName("pg", "s3"), err: errOldPlugin}, instance)

		plugins, err := SyncBackupInfrastructure(ctx)
		if err != nil {
			t.Fatalf("error = %v, want nil so the rest of the Instance still syncs", err)
		}
		if got := storageReason(t, ctx, "s3"); got != corev1alpha1.ReasonBackupStorageNotAccepted {
			t.Errorf("storage s3 reason = %q, want %q", got, corev1alpha1.ReasonBackupStorageNotAccepted)
		}
		if got := storageReason(t, ctx, "other"); got != "" {
			t.Errorf("storage other reason = %q, want it accepted", got)
		}
		if len(plugins) != 1 || plugins[0].Parameters[PluginParameterObjectStore] != ObjectStoreName("pg", "other") {
			t.Errorf("plugins = %+v, want archiving to the storage that works", plugins)
		}
	})

	t.Run("a storage without path style cannot trigger the exception", func(t *testing.T) {
		instance := backupInstance("pg", "uid-1", "s3")
		_, base := storageTestContext(t, instance, testBackupStorage("s3", virtualHostParameters, nil))
		ctx, _ := storageTestContextWithClient(
			failingApplyClient{Client: base, name: ObjectStoreName("pg", "s3"), err: errOldPlugin}, instance)
		if _, err := SyncBackupInfrastructure(ctx); !errors.Is(err, errOldPlugin) {
			t.Fatalf("error = %v, want %v", err, errOldPlugin)
		}
	})

	t.Run("any other apply error stops the sync", func(t *testing.T) {
		instance := backupInstance("pg", "uid-1", "s3")
		_, base := storageTestContext(t, instance, testBackupStorage("s3", minioParameters, nil))
		want := serverError("etcdserver: request timed out")
		ctx, _ := storageTestContextWithClient(
			failingApplyClient{Client: base, name: ObjectStoreName("pg", "s3"), err: want}, instance)

		if _, err := SyncBackupInfrastructure(ctx); !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
	})
}

func TestSyncBackupInfrastructureOldPluginRegionSecret(t *testing.T) {
	t.Run("failed region Secret write does not leave a dangling ObjectStore", func(t *testing.T) {
		instance := backupInstance("pg", "uid-1", "s3")
		_, base := storageTestContext(t, instance, testBackupStorage("s3", minioParameters, nil))
		name := ObjectStoreName("pg", "s3")
		secretErr := serverError("etcdserver: request timed out")

		ctx, _ := storageTestContextWithClient(
			failingApplyClient{Client: base, name: RegionSecretName(name), err: secretErr}, instance)
		if _, err := SyncBackupInfrastructure(ctx); !errors.Is(err, secretErr) {
			t.Fatalf("error = %v, want %v", err, secretErr)
		}
		if err := base.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: name}, &barmancloudv1.ObjectStore{}); !apierrors.IsNotFound(err) {
			t.Fatalf("ObjectStore get err = %v, want NotFound before Secret exists", err)
		}

		// A later reconcile rejected by an old plugin must not select a broken store.
		ctx, _ = storageTestContextWithClient(failingApplyClient{Client: base, name: name, err: errOldPlugin}, instance)
		plugins, err := SyncBackupInfrastructure(ctx)
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if len(plugins) != 0 {
			t.Fatalf("plugins = %+v, want none when ObjectStore was never created", plugins)
		}
	})

	t.Run("upgrade does not add a reference if Secret creation fails", func(t *testing.T) {
		instance := backupInstance("pg", "uid-1", "s3")
		bs := testBackupStorage("s3", minioParameters, nil)
		ctx, base := storageTestContext(t, instance, bs)
		name := ObjectStoreName("pg", "s3")
		store, _, err := BuildObjectStore(ctx, name, bs, "s3")
		if err != nil {
			t.Fatal(err)
		}
		// Simulate the ObjectStore from before the provider supported region.
		store.Spec.Configuration.AWS.RegionReference = nil
		store.Spec.Configuration.S3AddressingStyle = ""
		store.Labels[StorageLabel] = "s3"
		if err := ctx.Apply(store); err != nil {
			t.Fatal(err)
		}
		secretErr := serverError("etcdserver: request timed out")
		ctx, _ = storageTestContextWithClient(
			failingApplyClient{Client: base, name: RegionSecretName(name), err: secretErr}, instance)
		if _, err := SyncBackupInfrastructure(ctx); !errors.Is(err, secretErr) {
			t.Fatalf("error = %v, want %v", err, secretErr)
		}
		after := &barmancloudv1.ObjectStore{}
		if err := ctx.Get(after, name); err != nil {
			t.Fatal(err)
		}
		if after.Spec.Configuration.AWS.RegionReference != nil {
			t.Fatal("existing ObjectStore references a missing Secret")
		}
	})

	t.Run("rejected path style update keeps archiving with the prior region", func(t *testing.T) {
		const initial = `{"region":"eu-west-1","endpointURL":"https://minio.minio.svc:9000","implementation":"minio"}`
		bs := testBackupStorage("s3", initial, nil)
		instance := backupInstance("pg", "uid-1", "s3")
		ctx, base := storageTestContext(t, instance, bs)
		if _, err := SyncBackupInfrastructure(ctx); err != nil {
			t.Fatal(err)
		}

		bs.Generation = 2
		bs.Spec.Parameters.Raw = []byte(minioParameters)
		bs.Status.Conditions[0].ObservedGeneration = 2
		if err := base.Update(context.Background(), bs); err != nil {
			t.Fatal(err)
		}

		name := ObjectStoreName("pg", "s3")
		ctx, _ = storageTestContextWithClient(failingApplyClient{Client: base, name: name, err: errOldPlugin}, instance)
		plugins, err := SyncBackupInfrastructure(ctx)
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if len(plugins) != 1 || plugins[0].Parameters[PluginParameterObjectStore] != name {
			t.Fatalf("plugins = %+v, want archiving to %s", plugins, name)
		}
		secret := &corev1.Secret{}
		if err := base.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: RegionSecretName(name)}, secret); err != nil {
			t.Fatalf("get region Secret: %v", err)
		}
		if got := string(secret.Data[RegionSecretKey]); got != "eu-west-1" {
			t.Fatalf("held region Secret Data[%q] = %q, want %q", RegionSecretKey, got, "eu-west-1")
		}
	})
}
