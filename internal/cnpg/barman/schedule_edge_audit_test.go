package barman

import (
	"context"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestValidateVolumeSnapshotScheduleEdges(t *testing.T) {
	if err := ValidateSchedules(&corev1alpha1.InstanceBackupSpec{
		VolumeSnapshot: &corev1alpha1.InstanceBackupVolumeSnapshot{
			Schedules: []corev1alpha1.InstanceVolumeSnapshotSchedule{
				{Name: "Daily_Snap", Cron: "0 2 * * *", Enabled: true},
			},
		},
	}); err == nil {
		t.Fatal("expected invalid schedule name to fail")
	}
	if err := ValidateSchedules(&corev1alpha1.InstanceBackupSpec{
		VolumeSnapshot: &corev1alpha1.InstanceBackupVolumeSnapshot{
			Schedules: []corev1alpha1.InstanceVolumeSnapshotSchedule{
				{Name: "daily-snap", Cron: "0 0 2 * * *", Enabled: true},
			},
		},
	}); err == nil {
		t.Fatal("expected 6-field cron to fail")
	}
}

func TestSyncVolumeSnapshotScheduledBackupsWaitsForCluster(t *testing.T) {
	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace, UID: types.UID("instance-uid")},
		Spec: corev1alpha1.InstanceSpec{Backup: &corev1alpha1.InstanceBackupSpec{
			Enabled: true,
			VolumeSnapshot: &corev1alpha1.InstanceBackupVolumeSnapshot{
				Schedules: []corev1alpha1.InstanceVolumeSnapshotSchedule{
					{Name: "daily-snap", Cron: "0 2 * * *", Enabled: true},
				},
			},
		}},
	}
	ctx, cl := storageTestContext(t, instance)
	if err := SyncScheduledBackups(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "pg-daily-snap"}, &cnpgv1.ScheduledBackup{}); err == nil {
		t.Fatal("snapshot ScheduledBackup created before the Cluster exists")
	}

	cluster := &cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace}}
	if err := cl.Create(context.Background(), cluster); err != nil {
		t.Fatal(err)
	}
	ctx, _ = storageTestContextWithClient(cl, instance)
	if err := SyncScheduledBackups(ctx); err != nil {
		t.Fatalf("sync without stanza: %v", err)
	}
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "pg-daily-snap"}, &cnpgv1.ScheduledBackup{}); err == nil {
		t.Fatal("snapshot ScheduledBackup created before Cluster.spec.backup.volumeSnapshot")
	}
}
