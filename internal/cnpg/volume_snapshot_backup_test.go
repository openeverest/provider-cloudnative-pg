package cnpg

import (
	"context"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	testNS        = "ns"
	testInstance  = "pg"
	testClassName = "cnpg-barman-plugin"
	testSnapClass = "csi-hostpath-snapclass"
)

func volumeSnapshotScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		cnpgv1.AddToScheme, corev1alpha1.AddToScheme, backupv1alpha1.AddToScheme,
	} {
		require.NoError(t, add(scheme))
	}
	scheme.AddKnownTypeWithName(volumeSnapshotClassGVK, &unstructured.Unstructured{})
	metav1.AddToGroupVersion(scheme, volumeSnapshotClassGVK.GroupVersion())
	return scheme
}

func volumeSnapshotBackupClass(classNameSupport backupv1alpha1.VolumeSnapshotOptionSupport) *backupv1alpha1.BackupClass {
	return &backupv1alpha1.BackupClass{
		ObjectMeta: metav1.ObjectMeta{Name: testClassName},
		Spec: backupv1alpha1.BackupClassSpec{
			ExecutionMode: backupv1alpha1.BackupExecutionModeProviderManaged,
			ProviderManaged: &backupv1alpha1.ProviderManagedSpec{
				ProviderRef: commonv1alpha1.ObjectRef{Name: "provider-cloudnative-pg"},
			},
			BackupStorageClasses: []backupv1alpha1.BackupStorageClassSupport{{
				Name:      "s3",
				AuthModes: []string{"AccessKey"},
			}},
			VolumeSnapshot: &backupv1alpha1.BackupClassVolumeSnapshot{
				ClassName: classNameSupport,
			},
		},
	}
}

func TestApplyVolumeSnapshotBackup(t *testing.T) {
	snapClass := &unstructured.Unstructured{}
	snapClass.SetGroupVersionKind(volumeSnapshotClassGVK)
	snapClass.SetName(testSnapClass)

	storageOnlyClass := volumeSnapshotBackupClass(backupv1alpha1.VolumeSnapshotOptionSupported)
	storageOnlyClass.Spec.VolumeSnapshot = nil

	tests := []struct {
		name          string
		enabled       bool
		instanceVS    *corev1alpha1.InstanceBackupVolumeSnapshot
		objects       []client.Object
		liveCluster   *cnpgv1.Cluster
		wantSet       bool
		wantClassName string
		wantReason    string
	}{
		{
			name:    "backups disabled",
			enabled: false,
		},
		{
			name:    "no instance volumeSnapshot but class supports snapshots",
			enabled: true,
			objects: []client.Object{volumeSnapshotBackupClass(backupv1alpha1.VolumeSnapshotOptionSupported)},
			wantSet: true,
		},
		{
			name:          "instance className rendered when Supported",
			enabled:       true,
			instanceVS:    &corev1alpha1.InstanceBackupVolumeSnapshot{ClassName: testSnapClass},
			objects:       []client.Object{volumeSnapshotBackupClass(backupv1alpha1.VolumeSnapshotOptionSupported), snapClass},
			wantSet:       true,
			wantClassName: testSnapClass,
		},
		{
			name:       "missing VolumeSnapshotClass is rejected and left unset",
			enabled:    true,
			instanceVS: &corev1alpha1.InstanceBackupVolumeSnapshot{ClassName: testSnapClass},
			objects:    []client.Object{volumeSnapshotBackupClass(backupv1alpha1.VolumeSnapshotOptionSupported)},
			wantReason: corev1alpha1.ReasonVolumeSnapshotRejected,
		},
		{
			name:       "rejected config holds live Cluster volumeSnapshot",
			enabled:    true,
			instanceVS: &corev1alpha1.InstanceBackupVolumeSnapshot{ClassName: testSnapClass},
			objects:    []client.Object{volumeSnapshotBackupClass(backupv1alpha1.VolumeSnapshotOptionSupported)},
			liveCluster: &cnpgv1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS},
				Spec: cnpgv1.ClusterSpec{
					Backup: &cnpgv1.BackupConfiguration{
						VolumeSnapshot: &cnpgv1.VolumeSnapshotConfiguration{ClassName: "previous"},
					},
				},
			},
			wantSet:       true,
			wantClassName: "previous",
			wantReason:    corev1alpha1.ReasonVolumeSnapshotRejected,
		},
		{
			name:       "class without volumeSnapshot leaves instance config unset",
			enabled:    true,
			instanceVS: &corev1alpha1.InstanceBackupVolumeSnapshot{},
			objects:    []client.Object{storageOnlyClass},
			wantReason: corev1alpha1.ReasonVolumeSnapshotUnsupported,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := &corev1alpha1.Instance{
				ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS},
				Spec: corev1alpha1.InstanceSpec{
					Backup: &corev1alpha1.InstanceBackupSpec{
						Enabled:        tt.enabled,
						ClassRef:       commonv1alpha1.ObjectRef{Name: testClassName},
						VolumeSnapshot: tt.instanceVS,
					},
				},
			}
			objects := append([]client.Object{in}, tt.objects...)
			if tt.liveCluster != nil {
				objects = append(objects, tt.liveCluster)
			}
			cl := fake.NewClientBuilder().WithScheme(volumeSnapshotScheme(t)).WithObjects(objects...).Build()
			c := controller.NewContext(context.Background(), cl, in, "provider-cloudnative-pg")
			pg := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS}}

			require.NoError(t, ApplyVolumeSnapshotBackup(c, pg))

			if !tt.wantSet {
				require.Nil(t, pg.Spec.Backup)
			} else {
				require.NotNil(t, pg.Spec.Backup)
				require.NotNil(t, pg.Spec.Backup.VolumeSnapshot)
				require.Equal(t, tt.wantClassName, pg.Spec.Backup.VolumeSnapshot.ClassName)
			}

			if tt.wantReason == "" {
				return
			}
			resolved, err := c.BackupVolumeSnapshot()
			require.NoError(t, err)
			require.NotNil(t, resolved)
			require.False(t, resolved.Apply())
			require.Equal(t, tt.wantReason, resolved.Reason)
		})
	}
}

func TestValidateVolumeSnapshotClass(t *testing.T) {
	snapClass := &unstructured.Unstructured{}
	snapClass.SetGroupVersionKind(volumeSnapshotClassGVK)
	snapClass.SetName(testSnapClass)

	in := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS},
	}
	cl := fake.NewClientBuilder().WithScheme(volumeSnapshotScheme(t)).WithObjects(in, snapClass).Build()
	c := controller.NewContext(context.Background(), cl, in, "provider-cloudnative-pg")

	require.NoError(t, ValidateVolumeSnapshotClass(c, testSnapClass))
	err := ValidateVolumeSnapshotClass(c, "missing")
	require.ErrorContains(t, err, `VolumeSnapshotClass "missing" not found`)
}
