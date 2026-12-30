package barman

import (
	"strings"
	"testing"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	cnpgutils "github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/provider-cloudnative-pg/definition/components"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestBuildRecoveryConfigVolumeSnapshot(t *testing.T) {
	const sourceLocation = "team/backups/ns/pg-src/uid-src/s3"
	restoreSource := ObjectStoreName("pg", RestoreSourceRole)

	online := ptr.To(true)
	offline := ptr.To(false)
	stoppedAt := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	const wantTargetLSN = "0/3000028"

	snapshotBackup := func(online *bool, elements ...cnpgv1.BackupSnapshotElementStatus) *cnpgv1.Backup {
		return &cnpgv1.Backup{
			ObjectMeta: metav1.ObjectMeta{Name: "snap", Namespace: testNamespace},
			Spec: cnpgv1.BackupSpec{
				Cluster: cnpgv1.LocalObjectReference{Name: "pg-src"},
				Method:  cnpgv1.BackupMethodVolumeSnapshot,
			},
			Status: cnpgv1.BackupStatus{
				Phase:      cnpgv1.BackupPhaseCompleted,
				Online:     online,
				ServerName: "pg-src",
				StoppedAt:  &stoppedAt,
				EndLSN:     wantTargetLSN,
				BackupSnapshotStatus: cnpgv1.BackupSnapshotStatus{
					Elements: elements,
				},
			},
		}
	}
	oeSnapshot := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "snap", Namespace: testNamespace},
		Spec: backupv1alpha1.BackupSpec{
			VolumeSnapshot: &backupv1alpha1.BackupVolumeSnapshot{},
			Origin: backupv1alpha1.BackupOrigin{
				Type:        backupv1alpha1.BackupOriginTypeInstance,
				InstanceRef: &commonv1alpha1.ObjectRef{Name: "pg-src"},
			},
		},
		Status: backupv1alpha1.BackupStatus{State: backupv1alpha1.BackupStateSucceeded},
	}
	sourceInstance := func(withArchive bool) *corev1alpha1.Instance {
		src := &corev1alpha1.Instance{
			ObjectMeta: metav1.ObjectMeta{Name: "pg-src", Namespace: testNamespace, UID: "uid-src"},
			Spec: corev1alpha1.InstanceSpec{
				Backup: &corev1alpha1.InstanceBackupSpec{Enabled: true},
			},
		}
		if withArchive {
			src.Spec.Backup.Storages = []corev1alpha1.InstanceBackupStorage{{
				StorageRef: commonv1alpha1.ObjectRef{Name: "s3"},
			}}
			src.Status = recordedLocation("s3", sourceLocation)
		}
		return src
	}
	pgData := cnpgv1.BackupSnapshotElementStatus{Name: "snap", Type: string(cnpgutils.PVCRolePgData)}
	pgWal := cnpgv1.BackupSnapshotElementStatus{Name: "snap-wal", Type: string(cnpgutils.PVCRolePgWal)}

	tests := []struct {
		name         string
		objects      []client.Object
		wantWait     string
		wantErr      string
		wantSource   bool
		wantExternal bool
	}{
		{
			name: "online snapshot backup recovers from the Backup and the source WAL archive",
			objects: []client.Object{
				oeSnapshot,
				snapshotBackup(online, pgData),
				sourceInstance(true),
			},
			wantSource:   true,
			wantExternal: true,
		},
		{
			name: "cold snapshot backup with a WAL snapshot needs no archive",
			objects: []client.Object{
				oeSnapshot,
				snapshotBackup(offline, pgData, pgWal),
				sourceInstance(false),
			},
		},
		{
			name: "waits for the CloudNativePG Backup",
			objects: []client.Object{
				oeSnapshot,
			},
			wantWait: `CloudNativePG Backup "snap" not yet present`,
		},
		{
			name: "online snapshot backup without a WAL archive is rejected",
			objects: []client.Object{
				oeSnapshot,
				snapshotBackup(online, pgData),
				sourceInstance(false),
			},
			wantErr: ReasonWALArchiveRequired,
		},
		{
			name: "waits for the source Instance archive location",
			objects: []client.Object{
				oeSnapshot,
				snapshotBackup(online, pgData),
				sourceInstance(true),
			},
			wantWait: `source Instance "pg-src" has no recorded WAL archive location`,
		},
		{
			name: "waits for the snapshot Backup endLSN",
			objects: []client.Object{
				oeSnapshot,
				func() *cnpgv1.Backup {
					backup := snapshotBackup(online, pgData)
					backup.Status.EndLSN = ""
					return backup
				}(),
				sourceInstance(true),
			},
			wantWait: `CloudNativePG Backup "snap" has no endLSN`,
		},
	}
	// The wait-for-location case reuses sourceInstance(true) but must drop the recorded location.
	tests[4].objects[2] = func() *corev1alpha1.Instance {
		src := sourceInstance(true)
		src.Status = corev1alpha1.InstanceStatus{}
		return src
	}()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := &corev1alpha1.Instance{
				ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace, UID: "uid-1"},
				Spec: corev1alpha1.InstanceSpec{
					DataSource: &backupv1alpha1.DataSource{
						Type: backupv1alpha1.DataSourceTypeBackup,
						Backup: &backupv1alpha1.DataSourceBackup{
							BackupRef: commonv1alpha1.ObjectRef{Name: "snap"},
						},
					},
				},
			}
			objects := append([]client.Object{testBackupStorage("s3", minioParameters, nil)}, tt.objects...)
			c, _ := storageTestContext(t, instance, objects...)

			recovery, externals, err := BuildRecoveryConfig(c, components.CNPGCustomSpec{})
			if tt.wantWait != "" {
				if !controller.IsWaitError(err) || !strings.Contains(err.Error(), tt.wantWait) {
					t.Fatalf("error = %v, want WaitError containing %q", err, tt.wantWait)
				}
				return
			}
			if tt.wantErr != "" {
				bce := controller.AsBackupConfigError(err)
				if bce == nil || (bce.Reason != tt.wantErr && !strings.Contains(bce.Message, tt.wantErr)) {
					t.Fatalf("error = %v, want BackupConfigError %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("BuildRecoveryConfig: %v", err)
			}
			if recovery.Backup == nil || recovery.Backup.Name != "snap" {
				t.Fatalf("recovery backup = %+v, want snap", recovery.Backup)
			}
			if recovery.RecoveryTarget == nil || recovery.RecoveryTarget.TargetLSN != wantTargetLSN {
				t.Fatalf("recoveryTarget = %+v, want targetLSN %q", recovery.RecoveryTarget, wantTargetLSN)
			}
			if recovery.RecoveryTarget.TargetTime != "" {
				t.Fatalf("recoveryTarget = %+v, targetTime fails on an idle source", recovery.RecoveryTarget)
			}
			if recovery.RecoveryTarget.TargetImmediate != nil {
				t.Fatalf("recoveryTarget = %+v, targetImmediate needs a Barman backupID", recovery.RecoveryTarget)
			}
			if tt.wantSource {
				if recovery.Source != recoveryExternalClusterName {
					t.Fatalf("recovery source = %q, want %q", recovery.Source, recoveryExternalClusterName)
				}
			} else if recovery.Source != "" {
				t.Fatalf("recovery source = %q, want empty", recovery.Source)
			}
			if tt.wantExternal {
				if len(externals) != 1 || externals[0].PluginConfiguration == nil {
					t.Fatalf("external clusters = %+v", externals)
				}
				if got := externals[0].PluginConfiguration.Parameters[PluginParameterObjectStore]; got != restoreSource {
					t.Fatalf("objectStore = %q, want %q", got, restoreSource)
				}
				if got := externals[0].PluginConfiguration.Parameters["serverName"]; got != "pg-src" {
					t.Fatalf("serverName = %q, want pg-src", got)
				}
			} else if len(externals) != 0 {
				t.Fatalf("external clusters = %+v, want none", externals)
			}
		})
	}
}

func TestSnapshotBackupNeedsWALArchive(t *testing.T) {
	pgData := []cnpgv1.BackupSnapshotElementStatus{{Name: "snap", Type: string(cnpgutils.PVCRolePgData)}}
	withWAL := append(pgData, cnpgv1.BackupSnapshotElementStatus{Name: "wal", Type: string(cnpgutils.PVCRolePgWal)})

	if !snapshotBackupNeedsWALArchive(&cnpgv1.Backup{Status: cnpgv1.BackupStatus{BackupSnapshotStatus: cnpgv1.BackupSnapshotStatus{Elements: pgData}}}) {
		t.Fatal("unset online status must follow CloudNativePG's online default")
	}
	if snapshotBackupNeedsWALArchive(&cnpgv1.Backup{Status: cnpgv1.BackupStatus{
		Online:               ptr.To(false),
		BackupSnapshotStatus: cnpgv1.BackupSnapshotStatus{Elements: withWAL},
	}}) {
		t.Fatal("cold backup with a WAL snapshot does not need the archive")
	}
	if !snapshotBackupNeedsWALArchive(&cnpgv1.Backup{Status: cnpgv1.BackupStatus{
		Online:               ptr.To(false),
		BackupSnapshotStatus: cnpgv1.BackupSnapshotStatus{Elements: pgData},
	}}) {
		t.Fatal("cold backup without a WAL snapshot still needs the archive")
	}
}

func TestGetSucceededSourceBackupMissing(t *testing.T) {
	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: testNamespace},
		Spec: corev1alpha1.InstanceSpec{
			DataSource: &backupv1alpha1.DataSource{
				Type:   backupv1alpha1.DataSourceTypeBackup,
				Backup: &backupv1alpha1.DataSourceBackup{BackupRef: commonv1alpha1.ObjectRef{Name: "missing"}},
			},
		},
	}
	c, _ := storageTestContext(t, instance)
	_, _, err := BuildRecoveryConfig(c, components.CNPGCustomSpec{})
	if !controller.IsWaitError(err) {
		t.Fatalf("error = %v, want WaitError", err)
	}
	if meta.IsNoMatchError(err) {
		t.Fatal(err)
	}
}
