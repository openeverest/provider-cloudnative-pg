package provider

import (
	"context"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	cnpgutils "github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

func TestMirrorVolumeSnapshotEdges(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns"},
		Spec: corev1alpha1.InstanceSpec{
			ProviderRef: commonv1alpha1.ObjectRef{Name: common.ProviderName},
			Backup: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: commonv1alpha1.ObjectRef{Name: "cnpg-barman-plugin"},
				VolumeSnapshot: &corev1alpha1.InstanceBackupVolumeSnapshot{
					Schedules: []corev1alpha1.InstanceVolumeSnapshotSchedule{
						{Name: "daily-snap", Cron: "0 2 * * *", Enabled: true},
					},
				},
			},
		},
	}
	pluginScheduled := &cnpgv1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pg-daily-snap-20261005",
			Namespace: "ns",
			Labels:    map[string]string{cnpgutils.ParentScheduledBackupLabelName: "pg-daily-snap"},
		},
		Spec: cnpgv1.BackupSpec{
			Cluster: cnpgv1.LocalObjectReference{Name: "pg"},
			Method:  cnpgv1.BackupMethodPlugin,
		},
	}

	t.Run("plugin backup is not mirrored as a volume snapshot schedule", func(t *testing.T) {
		got, err := New().Mirror(context.Background(), fake.NewClientBuilder().WithScheme(scheme).WithObjects(instance).Build(), pluginScheduled)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			t.Fatalf("expected no mirror, got %+v", got)
		}
	})

	t.Run("snapshot backup is skipped after its schedule is removed", func(t *testing.T) {
		removed := instance.DeepCopy()
		removed.Spec.Backup.VolumeSnapshot.Schedules = nil
		backup := pluginScheduled.DeepCopy()
		backup.Spec.Method = cnpgv1.BackupMethodVolumeSnapshot
		got, err := New().Mirror(context.Background(), fake.NewClientBuilder().WithScheme(scheme).WithObjects(removed).Build(), backup)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			t.Fatalf("expected no mirror, got %+v", got)
		}
	})
}
