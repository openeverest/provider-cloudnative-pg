package barman

import (
	"fmt"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	cnpgutils "github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/provider-cloudnative-pg/definition/components"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// ReasonWALArchiveRequired is published when restoring an online volume
// snapshot Backup needs the source Instance WAL archive and none is recorded.
const ReasonWALArchiveRequired = "WALArchiveRequired"

func buildVolumeSnapshotRecoveryConfig(
	c *controller.Context,
	custom components.CNPGCustomSpec,
	oeBackup *backupv1alpha1.Backup,
) (*cnpgv1.BootstrapRecovery, []cnpgv1.ExternalCluster, error) {
	cnpgBackup, err := resolveVolumeSnapshotCNPGBackup(c, oeBackup)
	if err != nil {
		return nil, nil, err
	}
	if !snapshotBackupHasPGData(cnpgBackup) {
		return nil, nil, &controller.BackupConfigError{
			Reason: "SnapshotBackupIncomplete",
			Message: fmt.Sprintf(
				"CloudNativePG Backup %q has no PGDATA VolumeSnapshot in status.backupSnapshotStatus",
				cnpgBackup.Name),
		}
	}

	recoveryTarget, err := snapshotRecoveryTarget(cnpgBackup)
	if err != nil {
		return nil, nil, err
	}

	recovery := &cnpgv1.BootstrapRecovery{
		Backup: &cnpgv1.BackupSource{
			LocalObjectReference: cnpgv1.LocalObjectReference{Name: cnpgBackup.Name},
		},
		RecoveryTarget: recoveryTarget,
	}
	applyRecoveryDatabase(recovery, custom)

	if !snapshotBackupNeedsWALArchive(cnpgBackup) {
		return recovery, nil, nil
	}

	storageName, location, serverName, err := snapshotWALArchive(c, oeBackup, cnpgBackup)
	if err != nil {
		return nil, nil, err
	}
	external, err := restoreExternalCluster(c, storageName, location, serverName)
	if err != nil {
		return nil, nil, err
	}
	recovery.Source = recoveryExternalClusterName
	return recovery, []cnpgv1.ExternalCluster{external}, nil
}

func resolveVolumeSnapshotCNPGBackup(c *controller.Context, oeBackup *backupv1alpha1.Backup) (*cnpgv1.Backup, error) {
	cnpgBackupName := oeBackup.Name
	if ref := oeBackup.Status.OperatorBackupRef; ref != nil && ref.Name != "" {
		cnpgBackupName = ref.Name
	}

	cnpgBackup := &cnpgv1.Backup{}
	if err := c.Get(cnpgBackup, cnpgBackupName); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, controller.WaitFor(fmt.Sprintf(
				"CloudNativePG Backup %q not yet present", cnpgBackupName))
		}
		return nil, fmt.Errorf("get CloudNativePG Backup %q: %w", cnpgBackupName, err)
	}
	if cnpgBackup.Status.Phase != cnpgv1.BackupPhaseCompleted {
		return nil, controller.WaitFor(fmt.Sprintf(
			"CloudNativePG Backup %q is not completed (phase=%q)",
			cnpgBackupName, cnpgBackup.Status.Phase))
	}
	if cnpgBackup.Status.EndLSN == "" {
		return nil, controller.WaitFor(fmt.Sprintf(
			"CloudNativePG Backup %q has no endLSN", cnpgBackupName))
	}
	if cnpgBackup.Spec.Method != "" && cnpgBackup.Spec.Method != cnpgv1.BackupMethodVolumeSnapshot {
		return nil, &controller.BackupConfigError{
			Reason: "BackupMethodMismatch",
			Message: fmt.Sprintf(
				"source Backup %q is a volume snapshot Backup, but CloudNativePG Backup %q uses method %q",
				oeBackup.Name, cnpgBackup.Name, cnpgBackup.Spec.Method),
		}
	}
	return cnpgBackup, nil
}

// snapshotRecoveryTarget stops recovery at the snapshot Backup end LSN.
// recoveryTarget.targetTime from status.stoppedAt fails on an idle source:
// PostgreSQL waits for a commit at or after that timestamp, and an idle
// database may never write one. CloudNativePG admission requires
// recoveryTarget.backupID for targetImmediate unless
// recovery.volumeSnapshots is set. This provider recovers through
// recovery.backup, and volume snapshot Backups have no Barman backupId,
// so the provider uses targetLSN from status.endLSN. targetLSN does not
// require backupID.
func snapshotRecoveryTarget(backup *cnpgv1.Backup) (*cnpgv1.RecoveryTarget, error) {
	if backup.Status.EndLSN == "" {
		return nil, controller.WaitFor(fmt.Sprintf(
			"CloudNativePG Backup %q has no endLSN", backup.Name))
	}
	return &cnpgv1.RecoveryTarget{
		TargetLSN: backup.Status.EndLSN,
	}, nil
}

func snapshotBackupNeedsWALArchive(backup *cnpgv1.Backup) bool {
	if backup.Status.Online == nil || backup.Status.GetOnline() {
		return true
	}
	return !snapshotBackupHasWAL(backup)
}

func snapshotBackupHasPGData(backup *cnpgv1.Backup) bool {
	for _, element := range backup.Status.BackupSnapshotStatus.Elements {
		if element.Type == string(cnpgutils.PVCRolePgData) && element.Name != "" {
			return true
		}
	}
	return false
}

func snapshotBackupHasWAL(backup *cnpgv1.Backup) bool {
	for _, element := range backup.Status.BackupSnapshotStatus.Elements {
		if element.Type == string(cnpgutils.PVCRolePgWal) && element.Name != "" {
			return true
		}
	}
	return false
}

func snapshotWALArchive(
	c *controller.Context,
	oeBackup *backupv1alpha1.Backup,
	cnpgBackup *cnpgv1.Backup,
) (storageName, location, serverName string, err error) {
	serverName = cnpgBackup.Status.ServerName
	if serverName == "" {
		serverName = cnpgBackup.Spec.Cluster.Name
	}
	if serverName == "" {
		return "", "", "", fmt.Errorf(
			"CloudNativePG Backup %q has no server name (status.serverName / spec.cluster.name)",
			cnpgBackup.Name)
	}

	instanceName := serverName
	if ref := oeBackup.Spec.Origin.InstanceRef; ref != nil && ref.Name != "" {
		instanceName = ref.Name
	}

	src := &corev1alpha1.Instance{}
	if err := c.Get(src, instanceName); err != nil {
		if apierrors.IsNotFound(err) {
			return "", "", "", controller.WaitFor(fmt.Sprintf(
				"source Instance %q not yet present", instanceName))
		}
		return "", "", "", fmt.Errorf("get source Instance %q: %w", instanceName, err)
	}

	storageName, location = recordedWALArchive(src)
	if location != "" {
		return storageName, location, serverName, nil
	}
	if src.Spec.Backup == nil || !src.Spec.Backup.Enabled || len(src.Spec.Backup.Storages) == 0 {
		return "", "", "", &controller.BackupConfigError{
			Reason: ReasonWALArchiveRequired,
			Message: fmt.Sprintf(
				"restoring online volume snapshot Backup %q requires the source Instance %q to archive WAL to a BackupStorage",
				oeBackup.Name, instanceName),
		}
	}
	return "", "", "", controller.WaitFor(fmt.Sprintf(
		"source Instance %q has no recorded WAL archive location", instanceName))
}

func recordedWALArchive(instance *corev1alpha1.Instance) (storageName, location string) {
	if instance.Status.Backup == nil {
		return "", ""
	}
	for _, storage := range instance.Status.Backup.Storages {
		if storage.Location != "" {
			return storage.Name, storage.Location
		}
	}
	return "", ""
}
