package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/AlekSi/pointer"
	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	barmancloudv1 "github.com/cloudnative-pg/plugin-barman-cloud/api/v1"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	s3class "github.com/openeverest/openeverest/v2/backupstorageclasses/s3"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg/barman"
)

const testNamespace = "ns"

func cleanupScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	barmancloudv1.AddKnownTypes(scheme)
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, cnpgv1.AddToScheme, corev1alpha1.AddToScheme, backupv1alpha1.AddToScheme, batchv1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	snapGVK := schema.GroupVersionKind{Group: "snapshot.storage.k8s.io", Version: "v1", Kind: "VolumeSnapshot"}
	scheme.AddKnownTypeWithName(snapGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: snapGVK.Group, Version: snapGVK.Version, Kind: "VolumeSnapshotList"}, &unstructured.UnstructuredList{})
	metav1.AddToGroupVersion(scheme, snapGVK.GroupVersion())
	return scheme
}

func TestCleanupBackupWithoutCNPGBackup(t *testing.T) {
	jobWith := func(condition batchv1.JobConditionType) *batchv1.Job {
		job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: backupDeletionJobName("gone"), Namespace: testNamespace}}
		if condition != "" {
			job.Status.Conditions = []batchv1.JobCondition{{Type: condition, Status: corev1.ConditionTrue}}
		}
		return job
	}
	tests := []struct {
		name     string
		observed bool
		job      *batchv1.Job
		wantDone bool
		wantErr  string
	}{
		{name: "never started", wantDone: true},
		{name: "expired under native retention", observed: true, wantDone: true},
		{name: "deletion job running", observed: true, job: jobWith("")},
		{name: "deletion job complete", observed: true, job: jobWith(batchv1.JobComplete), wantDone: true},
		{name: "deletion job failed", observed: true, job: jobWith(batchv1.JobFailed), wantErr: "delete the Job to retry"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := instanceWithStorage(true, "s3")
			instance.Namespace = testNamespace
			backup := &backupv1alpha1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "gone", Namespace: testNamespace},
				Spec:       backupv1alpha1.BackupSpec{DeletionPolicy: backupv1alpha1.BackupDeletionPolicyDelete},
			}
			if tt.observed {
				backup.Status.OperatorBackupRef = &commonv1alpha1.TypedObjectRef{
					Group: cnpgv1.SchemeGroupVersion.Group, Kind: "Backup", Name: backup.Name,
				}
			}
			objects := []client.Object{instance, backup}
			if tt.job != nil {
				objects = append(objects, tt.job)
			}
			cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(objects...).Build()
			c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")
			done, err := (&Provider{}).CleanupBackup(c, backup)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || done != tt.wantDone {
				t.Fatalf("done=%t err=%v, want done=%t", done, err, tt.wantDone)
			}
		})
	}
}

func TestCleanupBackupByCNPGPhase(t *testing.T) {
	tests := []struct {
		name         string
		phase        cnpgv1.BackupPhase
		backupID     string
		wantJob      bool
		wantCNPGGone bool
	}{
		{name: "not yet picked up", wantCNPGGone: true},
		{name: "pending", phase: cnpgv1.BackupPhasePending},
		{name: "running", phase: cnpgv1.BackupPhaseRunning, backupID: "20260101T000000"},
		{name: "finalizing", phase: cnpgv1.BackupPhaseFinalizing, backupID: "20260101T000000"},
		{name: "failed before an ID was assigned", phase: cnpgv1.BackupPhaseFailed, wantCNPGGone: true},
		{name: "invalid definition", phase: cnpgv1.BackupPhaseDefinitionInvalid, wantCNPGGone: true},
		{name: "failed with an ID", phase: cnpgv1.BackupPhaseFailed, backupID: "20260101T000000", wantJob: true},
		{name: "completed", phase: cnpgv1.BackupPhaseCompleted, backupID: "20260101T000000", wantJob: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := instanceWithStorage(true, "s3")
			instance.Namespace = testNamespace
			backup := &backupv1alpha1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: testNamespace, UID: "backup-uid"},
				Spec: backupv1alpha1.BackupSpec{
					StorageRef:     commonv1alpha1.ObjectRef{Name: "s3"},
					DeletionPolicy: backupv1alpha1.BackupDeletionPolicyDelete,
				},
			}
			cnpgBackup := &cnpgv1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: testNamespace},
				Spec:       cnpgv1.BackupSpec{Cluster: cnpgv1.LocalObjectReference{Name: "pg"}},
				Status: cnpgv1.BackupStatus{
					Phase: tt.phase, BackupID: tt.backupID, DestinationPath: "s3://backups/", ServerName: "pg",
				},
			}
			storage := &backupv1alpha1.BackupStorage{
				ObjectMeta: metav1.ObjectMeta{Name: "s3", Namespace: testNamespace},
				Spec: backupv1alpha1.BackupStorageSpec{
					BackupStorageClassRef: commonv1alpha1.ObjectRef{Name: s3class.ClassName},
					Location: backupv1alpha1.BackupStorageLocation{
						ObjectStore: &backupv1alpha1.ObjectStoreLocation{Bucket: "backups"},
					},
					Parameters: &runtime.RawExtension{Raw: []byte(`{"region":"us-east-1","endpointURL":"http://minio:9000"}`)},
					Authentication: commonv1alpha1.Authentication{
						Mode:                 s3class.AuthModeAccessKey,
						CredentialsSecretRef: &commonv1alpha1.SecretRef{Name: "creds"},
					},
				},
			}
			creds := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: testNamespace},
				Data: map[string][]byte{
					s3class.KeyAWSAccessKeyID:     []byte("id"),
					s3class.KeyAWSSecretAccessKey: []byte("secret"),
				},
			}
			cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).
				WithObjects(instance, backup, cnpgBackup, creds, storage).Build()
			c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")
			done, err := (&Provider{}).CleanupBackup(c, backup)
			if err != nil || done {
				t.Fatalf("done=%t err=%v; cleanup must requeue until the CNPG Backup is gone", done, err)
			}
			jobErr := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: backupDeletionJobName("b")}, &batchv1.Job{})
			if gotJob := jobErr == nil; gotJob != tt.wantJob {
				t.Fatalf("deletion Job created = %t, want %t (%v)", gotJob, tt.wantJob, jobErr)
			}
			cnpgErr := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, &cnpgv1.Backup{})
			if gone := apierrors.IsNotFound(cnpgErr); gone != tt.wantCNPGGone {
				t.Fatalf("CNPG Backup deleted = %t, want %t (%v)", gone, tt.wantCNPGGone, cnpgErr)
			}
		})
	}
}

func volumeSnapshotObject(name, backupName string) *unstructured.Unstructured {
	snap := &unstructured.Unstructured{}
	snap.SetGroupVersionKind(schema.GroupVersionKind{Group: "snapshot.storage.k8s.io", Version: "v1", Kind: "VolumeSnapshot"})
	snap.SetNamespace(testNamespace)
	snap.SetName(name)
	snap.SetLabels(map[string]string{cnpg.VolumeSnapshotBackupNameLabel: backupName})
	return snap
}

func TestCleanupBackupVolumeSnapshot(t *testing.T) {
	completedSnapshotBackup := func() *cnpgv1.Backup {
		return &cnpgv1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: testNamespace},
			Spec: cnpgv1.BackupSpec{
				Cluster: cnpgv1.LocalObjectReference{Name: "pg"},
				Method:  cnpgv1.BackupMethodVolumeSnapshot,
			},
			Status: cnpgv1.BackupStatus{
				Phase:    cnpgv1.BackupPhaseCompleted,
				BackupID: "b",
			},
		}
	}
	snapshotBackup := func(policy backupv1alpha1.BackupDeletionPolicy) *backupv1alpha1.Backup {
		return &backupv1alpha1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: testNamespace, UID: "backup-uid"},
			Spec: backupv1alpha1.BackupSpec{
				VolumeSnapshot: &backupv1alpha1.BackupVolumeSnapshot{},
				DeletionPolicy: policy,
			},
		}
	}

	t.Run("Delete removes snapshots then the CNPG Backup and never a Barman Job", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyDelete)
		cnpgBackup := completedSnapshotBackup()
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
			instance, backup, cnpgBackup,
			volumeSnapshotObject("b", "b"),
			volumeSnapshotObject("b-wal", "b"),
			volumeSnapshotObject("other", "other"),
		).Build()
		c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("first pass done=%t err=%v; snapshots are deleted first", done, err)
		}
		for _, name := range []string{"b", "b-wal"} {
			got := &unstructured.Unstructured{}
			got.SetGroupVersionKind(volumeSnapshotObject(name, "b").GroupVersionKind())
			if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: name}, got); !apierrors.IsNotFound(err) {
				t.Fatalf("VolumeSnapshot %q still present: %v", name, err)
			}
		}
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, &cnpgv1.Backup{}); err != nil {
			t.Fatalf("CNPG Backup deleted before snapshots were gone: %v", err)
		}
		jobErr := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: backupDeletionJobName("b")}, &batchv1.Job{})
		if jobErr == nil || !apierrors.IsNotFound(jobErr) {
			t.Fatalf("snapshot Delete must not create a Barman deletion Job: %v", jobErr)
		}

		done, err = (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("second pass done=%t err=%v; CNPG Backup is deleted after snapshots", done, err)
		}
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, &cnpgv1.Backup{}); !apierrors.IsNotFound(err) {
			t.Fatalf("CNPG Backup still present: %v", err)
		}

		done, err = (&Provider{}).CleanupBackup(c, backup)
		if err != nil || !done {
			t.Fatalf("third pass done=%t err=%v, want done", done, err)
		}
		kept := &unstructured.Unstructured{}
		kept.SetGroupVersionKind(volumeSnapshotObject("other", "other").GroupVersionKind())
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "other"}, kept); err != nil {
			t.Fatalf("unrelated VolumeSnapshot was deleted: %v", err)
		}
	})

	t.Run("Retain keeps snapshots and deletes the CNPG Backup", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyRetain)
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
			instance, backup, completedSnapshotBackup(), volumeSnapshotObject("b", "b"),
		).Build()
		c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("done=%t err=%v; cleanup must requeue until the CNPG Backup is gone", done, err)
		}
		got := &unstructured.Unstructured{}
		got.SetGroupVersionKind(volumeSnapshotObject("b", "b").GroupVersionKind())
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, got); err != nil {
			t.Fatalf("Retain deleted VolumeSnapshot: %v", err)
		}
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, &cnpgv1.Backup{}); !apierrors.IsNotFound(err) {
			t.Fatalf("CNPG Backup still present: %v", err)
		}

		done, err = (&Provider{}).CleanupBackup(c, backup)
		if err != nil || !done {
			t.Fatalf("done=%t err=%v, want done", done, err)
		}
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, got); err != nil {
			t.Fatalf("Retain lost VolumeSnapshot after CNPG Backup was gone: %v", err)
		}
	})

	t.Run("Delete waits while the snapshot backup is finalizing", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyDelete)
		cnpgBackup := completedSnapshotBackup()
		cnpgBackup.Status.Phase = cnpgv1.BackupPhaseFinalizing
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
			instance, backup, cnpgBackup, volumeSnapshotObject("b", "b"),
		).Build()
		c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("done=%t err=%v; in-progress cleanup must requeue", done, err)
		}
		got := &unstructured.Unstructured{}
		got.SetGroupVersionKind(volumeSnapshotObject("b", "b").GroupVersionKind())
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, got); err != nil {
			t.Fatalf("in-progress backup lost VolumeSnapshot: %v", err)
		}
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, &cnpgv1.Backup{}); err != nil {
			t.Fatalf("in-progress CNPG Backup was deleted: %v", err)
		}
	})

	t.Run("Delete removes leftover snapshots after the CNPG Backup is gone", func(t *testing.T) {
		instance := instanceWithStorage(true)
		instance.Namespace = testNamespace
		backup := snapshotBackup(backupv1alpha1.BackupDeletionPolicyDelete)
		cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(
			instance, backup, volumeSnapshotObject("b", "b"),
		).Build()
		c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

		done, err := (&Provider{}).CleanupBackup(c, backup)
		if err != nil || done {
			t.Fatalf("done=%t err=%v; leftover snapshots must be deleted", done, err)
		}
		got := &unstructured.Unstructured{}
		got.SetGroupVersionKind(volumeSnapshotObject("b", "b").GroupVersionKind())
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: "b"}, got); !apierrors.IsNotFound(err) {
			t.Fatalf("leftover VolumeSnapshot still present: %v", err)
		}

		done, err = (&Provider{}).CleanupBackup(c, backup)
		if err != nil || !done {
			t.Fatalf("done=%t err=%v, want done", done, err)
		}
	})
}

func instanceWithStorage(enabled bool, storages ...string) *corev1alpha1.Instance {
	backup := &corev1alpha1.InstanceBackupSpec{Enabled: enabled}
	for _, name := range storages {
		backup.Storages = append(backup.Storages, corev1alpha1.InstanceBackupStorage{
			StorageRef: commonv1alpha1.ObjectRef{Name: name},
		})
	}
	return &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg"},
		Spec:       corev1alpha1.InstanceSpec{Backup: backup},
	}
}

func clusterArchivingTo(storage string, enabled bool) *cnpgv1.Cluster {
	return &cnpgv1.Cluster{Spec: cnpgv1.ClusterSpec{Plugins: []cnpgv1.PluginConfiguration{{
		Name:       barman.PluginName,
		Enabled:    pointer.To(enabled),
		Parameters: map[string]string{barman.PluginParameterObjectStore: barman.ObjectStoreName("pg", storage)},
	}}}}
}

func TestBackupStorageBlocker(t *testing.T) {
	tests := []struct {
		name      string
		instance  *corev1alpha1.Instance
		cluster   *cnpgv1.Cluster
		storage   string
		wantState backupv1alpha1.BackupState
	}{
		{
			name:     "configured storage that the cluster archives to",
			instance: instanceWithStorage(true, "s3"),
			cluster:  clusterArchivingTo("s3", true),
			storage:  "s3",
		},
		{
			name:      "storage not configured on the instance",
			instance:  instanceWithStorage(true, "s3"),
			cluster:   clusterArchivingTo("s3", true),
			storage:   "other",
			wantState: backupv1alpha1.BackupStateFailed,
		},
		{
			name:      "backups disabled on the instance",
			instance:  instanceWithStorage(false, "s3"),
			cluster:   clusterArchivingTo("s3", true),
			storage:   "s3",
			wantState: backupv1alpha1.BackupStateFailed,
		},
		{
			name:      "cluster not yet archiving to the configured storage",
			instance:  instanceWithStorage(true, "new"),
			cluster:   clusterArchivingTo("old", true),
			storage:   "new",
			wantState: backupv1alpha1.BackupStatePending,
		},
		{
			name:      "archiver plugin disabled on the cluster",
			instance:  instanceWithStorage(true, "s3"),
			cluster:   clusterArchivingTo("s3", false),
			storage:   "s3",
			wantState: backupv1alpha1.BackupStatePending,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := backupStorageBlocker(tt.instance, tt.cluster, tt.storage)
			if tt.wantState == "" {
				if got != nil {
					t.Fatalf("expected backup to proceed, got %+v", *got)
				}
				return
			}
			if got == nil {
				t.Fatalf("expected state %q, backup was allowed to proceed", tt.wantState)
			}
			if got.State != tt.wantState {
				t.Fatalf("state = %q, want %q (message: %s)", got.State, tt.wantState, got.Message)
			}
		})
	}
}

func TestSyncBackupStorageChecks(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		cnpgv1.AddToScheme, corev1alpha1.AddToScheme, backupv1alpha1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name               string
		instanceStorage    string
		clusterArchiveTo   string
		backupStorage      string
		cnpgBackupExists   bool
		previouslyObserved bool
		wantState          backupv1alpha1.BackupState
		wantCNPGBackup     bool
	}{
		{
			name:               "native retention removed an observed operator backup",
			instanceStorage:    "s3",
			clusterArchiveTo:   "s3",
			backupStorage:      "s3",
			previouslyObserved: true,
			wantState:          backupv1alpha1.BackupStateFailed,
		},
		{
			name:             "storage not configured on the instance",
			instanceStorage:  "s3",
			clusterArchiveTo: "s3",
			backupStorage:    "other",
			wantState:        backupv1alpha1.BackupStateFailed,
		},
		{
			name:             "cluster not yet archiving to the storage",
			instanceStorage:  "new",
			clusterArchiveTo: "old",
			backupStorage:    "new",
			wantState:        backupv1alpha1.BackupStatePending,
		},
		{
			name:             "storage matches",
			instanceStorage:  "s3",
			clusterArchiveTo: "s3",
			backupStorage:    "s3",
			wantState:        backupv1alpha1.BackupStatePending,
			wantCNPGBackup:   true,
		},
		{
			name:             "existing backup is not re-checked after the storage changes",
			instanceStorage:  "new",
			clusterArchiveTo: "new",
			backupStorage:    "old",
			cnpgBackupExists: true,
			wantState:        backupv1alpha1.BackupStateSucceeded,
			wantCNPGBackup:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := instanceWithStorage(true, tt.instanceStorage)
			instance.Namespace = testNamespace

			cluster := clusterArchivingTo(tt.clusterArchiveTo, true)
			cluster.Name = instance.Name
			cluster.Namespace = testNamespace

			backup := &backupv1alpha1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "backup-1", Namespace: testNamespace},
				Spec: backupv1alpha1.BackupSpec{
					StorageRef: commonv1alpha1.ObjectRef{Name: tt.backupStorage},
				},
			}
			if tt.previouslyObserved {
				backup.Status.OperatorBackupRef = &commonv1alpha1.TypedObjectRef{
					Group: cnpgv1.SchemeGroupVersion.Group, Kind: "Backup", Name: backup.Name,
				}
			}

			objects := []client.Object{instance, cluster, backup}
			if tt.cnpgBackupExists {
				objects = append(objects, &cnpgv1.Backup{
					ObjectMeta: metav1.ObjectMeta{Name: backup.Name, Namespace: testNamespace},
					Status:     cnpgv1.BackupStatus{Phase: cnpgv1.BackupPhaseCompleted},
				})
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
			c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

			got, err := (&Provider{}).SyncBackup(c, backup)
			if err != nil {
				t.Fatalf("SyncBackup: %v", err)
			}
			if got.State != tt.wantState {
				t.Errorf("state = %q, want %q (message: %s)", got.State, tt.wantState, got.Message)
			}

			cnpgBackup := &cnpgv1.Backup{}
			err = cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: backup.Name}, cnpgBackup)
			if gotCNPGBackup := err == nil; gotCNPGBackup != tt.wantCNPGBackup {
				t.Fatalf("CNPG Backup exists = %t, want %t (get err: %v)", gotCNPGBackup, tt.wantCNPGBackup, err)
			}
			if tt.wantCNPGBackup && !tt.cnpgBackupExists {
				store := cnpgBackup.Spec.PluginConfiguration.Parameters[barman.PluginParameterObjectStore]
				if want := barman.ObjectStoreName("pg", tt.backupStorage); store != want {
					t.Errorf("CNPG Backup object store = %q, want %q", store, want)
				}
			}
		})
	}
}

func TestSyncBackupVolumeSnapshot(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		cnpgv1.AddToScheme, corev1alpha1.AddToScheme, backupv1alpha1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}

	clusterWithSnapshot := func() *cnpgv1.Cluster {
		return &cnpgv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
			Spec: cnpgv1.ClusterSpec{
				Backup: &cnpgv1.BackupConfiguration{
					VolumeSnapshot: &cnpgv1.VolumeSnapshotConfiguration{ClassName: "csi-snap"},
				},
			},
		}
	}

	tests := []struct {
		name           string
		instance       *corev1alpha1.Instance
		cluster        *cnpgv1.Cluster
		cnpgPhase      cnpgv1.BackupPhase
		cnpgExists     bool
		wantState      backupv1alpha1.BackupState
		wantCNPGBackup bool
		wantMethod     cnpgv1.BackupMethod
		wantMsg        string
	}{
		{
			name:           "creates volumeSnapshot method backup",
			instance:       instanceWithStorage(true, "s3"),
			cluster:        clusterWithSnapshot(),
			wantState:      backupv1alpha1.BackupStatePending,
			wantCNPGBackup: true,
			wantMethod:     cnpgv1.BackupMethodVolumeSnapshot,
		},
		{
			name:      "backups disabled",
			instance:  instanceWithStorage(false, "s3"),
			cluster:   clusterWithSnapshot(),
			wantState: backupv1alpha1.BackupStateFailed,
			wantMsg:   "backups are not enabled",
		},
		{
			name:     "waiting for cluster volumeSnapshot stanza",
			instance: instanceWithStorage(true, "s3"),
			cluster: &cnpgv1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
			},
			wantState: backupv1alpha1.BackupStatePending,
			wantMsg:   "waiting for CloudNativePG cluster volume snapshot configuration",
		},
		{
			name:           "fails volumeSnapshot backup without a WAL archive storage",
			instance:       instanceWithStorage(true),
			cluster:        clusterWithSnapshot(),
			wantState:      backupv1alpha1.BackupStateFailed,
			wantCNPGBackup: false,
			wantMsg:        "requires a BackupStorage",
		},
		{
			name:           "maps completed snapshot backup",
			instance:       instanceWithStorage(true, "s3"),
			cluster:        clusterWithSnapshot(),
			cnpgExists:     true,
			cnpgPhase:      cnpgv1.BackupPhaseCompleted,
			wantState:      backupv1alpha1.BackupStateSucceeded,
			wantCNPGBackup: true,
			wantMethod:     cnpgv1.BackupMethodVolumeSnapshot,
			wantMsg:        "snapshots=PG_DATA=pg-backup-1",
		},
		{
			name:           "maps finalizing snapshot backup as running",
			instance:       instanceWithStorage(true, "s3"),
			cluster:        clusterWithSnapshot(),
			cnpgExists:     true,
			cnpgPhase:      cnpgv1.BackupPhaseFinalizing,
			wantState:      backupv1alpha1.BackupStateRunning,
			wantCNPGBackup: true,
			wantMethod:     cnpgv1.BackupMethodVolumeSnapshot,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.instance.Namespace = testNamespace
			backup := &backupv1alpha1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "backup-1", Namespace: testNamespace},
				Spec: backupv1alpha1.BackupSpec{
					VolumeSnapshot: &backupv1alpha1.BackupVolumeSnapshot{},
				},
			}
			objects := []client.Object{tt.instance, tt.cluster, backup}
			if tt.cnpgExists {
				objects = append(objects, &cnpgv1.Backup{
					ObjectMeta: metav1.ObjectMeta{Name: backup.Name, Namespace: testNamespace},
					Spec: cnpgv1.BackupSpec{
						Cluster: cnpgv1.LocalObjectReference{Name: "pg"},
						Method:  cnpgv1.BackupMethodVolumeSnapshot,
					},
					Status: cnpgv1.BackupStatus{
						Phase: tt.cnpgPhase,
						BackupSnapshotStatus: cnpgv1.BackupSnapshotStatus{
							Elements: []cnpgv1.BackupSnapshotElementStatus{{
								Name: "pg-backup-1",
								Type: "PG_DATA",
							}},
						},
					},
				})
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
			c := controller.NewContext(context.Background(), cl, tt.instance, "provider-cloudnative-pg")

			got, err := (&Provider{}).SyncBackup(c, backup)
			if err != nil {
				t.Fatalf("SyncBackup: %v", err)
			}
			if got.State != tt.wantState {
				t.Fatalf("state = %q, want %q (message: %s)", got.State, tt.wantState, got.Message)
			}
			if tt.wantMsg != "" && !strings.Contains(got.Message, tt.wantMsg) {
				t.Fatalf("message = %q, want substring %q", got.Message, tt.wantMsg)
			}

			cnpgBackup := &cnpgv1.Backup{}
			err = cl.Get(context.Background(), client.ObjectKey{Namespace: testNamespace, Name: backup.Name}, cnpgBackup)
			if gotCNPG := err == nil; gotCNPG != tt.wantCNPGBackup {
				t.Fatalf("CNPG Backup exists = %t, want %t (get err: %v)", gotCNPG, tt.wantCNPGBackup, err)
			}
			if tt.wantCNPGBackup && cnpgBackup.Spec.Method != tt.wantMethod {
				t.Fatalf("method = %q, want %q", cnpgBackup.Spec.Method, tt.wantMethod)
			}
			if tt.wantCNPGBackup && cnpgBackup.Spec.Target != cnpgv1.BackupTargetPrimary {
				t.Fatalf("target = %q, want %q", cnpgBackup.Spec.Target, cnpgv1.BackupTargetPrimary)
			}
			if tt.wantCNPGBackup && cnpgBackup.Spec.PluginConfiguration != nil {
				t.Fatalf("volume snapshot backup must not set PluginConfiguration")
			}
		})
	}
}

func TestBackupDetailsMessageSnapshots(t *testing.T) {
	got := backupDetailsMessage(cnpgv1.BackupStatus{
		BackupSnapshotStatus: cnpgv1.BackupSnapshotStatus{
			Elements: []cnpgv1.BackupSnapshotElementStatus{
				{Name: "data-snap", Type: "PG_DATA"},
				{Name: "wal-snap", Type: "PG_WAL"},
			},
		},
		BeginWal: "0001",
		EndWal:   "0001",
	})
	if want := "snapshots=PG_DATA=data-snap,PG_WAL=wal-snap wal=0001..0001"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSyncRestoreInPlaceUnsupported(t *testing.T) {
	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
	}
	// Ready Cluster would previously make SyncRestore report Succeeded without restoring.
	cluster := &cnpgv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
		Status: cnpgv1.ClusterStatus{
			Instances:      1,
			ReadyInstances: 1,
			CurrentPrimary: "pg-1",
			Conditions: []metav1.Condition{{
				Type:   string(cnpgv1.ConditionClusterReady),
				Status: metav1.ConditionTrue,
			}},
		},
	}
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "inplace", Namespace: testNamespace},
		Spec: backupv1alpha1.RestoreSpec{
			InstanceRef: commonv1alpha1.ObjectRef{Name: "pg"},
			DataSource: backupv1alpha1.DataSource{
				Type:   backupv1alpha1.DataSourceTypeBackup,
				Backup: &backupv1alpha1.DataSourceBackup{BackupRef: commonv1alpha1.ObjectRef{Name: "b"}},
			},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(instance, cluster).Build()
	c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

	got, err := (&Provider{}).SyncRestore(c, restore)
	if err != nil {
		t.Fatalf("SyncRestore: %v", err)
	}
	if got.State != backupv1alpha1.RestoreStateFailed {
		t.Fatalf("state = %q, want Failed", got.State)
	}
	if !strings.Contains(got.Message, "Unsupported") {
		t.Fatalf("message = %q, want Unsupported", got.Message)
	}
}

func TestSyncRestoreSeedingTracksCluster(t *testing.T) {
	completedAt := metav1.Now()
	tests := []struct {
		name      string
		cluster   *cnpgv1.Cluster
		wantState backupv1alpha1.RestoreState
		wantMsg   string
	}{
		{
			name:      "cluster missing",
			wantState: backupv1alpha1.RestoreStatePending,
			wantMsg:   "Waiting for recovery Cluster",
		},
		{
			name: "cluster still recovering",
			cluster: &cnpgv1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
				Status:     cnpgv1.ClusterStatus{Phase: cnpgv1.PhaseWaitingForUser, PhaseReason: "recovering"},
			},
			wantState: backupv1alpha1.RestoreStateRunning,
			wantMsg:   "recovering",
		},
		{
			name: "cluster ready after recovery",
			cluster: &cnpgv1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
				Status: cnpgv1.ClusterStatus{
					Instances:      1,
					ReadyInstances: 1,
					CurrentPrimary: "pg-1",
					Conditions: []metav1.Condition{{
						Type:               string(cnpgv1.ConditionClusterReady),
						Status:             metav1.ConditionTrue,
						LastTransitionTime: completedAt,
					}},
				},
			},
			wantState: backupv1alpha1.RestoreStateSucceeded,
			wantMsg:   "CloudNativePG recovery completed",
		},
		{
			name: "cluster unrecoverable",
			cluster: &cnpgv1.Cluster{
				ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
				Status: cnpgv1.ClusterStatus{
					Phase:       cnpgv1.PhaseUnrecoverable,
					PhaseReason: "backup missing",
				},
			},
			wantState: backupv1alpha1.RestoreStateFailed,
			wantMsg:   "backup missing",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := &corev1alpha1.Instance{
				ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
				Spec: corev1alpha1.InstanceSpec{
					DataSource: &backupv1alpha1.DataSource{
						Type:   backupv1alpha1.DataSourceTypeBackup,
						Backup: &backupv1alpha1.DataSourceBackup{BackupRef: commonv1alpha1.ObjectRef{Name: "b"}},
					},
				},
			}
			restore := &backupv1alpha1.Restore{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pg" + controller.DataSourceRestoreNameSuffix,
					Namespace: testNamespace,
				},
				Spec: backupv1alpha1.RestoreSpec{
					InstanceRef: commonv1alpha1.ObjectRef{Name: "pg"},
					DataSource:  *instance.Spec.DataSource,
				},
			}
			objects := []client.Object{instance}
			if tt.cluster != nil {
				objects = append(objects, tt.cluster)
			}
			cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(objects...).Build()
			c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

			got, err := (&Provider{}).SyncRestore(c, restore)
			if err != nil {
				t.Fatalf("SyncRestore: %v", err)
			}
			if got.State != tt.wantState {
				t.Fatalf("state = %q, want %q (message: %s)", got.State, tt.wantState, got.Message)
			}
			if !strings.Contains(got.Message, tt.wantMsg) {
				t.Fatalf("message = %q, want substring %q", got.Message, tt.wantMsg)
			}
		})
	}
}

func TestCleanupRestoreNoOp(t *testing.T) {
	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
	}
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "inplace", Namespace: testNamespace},
	}
	cl := fake.NewClientBuilder().WithScheme(cleanupScheme(t)).WithObjects(instance).Build()
	c := controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg")

	done, err := (&Provider{}).CleanupRestore(c, restore)
	if err != nil || !done {
		t.Fatalf("done=%t err=%v, want done=true", done, err)
	}
}

func TestRestoreWatchesCluster(t *testing.T) {
	watches := (&Provider{}).RestoreWatches()
	if len(watches) != 1 {
		t.Fatalf("RestoreWatches len = %d, want 1", len(watches))
	}
	if watches[0].Owned {
		t.Fatal("Cluster watch must be external; Cluster is owned by the Instance, not the Restore")
	}
	if _, ok := watches[0].Object.(*cnpgv1.Cluster); !ok {
		t.Fatalf("watched object = %T, want *cnpgv1.Cluster", watches[0].Object)
	}
}
