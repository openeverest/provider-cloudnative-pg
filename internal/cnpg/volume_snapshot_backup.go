package cnpg

import (
	"fmt"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ReasonVolumeSnapshotCRDMissing is published on BackupConfigured when the
// CSI VolumeSnapshot CRDs are absent, so a missing CRD is not reported as a
// rejected VolumeSnapshotClass name.
const ReasonVolumeSnapshotCRDMissing = "VolumeSnapshotCRDMissing"

// ApplyVolumeSnapshotBackup sets Cluster.spec.backup.volumeSnapshot so CNPG
// can run Backup/ScheduledBackup resources with method volumeSnapshot.
//
// CNPG's backup controller refuses those backups when
// cluster.Spec.Backup.VolumeSnapshot is nil (see flagMissingPrerequisite
// ClusterHasNoVolumeSnapshotSection). An empty VolumeSnapshotConfiguration
// is enough: ClassName empty leaves VolumeSnapshotClassName unset on each
// VolumeSnapshot, and the CSI snapshotter uses the driver's default class.
//
// Hold rule: when BackupVolumeSnapshot reports !Apply, keep the live
// Cluster's className (or leave volumeSnapshot unset if the Cluster has
// none) instead of rendering the rejected configuration. Missing CSI
// snapshot CRDs use the same hold: they must not return before the Cluster
// is applied, or replicas and resources never reach the engine. Only
// className is held: a Get of the live Cluster includes CRD defaults, and
// applying those would take ownership of them so a later empty stanza
// drops them as null.
func ApplyVolumeSnapshotBackup(c *controller.Context, pg *cnpgv1.Cluster) error {
	backup := c.Instance().Spec.Backup
	if backup == nil || !backup.Enabled {
		return nil
	}

	resolved, err := c.BackupVolumeSnapshot()
	if err != nil {
		return err
	}
	if resolved != nil && resolved.Apply() {
		if err := EnsureVolumeSnapshotAPI(c); err != nil {
			if !recordVolumeSnapshotCRDMissing(resolved, err) {
				return err
			}
		} else if className := resolved.Entry.ClassName; className != "" {
			if err := ValidateVolumeSnapshotClass(c, className); err != nil {
				switch {
				case apierrors.IsNotFound(err):
					c.RejectVolumeSnapshot(fmt.Errorf("VolumeSnapshotClass %q not found", className))
				case meta.IsNoMatchError(err):
					recordVolumeSnapshotCRDMissing(resolved, err)
				default:
					return fmt.Errorf("get VolumeSnapshotClass %q: %w", className, err)
				}
			}
		}
	}
	if resolved != nil && !resolved.Apply() {
		return holdVolumeSnapshotBackup(c, pg)
	}
	if resolved != nil && resolved.Apply() {
		pg.Spec.Backup = &cnpgv1.BackupConfiguration{
			VolumeSnapshot: VolumeSnapshotConfiguration(resolved.Entry.ClassName),
		}
		return nil
	}

	// Instance sets no volumeSnapshot. Still enable an empty stanza when the
	// class takes volume snapshots, so an on-demand Backup with
	// spec.volumeSnapshot can run without Instance.spec.backup.volumeSnapshot
	// (OpenEverest backup target rules).
	class, err := c.BackupClassForInstance()
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if class != nil && class.Spec.SupportsVolumeSnapshot() {
		pg.Spec.Backup = &cnpgv1.BackupConfiguration{
			VolumeSnapshot: VolumeSnapshotConfiguration(""),
		}
	}
	return nil
}

// VolumeSnapshotConfiguration is the CNPG Cluster stanza for volume snapshot
// backups. Online and OnlineConfiguration are left unset so CloudNativePG's
// defaults apply (online/hot, waitForArchive true, immediateCheckpoint false).
// SnapshotOwnerReference is left empty so the API server applies CNPG's CRD
// default of "none": Retain must keep VolumeSnapshot objects after the Backup
// CR is deleted. Delete cleanup removes those objects itself.
func VolumeSnapshotConfiguration(className string) *cnpgv1.VolumeSnapshotConfiguration {
	return &cnpgv1.VolumeSnapshotConfiguration{
		ClassName: className,
	}
}

// EnsureVolumeSnapshotAPI reports missing CSI snapshot CRDs. An empty
// className still needs the CRDs: CNPG uses each driver's default class, and
// a Get of a named class is not made in that case.
func EnsureVolumeSnapshotAPI(c *controller.Context) error {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(volumeSnapshotClassListGVK)
	if err := c.Client().List(c.Context(), list, client.Limit(1)); err != nil {
		if bce := VolumeSnapshotCRDMissing(err); bce != nil {
			return bce
		}
		return fmt.Errorf("list VolumeSnapshotClasses: %w", err)
	}
	return nil
}

// ValidateVolumeSnapshotClass checks that a cluster-scoped VolumeSnapshotClass
// exists. Missing classes are a permanent CSI misconfiguration that CNPG would
// otherwise retry until backup.cnpg.io/volumeSnapshotDeadline. The Get error
// is returned as-is so the caller can reject only NotFound and retry or report
// missing CRDs for every other failure.
func ValidateVolumeSnapshotClass(c *controller.Context, name string) error {
	snapClass := &unstructured.Unstructured{}
	snapClass.SetGroupVersionKind(volumeSnapshotClassGVK)
	// VolumeSnapshotClass is cluster-scoped; Context.Get always namespaces.
	return c.Client().Get(c.Context(), client.ObjectKey{Name: name}, snapClass)
}

// VolumeSnapshotClassCRDAvailable reports whether the cluster serves
// VolumeSnapshotClass. The provider watches that type only when it does, so
// a cluster without the CSI snapshot CRDs can still start. A RESTMapper
// error that is not a missing kind is returned so start can fail.
func VolumeSnapshotClassCRDAvailable(mapper meta.RESTMapper) (bool, error) {
	_, err := mapper.RESTMapping(volumeSnapshotClassGVK.GroupKind(), volumeSnapshotClassGVK.Version)
	if err == nil {
		return true, nil
	}
	if meta.IsNoMatchError(err) {
		return false, nil
	}
	return false, err
}

// VolumeSnapshotCRDMissing maps a VolumeSnapshotClass Get that failed because
// the CSI snapshot CRDs are not installed to a BackupConfigError.
func VolumeSnapshotCRDMissing(err error) *controller.BackupConfigError {
	if !meta.IsNoMatchError(err) {
		return nil
	}
	return &controller.BackupConfigError{
		Reason: ReasonVolumeSnapshotCRDMissing,
		Message: "CSI VolumeSnapshot CRDs are not installed. Install the snapshot " +
			"CRDs and snapshot-controller before CloudNativePG starts.",
	}
}

// DeleteBackupVolumeSnapshots deletes the VolumeSnapshots CloudNativePG
// labelled for backupName and reports whether none remain. SnapshotOwnerReference
// is none, so deleting the CNPG Backup does not remove them.
//
// A NoMatch List means the CSI VolumeSnapshot CRDs are not installed, so
// there is nothing to delete.
func DeleteBackupVolumeSnapshots(c *controller.Context, backupName string) (bool, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(volumeSnapshotListGVK)
	if err := c.List(list, client.MatchingLabels{VolumeSnapshotBackupNameLabel: backupName}); err != nil {
		if meta.IsNoMatchError(err) {
			return true, nil
		}
		return false, fmt.Errorf("list VolumeSnapshots for backup %q: %w", backupName, err)
	}
	remaining := false
	for i := range list.Items {
		snap := &list.Items[i]
		snap.SetGroupVersionKind(volumeSnapshotGVK)
		if snap.GetDeletionTimestamp().IsZero() {
			if err := c.Delete(snap); err != nil {
				return false, fmt.Errorf("delete VolumeSnapshot %q: %w", snap.GetName(), err)
			}
		}
		remaining = true
	}
	return !remaining, nil
}

// recordVolumeSnapshotCRDMissing marks resolved so the hold rule applies and
// BackupConfigured reports VolumeSnapshotCRDMissing. Sync can still apply
// the rest of the Cluster. It is true when err is a missing-CRD NoMatch.
func recordVolumeSnapshotCRDMissing(resolved *controller.ResolvedVolumeSnapshot, err error) bool {
	if resolved == nil {
		return false
	}
	bce := controller.AsBackupConfigError(err)
	if bce == nil || bce.Reason != ReasonVolumeSnapshotCRDMissing {
		bce = VolumeSnapshotCRDMissing(err)
	}
	if bce == nil {
		return false
	}
	resolved.Reason, resolved.Message = bce.Reason, bce.Message
	return true
}

func holdVolumeSnapshotBackup(c *controller.Context, pg *cnpgv1.Cluster) error {
	live := &cnpgv1.Cluster{}
	if err := c.Get(live, c.Name()); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get CloudNativePG cluster for volume snapshot hold: %w", err)
	}
	if live.Spec.Backup == nil || live.Spec.Backup.VolumeSnapshot == nil {
		return nil
	}
	// Rebuild from className only. DeepCopy of the live stanza includes CRD
	// defaults (online, onlineConfiguration, snapshotOwnerReference); applying
	// those takes ownership, and a later empty stanza then stores
	// volumeSnapshot as null, which the Cluster CRD rejects.
	pg.Spec.Backup = &cnpgv1.BackupConfiguration{
		VolumeSnapshot: VolumeSnapshotConfiguration(live.Spec.Backup.VolumeSnapshot.ClassName),
	}
	return nil
}
