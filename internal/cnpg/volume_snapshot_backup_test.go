package cnpg

import (
	"context"
	"fmt"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/provider-cloudnative-pg/definition/backupclasses"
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
	require.NoError(t, AddVolumeSnapshotToScheme(scheme))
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
			name:       "empty className uses the CSI driver default",
			enabled:    true,
			instanceVS: &corev1alpha1.InstanceBackupVolumeSnapshot{},
			objects:    []client.Object{volumeSnapshotBackupClass(backupv1alpha1.VolumeSnapshotOptionSupported)},
			wantSet:    true,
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
						// Get of a live Cluster includes CRD defaults. Holding
						// the DeepCopy would apply those fields.
						VolumeSnapshot: &cnpgv1.VolumeSnapshotConfiguration{
							ClassName:              "previous",
							SnapshotOwnerReference: cnpgv1.SnapshotOwnerReferenceNone,
							Online:                 ptr.To(true),
							OnlineConfiguration: cnpgv1.OnlineConfiguration{
								WaitForArchive:      ptr.To(true),
								ImmediateCheckpoint: ptr.To(false),
							},
						},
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
				require.Nil(t, pg.Spec.Backup.VolumeSnapshot.Online)
				require.Nil(t, pg.Spec.Backup.VolumeSnapshot.OnlineConfiguration.WaitForArchive)
				require.Nil(t, pg.Spec.Backup.VolumeSnapshot.OnlineConfiguration.ImmediateCheckpoint)
				require.Empty(t, pg.Spec.Backup.VolumeSnapshot.SnapshotOwnerReference)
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
	require.True(t, apierrors.IsNotFound(err), "missing class must stay NotFound, got %v", err)
}

type volumeSnapshotClassGetClient struct {
	client.Client
	err error
}

func (c volumeSnapshotClassGetClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if u, ok := obj.(*unstructured.Unstructured); ok && u.GroupVersionKind() == volumeSnapshotClassGVK {
		return c.err
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

type volumeSnapshotClassListClient struct {
	client.Client
	err error
}

func (c volumeSnapshotClassListClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if u, ok := list.(*unstructured.UnstructuredList); ok && u.GroupVersionKind() == volumeSnapshotClassListGVK {
		return c.err
	}
	return c.Client.List(ctx, list, opts...)
}

type volumeSnapshotListClient struct {
	client.Client
	err error
}

func (c volumeSnapshotListClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if u, ok := list.(*unstructured.UnstructuredList); ok && u.GroupVersionKind() == volumeSnapshotListGVK {
		return c.err
	}
	return c.Client.List(ctx, list, opts...)
}

func TestApplyVolumeSnapshotBackupClassLookupErrors(t *testing.T) {
	in := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS},
		Spec: corev1alpha1.InstanceSpec{
			Backup: &corev1alpha1.InstanceBackupSpec{
				Enabled:        true,
				ClassRef:       commonv1alpha1.ObjectRef{Name: testClassName},
				VolumeSnapshot: &corev1alpha1.InstanceBackupVolumeSnapshot{ClassName: testSnapClass},
			},
		},
	}
	class := volumeSnapshotBackupClass(backupv1alpha1.VolumeSnapshotOptionSupported)

	t.Run("transient Get error is retried, not rejected", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(volumeSnapshotScheme(t)).WithObjects(in, class).Build()
		wrapped := volumeSnapshotClassGetClient{
			Client: cl,
			err:    apierrors.NewInternalError(fmt.Errorf("apiserver unavailable")),
		}
		c := controller.NewContext(context.Background(), wrapped, in, "provider-cloudnative-pg")
		pg := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS}}

		err := ApplyVolumeSnapshotBackup(c, pg)
		require.Error(t, err)
		require.Nil(t, controller.AsBackupConfigError(err))
		resolved, resolveErr := c.BackupVolumeSnapshot()
		require.NoError(t, resolveErr)
		require.True(t, resolved.Apply(), "a transient lookup must not reject the className")
		require.Nil(t, pg.Spec.Backup)
	})

	t.Run("missing VolumeSnapshot CRDs hold and do not fail apply", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(volumeSnapshotScheme(t)).WithObjects(in, class).Build()
		wrapped := volumeSnapshotClassGetClient{
			Client: cl,
			err:    &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: volumeSnapshotAPIGroup, Kind: "VolumeSnapshotClass"}},
		}
		c := controller.NewContext(context.Background(), wrapped, in, "provider-cloudnative-pg")
		pg := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS}}
		pg.Spec.Instances = 2

		require.NoError(t, ApplyVolumeSnapshotBackup(c, pg))
		require.Nil(t, pg.Spec.Backup, "no live stanza to hold")
		require.Equal(t, 2, pg.Spec.Instances)
		resolved, resolveErr := c.BackupVolumeSnapshot()
		require.NoError(t, resolveErr)
		require.False(t, resolved.Apply())
		require.Equal(t, ReasonVolumeSnapshotCRDMissing, resolved.Reason)
		require.NotEqual(t, corev1alpha1.ReasonVolumeSnapshotRejected, resolved.Reason)
	})

	t.Run("missing VolumeSnapshot CRDs hold live className", func(t *testing.T) {
		live := &cnpgv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS},
			Spec: cnpgv1.ClusterSpec{
				Backup: &cnpgv1.BackupConfiguration{
					VolumeSnapshot: &cnpgv1.VolumeSnapshotConfiguration{ClassName: "previous"},
				},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(volumeSnapshotScheme(t)).WithObjects(in, class, live).Build()
		wrapped := volumeSnapshotClassGetClient{
			Client: cl,
			err:    &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: volumeSnapshotAPIGroup, Kind: "VolumeSnapshotClass"}},
		}
		c := controller.NewContext(context.Background(), wrapped, in, "provider-cloudnative-pg")
		pg := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS}}
		pg.Spec.Instances = 2

		require.NoError(t, ApplyVolumeSnapshotBackup(c, pg))
		require.NotNil(t, pg.Spec.Backup)
		require.Equal(t, "previous", pg.Spec.Backup.VolumeSnapshot.ClassName)
		require.Nil(t, pg.Spec.Backup.VolumeSnapshot.Online)
		require.Equal(t, 2, pg.Spec.Instances)
		resolved, resolveErr := c.BackupVolumeSnapshot()
		require.NoError(t, resolveErr)
		require.False(t, resolved.Apply())
		require.Equal(t, ReasonVolumeSnapshotCRDMissing, resolved.Reason)
	})

	t.Run("empty className with missing VolumeSnapshot CRDs holds and does not fail apply", func(t *testing.T) {
		empty := in.DeepCopy()
		empty.Spec.Backup.VolumeSnapshot = &corev1alpha1.InstanceBackupVolumeSnapshot{}
		cl := fake.NewClientBuilder().WithScheme(volumeSnapshotScheme(t)).WithObjects(empty, class).Build()
		wrapped := volumeSnapshotClassListClient{
			Client: cl,
			err:    &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: volumeSnapshotAPIGroup, Kind: "VolumeSnapshotClass"}},
		}
		c := controller.NewContext(context.Background(), wrapped, empty, "provider-cloudnative-pg")
		pg := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS}}
		pg.Spec.Instances = 2

		require.NoError(t, ApplyVolumeSnapshotBackup(c, pg))
		require.Nil(t, pg.Spec.Backup, "no live stanza to hold")
		require.Equal(t, 2, pg.Spec.Instances)
		resolved, resolveErr := c.BackupVolumeSnapshot()
		require.NoError(t, resolveErr)
		require.False(t, resolved.Apply())
		require.Equal(t, ReasonVolumeSnapshotCRDMissing, resolved.Reason)
		require.NotEqual(t, corev1alpha1.ReasonVolumeSnapshotRejected, resolved.Reason)
	})
}

func TestDeleteBackupVolumeSnapshots(t *testing.T) {
	snap := func(name, backupName string) *unstructured.Unstructured {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(volumeSnapshotGVK)
		obj.SetNamespace(testNS)
		obj.SetName(name)
		obj.SetLabels(map[string]string{VolumeSnapshotBackupNameLabel: backupName})
		return obj
	}
	in := &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS}}
	cl := fake.NewClientBuilder().WithScheme(volumeSnapshotScheme(t)).WithObjects(
		in,
		snap("b", "b"),
		snap("b-wal", "b"),
		snap("other", "other"),
	).Build()
	c := controller.NewContext(context.Background(), cl, in, "provider-cloudnative-pg")

	done, err := DeleteBackupVolumeSnapshots(c, "b")
	require.NoError(t, err)
	require.False(t, done, "cleanup waits until the labelled snapshots are gone")

	for _, name := range []string{"b", "b-wal"} {
		got := &unstructured.Unstructured{}
		got.SetGroupVersionKind(volumeSnapshotGVK)
		require.True(t, apierrors.IsNotFound(cl.Get(context.Background(), client.ObjectKey{Namespace: testNS, Name: name}, got)))
	}
	kept := &unstructured.Unstructured{}
	kept.SetGroupVersionKind(volumeSnapshotGVK)
	require.NoError(t, cl.Get(context.Background(), client.ObjectKey{Namespace: testNS, Name: "other"}, kept))

	done, err = DeleteBackupVolumeSnapshots(c, "b")
	require.NoError(t, err)
	require.True(t, done)
}

func TestDeleteBackupVolumeSnapshotsMissingCRDs(t *testing.T) {
	in := &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNS}}
	cl := fake.NewClientBuilder().WithScheme(volumeSnapshotScheme(t)).WithObjects(in).Build()
	wrapped := volumeSnapshotListClient{
		Client: cl,
		err:    &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: volumeSnapshotAPIGroup, Kind: "VolumeSnapshot"}},
	}
	c := controller.NewContext(context.Background(), wrapped, in, "provider-cloudnative-pg")

	done, err := DeleteBackupVolumeSnapshots(c, "b")
	require.NoError(t, err)
	require.True(t, done, "NoMatch means there is nothing to delete")
}

func TestShippedBackupClassSupportsVolumeSnapshot(t *testing.T) {
	classes := backupclasses.Shipped()
	require.NotEmpty(t, classes)
	var found bool
	for _, class := range classes {
		if class.Name != testClassName {
			continue
		}
		found = true
		require.True(t, class.Spec.SupportsVolumeSnapshot())
		require.NotNil(t, class.Spec.VolumeSnapshot)
		require.Equal(t, backupv1alpha1.VolumeSnapshotOptionSupported, class.Spec.VolumeSnapshot.ClassName)
	}
	require.True(t, found, "shipped class %q", testClassName)
}

func TestVolumeSnapshotCRDMissing(t *testing.T) {
	require.Nil(t, VolumeSnapshotCRDMissing(nil))
	require.Nil(t, VolumeSnapshotCRDMissing(apierrors.NewNotFound(schema.GroupResource{Resource: "volumesnapshotclasses"}, "x")))
	got := VolumeSnapshotCRDMissing(&meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: volumeSnapshotAPIGroup, Kind: "VolumeSnapshotClass"}})
	require.NotNil(t, got)
	require.Equal(t, ReasonVolumeSnapshotCRDMissing, got.Reason)
}

func TestVolumeSnapshotClassCRDAvailable(t *testing.T) {
	missing := meta.NewDefaultRESTMapper(nil)
	available, err := VolumeSnapshotClassCRDAvailable(missing)
	require.NoError(t, err)
	require.False(t, available)

	present := meta.NewDefaultRESTMapper([]schema.GroupVersion{volumeSnapshotClassGVK.GroupVersion()})
	present.Add(volumeSnapshotClassGVK, meta.RESTScopeRoot)
	available, err = VolumeSnapshotClassCRDAvailable(present)
	require.NoError(t, err)
	require.True(t, available)
}

func TestVolumeSnapshotConfigurationLeavesCNPGDefaults(t *testing.T) {
	got := VolumeSnapshotConfiguration(testSnapClass)
	require.Equal(t, testSnapClass, got.ClassName)
	require.Nil(t, got.Online)
	require.Nil(t, got.OnlineConfiguration.WaitForArchive)
	require.Nil(t, got.OnlineConfiguration.ImmediateCheckpoint)
	require.Empty(t, got.SnapshotOwnerReference)
}
