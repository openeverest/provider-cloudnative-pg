package provider

import (
	"context"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
)

func TestMapCNPGBackupStatusPhases(t *testing.T) {
	tests := []struct {
		phase cnpgv1.BackupPhase
		want  backupv1alpha1.BackupState
	}{
		{phase: "", want: backupv1alpha1.BackupStatePending},
		{phase: cnpgv1.BackupPhasePending, want: backupv1alpha1.BackupStatePending},
		{phase: cnpgv1.BackupPhaseStarted, want: backupv1alpha1.BackupStatePending},
		{phase: cnpgv1.BackupPhaseRunning, want: backupv1alpha1.BackupStateRunning},
		{phase: cnpgv1.BackupPhaseFinalizing, want: backupv1alpha1.BackupStateRunning},
		{phase: cnpgv1.BackupPhaseCompleted, want: backupv1alpha1.BackupStateSucceeded},
		{phase: cnpgv1.BackupPhaseFailed, want: backupv1alpha1.BackupStateFailed},
		{phase: cnpgv1.BackupPhaseWalArchivingFailing, want: backupv1alpha1.BackupStateFailed},
		{phase: cnpgv1.BackupPhaseDefinitionInvalid, want: backupv1alpha1.BackupStatePending},
	}
	for _, tt := range tests {
		got := mapCNPGBackupStatus(&cnpgv1.Backup{Status: cnpgv1.BackupStatus{Phase: tt.phase, Error: "boom"}})
		if got.State != tt.want {
			t.Errorf("phase %q: state %q, want %q", tt.phase, got.State, tt.want)
		}
	}
}

func TestSyncBackupVolumeSnapshotClusterMissing(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		cnpgv1.AddToScheme, backupv1alpha1.AddToScheme, corev1alpha1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	instance := instanceWithStorage(true)
	instance.Namespace = testNamespace
	backup := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "backup-1", Namespace: testNamespace},
		Spec:       backupv1alpha1.BackupSpec{VolumeSnapshot: &backupv1alpha1.BackupVolumeSnapshot{}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(instance, backup).Build()
	c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

	got, err := (&Provider{}).SyncBackup(c, backup)
	if err != nil {
		t.Fatalf("SyncBackup: %v", err)
	}
	if got.State != backupv1alpha1.BackupStatePending {
		t.Fatalf("state = %q, want Pending", got.State)
	}
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: backup.Name}, &cnpgv1.Backup{}); !apierrors.IsNotFound(err) {
		t.Fatalf("CNPG Backup created before Cluster exists: %v", err)
	}
}

func TestSyncBackupVolumeSnapshotMissingAfterObserved(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		cnpgv1.AddToScheme, backupv1alpha1.AddToScheme, corev1alpha1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	instance := instanceWithStorage(true)
	instance.Namespace = testNamespace
	cluster := &cnpgv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
		Spec: cnpgv1.ClusterSpec{Backup: &cnpgv1.BackupConfiguration{
			VolumeSnapshot: &cnpgv1.VolumeSnapshotConfiguration{},
		}},
	}
	backup := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "backup-1", Namespace: testNamespace},
		Spec:       backupv1alpha1.BackupSpec{VolumeSnapshot: &backupv1alpha1.BackupVolumeSnapshot{}},
		Status: backupv1alpha1.BackupStatus{OperatorBackupRef: &commonv1alpha1.TypedObjectRef{
			Group: cnpgv1.SchemeGroupVersion.Group, Kind: "Backup", Name: "backup-1",
		}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(instance, cluster, backup).Build()
	c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

	got, err := (&Provider{}).SyncBackup(c, backup)
	if err != nil {
		t.Fatalf("SyncBackup: %v", err)
	}
	if got.State != backupv1alpha1.BackupStateFailed {
		t.Fatalf("state = %q, want Failed (message %q)", got.State, got.Message)
	}
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: backup.Name}, &cnpgv1.Backup{}); !apierrors.IsNotFound(err) {
		t.Fatalf("replacement CNPG Backup created: %v", err)
	}
}

func TestCleanupBackupVolumeSnapshotEdges(t *testing.T) {
	snapshotBackup := func(policy backupv1alpha1.BackupDeletionPolicy) *backupv1alpha1.Backup {
		return &backupv1alpha1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: testNamespace, UID: "backup-uid"},
			Spec: backupv1alpha1.BackupSpec{
				VolumeSnapshot: &backupv1alpha1.BackupVolumeSnapshot{},
				DeletionPolicy: policy,
			},
		}
	}
	cnpgSnap := func(phase cnpgv1.BackupPhase) *cnpgv1.Backup {
		return &cnpgv1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: testNamespace},
			Spec: cnpgv1.BackupSpec{
				Cluster: cnpgv1.LocalObjectReference{Name: "pg"},
				Method:  cnpgv1.BackupMethodVolumeSnapshot,
			},
			Status: cnpgv1.BackupStatus{Phase: phase, BackupID: "b"},
		}
	}

	t.Run("Delete waits while pending, started, or running", func(t *testing.T) {
		for _, phase := range []cnpgv1.BackupPhase{
			cnpgv1.BackupPhasePending, cnpgv1.BackupPhaseStarted, cnpgv1.BackupPhaseRunning,
		} {
			instance := instanceWithStorage(true)
			instance.Namespace = testNamespace
			backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyDelete)
			cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
				instance, backup, cnpgSnap(phase), volumeSnapshotObject("b", "b"),
			).Build()
			c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

			done, err := (&Provider{}).CleanupBackup(c, backup)
			if err != nil || done {
				t.Fatalf("phase %q: done=%t err=%v", phase, done, err)
			}
			got := &unstructured.Unstructured{}
			got.SetGroupVersionKind(volumeSnapshotObject("b", "b").GroupVersionKind())
			if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, got); err != nil {
				t.Fatalf("phase %q deleted VolumeSnapshot: %v", phase, err)
			}
			if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, &cnpgv1.Backup{}); err != nil {
				t.Fatalf("phase %q deleted CNPG Backup: %v", phase, err)
			}
		}
	})

	t.Run("Delete after failed backup removes leftover snapshots including WAL and tablespace names", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyDelete)
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
			instance, backup, cnpgSnap(cnpgv1.BackupPhaseFailed),
			volumeSnapshotObject("b", "b"),
			volumeSnapshotObject("b-wal", "b"),
			volumeSnapshotObject("b-tbs-idx", "b"),
			volumeSnapshotObject("other", "other"),
		).Build()
		c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("done=%t err=%v", done, err)
		}
		for _, name := range []string{"b", "b-wal", "b-tbs-idx"} {
			got := &unstructured.Unstructured{}
			got.SetGroupVersionKind(volumeSnapshotObject(name, "b").GroupVersionKind())
			if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: name}, got); !apierrors.IsNotFound(err) {
				t.Fatalf("VolumeSnapshot %q still present: %v", name, err)
			}
		}
		jobErr := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: backupDeletionJobName("b")}, &batchv1.Job{})
		if jobErr == nil || !apierrors.IsNotFound(jobErr) {
			t.Fatalf("snapshot cleanup created a Barman Job: %v", jobErr)
		}
	})

	t.Run("Delete identifies snapshot backups from the CNPG method when the Backup CR omitted volumeSnapshot", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := &backupv1alpha1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: testNamespace, UID: "backup-uid"},
			Spec:       backupv1alpha1.BackupSpec{DeletionPolicy: backupv1alpha1.BackupDeletionPolicyDelete},
		}
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
			instance, backup, cnpgSnap(cnpgv1.BackupPhaseCompleted), volumeSnapshotObject("b", "b"),
		).Build()
		c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("done=%t err=%v", done, err)
		}
		got := &unstructured.Unstructured{}
		got.SetGroupVersionKind(volumeSnapshotObject("b", "b").GroupVersionKind())
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, got); !apierrors.IsNotFound(err) {
			t.Fatalf("VolumeSnapshot still present: %v", err)
		}
		jobErr := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: backupDeletionJobName("b")}, &batchv1.Job{})
		if jobErr == nil || !apierrors.IsNotFound(jobErr) {
			t.Fatalf("method-based snapshot cleanup created a Barman Job: %v", jobErr)
		}
	})

	t.Run("Delete waits while a labelled snapshot is terminating", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyDelete)
		snap := volumeSnapshotObject("b", "b")
		now := metav1.NewTime(time.Now())
		snap.SetDeletionTimestamp(&now)
		snap.SetFinalizers([]string{"snapshot.storage.kubernetes.io/volumesnapshot-bound-protection"})
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
			instance, backup, snap,
		).Build()
		c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("done=%t err=%v; terminating snapshot must keep cleanup incomplete", done, err)
		}
	})

	t.Run("empty CNPG phase deletes snapshots then the Backup", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyDelete)
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
			instance, backup, cnpgSnap(""), volumeSnapshotObject("b", "b"),
		).Build()
		c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("done=%t err=%v", done, err)
		}
		got := &unstructured.Unstructured{}
		got.SetGroupVersionKind(volumeSnapshotObject("b", "b").GroupVersionKind())
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, got); !apierrors.IsNotFound(err) {
			t.Fatalf("empty-phase cleanup left VolumeSnapshot: %v", err)
		}
	})

	t.Run("invalid definition is not treated as in-progress", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyDelete)
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
			instance, backup, cnpgSnap(cnpgv1.BackupPhaseDefinitionInvalid),
		).Build()
		c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("done=%t err=%v", done, err)
		}
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, &cnpgv1.Backup{}); !apierrors.IsNotFound(err) {
			t.Fatalf("invalid-definition CNPG Backup still present: %v", err)
		}
	})

	t.Run("Delete with missing VolumeSnapshot CRDs finishes", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyDelete)
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(instance, backup).Build()
		wrapped := volumeSnapshotListErrClient{
			Client: cl,
			err:    &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "snapshot.storage.k8s.io", Kind: "VolumeSnapshot"}},
		}
		c := controller.NewContext(context.Background(), wrapped, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || !done {
			t.Fatalf("done=%t err=%v, want done; NoMatch must not leave the Backup Deleting", done, err)
		}
	})
}

type volumeSnapshotListErrClient struct {
	client.Client
	err error
}

func (c volumeSnapshotListErrClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if u, ok := list.(*unstructured.UnstructuredList); ok && u.GetKind() == "VolumeSnapshotList" {
		return c.err
	}
	return c.Client.List(ctx, list, opts...)
}

func TestDeleteBackupVolumeSnapshotsIgnoresUnlabelledSnapshots(t *testing.T) {
	instance := instanceWithStorage(true)
	instance.Namespace = testNamespace
	unlabelled := volumeSnapshotObject("plain", "")
	unlabelled.SetLabels(nil)
	cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(instance, unlabelled).Build()
	c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

	done, err := cnpg.DeleteBackupVolumeSnapshots(c, "b")
	if err != nil || !done {
		t.Fatalf("done=%t err=%v", done, err)
	}
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(unlabelled.GroupVersionKind())
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "plain"}, got); err != nil {
		t.Fatalf("unlabelled VolumeSnapshot was deleted: %v", err)
	}
}
