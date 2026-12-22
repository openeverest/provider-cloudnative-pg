package provider

import (
	"context"
	"testing"

	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

func TestWatchVolumeSnapshotClassesIfAvailable(t *testing.T) {
	p := New()
	before := len(p.WatchConfigs)

	require.NoError(t, p.WatchVolumeSnapshotClassesIfAvailable(meta.NewDefaultRESTMapper(nil), nil))
	require.Equal(t, before, len(p.WatchConfigs), "missing CRDs must not register a watch")

	gvk := schema.GroupVersionKind{Group: "snapshot.storage.k8s.io", Version: "v1", Kind: "VolumeSnapshotClass"}
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{gvk.GroupVersion()})
	mapper.Add(gvk, meta.RESTScopeRoot)
	require.NoError(t, p.WatchVolumeSnapshotClassesIfAvailable(mapper, fake.NewClientBuilder().Build()))
	require.Equal(t, before+1, len(p.WatchConfigs))
	require.False(t, p.WatchConfigs[len(p.WatchConfigs)-1].Owned)
	require.Equal(t, cnpg.VolumeSnapshotClassObject().GroupVersionKind(), p.WatchConfigs[len(p.WatchConfigs)-1].Object.GetObjectKind().GroupVersionKind())
}

func TestListInstancesForVolumeSnapshotClass(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1alpha1.AddToScheme(scheme))

	match := snapshotWatchInstance("ns", "pg", common.ProviderName, true, "csi-snap")
	otherClass := snapshotWatchInstance("ns", "other-class", common.ProviderName, true, "other-snap")
	otherProvider := snapshotWatchInstance("ns", "other-provider", "someone-else", true, "csi-snap")
	disabled := snapshotWatchInstance("ns", "disabled", common.ProviderName, false, "csi-snap")
	emptyClass := snapshotWatchInstance("ns", "default-class", common.ProviderName, true, "")
	noSnapshot := snapshotWatchInstance("ns", "barman-only", common.ProviderName, true, "")
	noSnapshot.Spec.Backup.VolumeSnapshot = nil

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		match, otherClass, otherProvider, disabled, emptyClass, noSnapshot,
	).Build()

	got := listInstancesForVolumeSnapshotClass(context.Background(), cl, "csi-snap")
	require.Equal(t, []reconcile.Request{{
		NamespacedName: client.ObjectKey{Namespace: "ns", Name: "pg"},
	}}, got)
}

func snapshotWatchInstance(ns, name, provider string, enabled bool, className string) *corev1alpha1.Instance {
	return &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: corev1alpha1.InstanceSpec{
			ProviderRef: commonv1alpha1.ObjectRef{Name: provider},
			Backup: &corev1alpha1.InstanceBackupSpec{
				Enabled:        enabled,
				ClassRef:       commonv1alpha1.ObjectRef{Name: "cnpg-barman-plugin"},
				VolumeSnapshot: &corev1alpha1.InstanceBackupVolumeSnapshot{ClassName: className},
			},
		},
	}
}
