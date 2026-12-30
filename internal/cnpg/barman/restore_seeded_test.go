package barman

import (
	"context"
	"reflect"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	cnpgutils "github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	barmancloudv1 "github.com/cloudnative-pg/plugin-barman-cloud/api/v1"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/provider-cloudnative-pg/definition/components"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// seededFixture is an Instance "pg" whose Cluster was bootstrapped from the
// online volume snapshot Backup "snap" of Instance "pg-src".
type seededFixture struct {
	cl        client.Client
	instance  *corev1alpha1.Instance
	source    *corev1alpha1.Instance
	backup    *backupv1alpha1.Backup
	storage   *backupv1alpha1.BackupStorage
	cluster   *cnpgv1.Cluster
	recovery  *cnpgv1.BootstrapRecovery
	externals []cnpgv1.ExternalCluster
}

func newSeededFixture(t *testing.T, tls *commonv1alpha1.TLSConfig) *seededFixture {
	t.Helper()
	f := &seededFixture{
		instance: &corev1alpha1.Instance{
			ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace, UID: "uid-1"},
			Spec: corev1alpha1.InstanceSpec{DataSource: &backupv1alpha1.DataSource{
				Type:   backupv1alpha1.DataSourceTypeBackup,
				Backup: &backupv1alpha1.DataSourceBackup{BackupRef: commonv1alpha1.ObjectRef{Name: "snap"}},
			}},
		},
		source: backupInstance("pg-src", "uid-src", "s3"),
		backup: &backupv1alpha1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "snap", Namespace: testNamespace},
			Spec: backupv1alpha1.BackupSpec{
				VolumeSnapshot: &backupv1alpha1.BackupVolumeSnapshot{},
				Origin: backupv1alpha1.BackupOrigin{
					Type:        backupv1alpha1.BackupOriginTypeInstance,
					InstanceRef: &commonv1alpha1.ObjectRef{Name: "pg-src"},
				},
			},
			Status: backupv1alpha1.BackupStatus{State: backupv1alpha1.BackupStateSucceeded},
		},
		storage: testBackupStorage("s3", minioParameters, tls),
	}
	f.source.Status = recordedLocation("s3", "team/backups/ns/pg-src/uid-src/s3")
	cnpgBackup := &cnpgv1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "snap", Namespace: testNamespace},
		Spec: cnpgv1.BackupSpec{
			Cluster: cnpgv1.LocalObjectReference{Name: "pg-src"},
			Method:  cnpgv1.BackupMethodVolumeSnapshot,
		},
		Status: cnpgv1.BackupStatus{
			Phase:      cnpgv1.BackupPhaseCompleted,
			Online:     ptr.To(true),
			ServerName: "pg-src",
			EndLSN:     "0/3000028",
			BackupSnapshotStatus: cnpgv1.BackupSnapshotStatus{Elements: []cnpgv1.BackupSnapshotElementStatus{
				{Name: "snap", Type: string(cnpgutils.PVCRolePgData)},
			}},
		},
	}
	c, cl := storageTestContext(t, f.instance, f.source, f.backup, f.storage, cnpgBackup)
	f.cl = cl

	var err error
	f.recovery, f.externals, err = BuildRecoveryConfig(c, components.CNPGCustomSpec{})
	if err != nil {
		t.Fatalf("BuildRecoveryConfig: %v", err)
	}
	f.cluster = &cnpgv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
		Spec: cnpgv1.ClusterSpec{
			Bootstrap:        &cnpgv1.BootstrapConfiguration{Recovery: f.recovery.DeepCopy()},
			ExternalClusters: []cnpgv1.ExternalCluster{*f.externals[0].DeepCopy()},
		},
		Status: cnpgv1.ClusterStatus{CurrentPrimary: "pg-1"},
	}
	// What the CloudNativePG CRD defaults.
	f.cluster.Spec.ExternalClusters[0].PluginConfiguration.Enabled = ptr.To(true)
	f.cluster.Spec.ExternalClusters[0].PluginConfiguration.IsWALArchiver = ptr.To(false)
	if err := cl.Create(context.Background(), f.cluster); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *seededFixture) sync(custom components.CNPGCustomSpec, state controller.DataSourceState) (*cnpgv1.BootstrapRecovery, []cnpgv1.ExternalCluster, error) {
	c, _ := storageTestContextWithClient(f.cl, f.instance)
	return SyncRecoveryConfig(c, custom, state)
}

func (f *seededFixture) update(t *testing.T, obj client.Object) {
	t.Helper()
	if err := f.cl.Update(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
}

func (f *seededFixture) delete(t *testing.T, obj client.Object) {
	t.Helper()
	if err := f.cl.Delete(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
}

func (f *seededFixture) dropSourceStorages(t *testing.T) {
	t.Helper()
	f.source.Spec.Backup.Storages = nil
	f.source.Status.Backup = nil
	f.update(t, f.source)
}

func (f *seededFixture) store(t *testing.T) *barmancloudv1.ObjectStore {
	t.Helper()
	store := &barmancloudv1.ObjectStore{}
	key := client.ObjectKey{Namespace: testNamespace, Name: ObjectStoreName("pg", RestoreSourceRole)}
	if err := f.cl.Get(context.Background(), key, store); err != nil {
		t.Fatalf("get restore source ObjectStore: %v", err)
	}
	return store
}

func TestSyncRecoveryConfigKeepsSeededConfig(t *testing.T) {
	tests := map[string]func(*testing.T, *seededFixture){
		"source dropped its storages": func(t *testing.T, f *seededFixture) { f.dropSourceStorages(t) },
		"source Instance deleted":     func(t *testing.T, f *seededFixture) { f.delete(t, f.source) },
		"source Backup deleted":       func(t *testing.T, f *seededFixture) { f.delete(t, f.backup) },
		"BackupStorage deleted":       func(t *testing.T, f *seededFixture) { f.delete(t, f.storage) },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			f := newSeededFixture(t, nil)
			change(t, f)
			recovery, externals, err := f.sync(components.CNPGCustomSpec{}, controller.DataSourceStateSucceeded)
			if err != nil {
				t.Fatalf("SyncRecoveryConfig: %v", err)
			}
			if !reflect.DeepEqual(recovery, f.recovery) {
				t.Fatalf("recovery = %+v, want %+v", recovery, f.recovery)
			}
			if !reflect.DeepEqual(externals, f.externals) {
				t.Fatalf("external clusters = %+v, want %+v", externals, f.externals)
			}
			f.store(t)
		})
	}
}

func TestSyncRecoveryConfigSeededWithoutSource(t *testing.T) {
	f := newSeededFixture(t, nil)
	f.cluster.Spec.Bootstrap.Recovery.Source = ""
	f.cluster.Spec.ExternalClusters = nil
	f.update(t, f.cluster)
	f.delete(t, f.backup)

	custom := components.CNPGCustomSpec{Bootstrap: &components.BootstrapConfiguration{
		InitDB: &cnpgv1.BootstrapInitDB{Database: "appdb", Owner: "appuser"},
	}}
	recovery, externals, err := f.sync(custom, controller.DataSourceStateSucceeded)
	if err != nil {
		t.Fatalf("SyncRecoveryConfig: %v", err)
	}
	if recovery.Backup == nil || recovery.Backup.Name != "snap" || recovery.Source != "" || len(externals) != 0 {
		t.Fatalf("recovery = %+v, external clusters = %+v", recovery, externals)
	}
	if recovery.Database != "appdb" || recovery.Owner != "appuser" {
		t.Fatalf("database/owner = %q/%q, want appdb/appuser", recovery.Database, recovery.Owner)
	}
}

func TestSyncRecoveryConfigReadsSource(t *testing.T) {
	tests := []struct {
		name   string
		state  controller.DataSourceState
		change func(*testing.T, *seededFixture)
	}{
		{name: "restoring", state: controller.DataSourceStateRestoring},
		{name: "waiting", state: controller.DataSourceStateWaiting},
		{name: "failed", state: controller.DataSourceStateFailed},
		{name: "Cluster deleted", state: controller.DataSourceStateSucceeded,
			change: func(t *testing.T, f *seededFixture) { f.delete(t, f.cluster) }},
		{name: "Cluster without a primary", state: controller.DataSourceStateSucceeded,
			change: func(t *testing.T, f *seededFixture) {
				f.cluster.Status.CurrentPrimary = ""
				f.update(t, f.cluster)
			}},
		{name: "restore source ObjectStore deleted", state: controller.DataSourceStateSucceeded,
			change: func(t *testing.T, f *seededFixture) { f.delete(t, f.store(t)) }},
		{name: "legacy ObjectStore", state: controller.DataSourceStateSucceeded,
			change: func(t *testing.T, f *seededFixture) {
				f.cluster.Spec.ExternalClusters[0].PluginConfiguration.Parameters[PluginParameterObjectStore] = "s3"
				f.update(t, f.cluster)
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSeededFixture(t, nil)
			f.dropSourceStorages(t)
			if tt.change != nil {
				tt.change(t, f)
			}
			_, _, err := f.sync(components.CNPGCustomSpec{}, tt.state)
			if bce := controller.AsBackupConfigError(err); bce == nil || bce.Reason != ReasonWALArchiveRequired {
				t.Fatalf("error = %v, want %s", err, ReasonWALArchiveRequired)
			}
		})
	}
}

func TestSyncRecoveryConfigDropsMissingCA(t *testing.T) {
	ca := &commonv1alpha1.TLSConfig{CA: &commonv1alpha1.CABundleSource{
		SecretKeyRef: &commonv1alpha1.SecretKeyRef{Name: "storage-ca", Key: "ca.crt"},
	}}
	tests := []struct {
		name   string
		change func(*testing.T, *seededFixture, *corev1.Secret)
		wantCA bool
	}{
		{name: "CA present", wantCA: true},
		{name: "Secret deleted", change: func(t *testing.T, f *seededFixture, s *corev1.Secret) { f.delete(t, s) }},
		{name: "key removed", change: func(t *testing.T, f *seededFixture, s *corev1.Secret) {
			s.Data = nil
			f.update(t, s)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSeededFixture(t, ca)
			before := f.store(t)
			if before.Spec.Configuration.EndpointCA == nil {
				t.Fatal("expected endpointCA on the restore source ObjectStore")
			}
			secret := &corev1.Secret{}
			if err := f.cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "storage-ca"}, secret); err != nil {
				t.Fatal(err)
			}
			if tt.change != nil {
				tt.change(t, f, secret)
			}
			if _, _, err := f.sync(components.CNPGCustomSpec{}, controller.DataSourceStateSucceeded); err != nil {
				t.Fatalf("SyncRecoveryConfig: %v", err)
			}
			after := f.store(t)
			if got := after.Spec.Configuration.EndpointCA != nil; got != tt.wantCA {
				t.Fatalf("endpointCA present = %t, want %t", got, tt.wantCA)
			}
			if after.Spec.Configuration.DestinationPath != before.Spec.Configuration.DestinationPath {
				t.Fatalf("destinationPath = %q", after.Spec.Configuration.DestinationPath)
			}
		})
	}
}
