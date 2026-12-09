package cnpg

import (
	"fmt"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// volumeSnapshotClassGVK is the cluster-scoped CSI VolumeSnapshotClass CRD.
var volumeSnapshotClassGVK = schema.GroupVersionKind{
	Group:   volumeSnapshotAPIGroup,
	Version: "v1",
	Kind:    "VolumeSnapshotClass",
}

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
// Cluster's volumeSnapshot stanza (or leave it unset if the Cluster has
// none) instead of rendering the rejected configuration.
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
		if className := resolved.Entry.ClassName; className != "" {
			if err := ValidateVolumeSnapshotClass(c, className); err != nil {
				c.RejectVolumeSnapshot(err)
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
// backups. SnapshotOwnerReference is left empty so the API server applies
// CNPG's CRD default of "none": VolumeSnapshot objects persist after the
// Backup CR is deleted (Cleanup of snapshot data is a later phase).
func VolumeSnapshotConfiguration(className string) *cnpgv1.VolumeSnapshotConfiguration {
	return &cnpgv1.VolumeSnapshotConfiguration{
		ClassName: className,
	}
}

// ValidateVolumeSnapshotClass checks that a cluster-scoped VolumeSnapshotClass
// exists. Missing classes are a permanent CSI misconfiguration that CNPG would
// otherwise retry until backup.cnpg.io/volumeSnapshotDeadline.
func ValidateVolumeSnapshotClass(c *controller.Context, name string) error {
	snapClass := &unstructured.Unstructured{}
	snapClass.SetGroupVersionKind(volumeSnapshotClassGVK)
	// VolumeSnapshotClass is cluster-scoped; Context.Get always namespaces.
	if err := c.Client().Get(c.Context(), client.ObjectKey{Name: name}, snapClass); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("VolumeSnapshotClass %q not found", name)
		}
		return err
	}
	return nil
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
	pg.Spec.Backup = &cnpgv1.BackupConfiguration{
		VolumeSnapshot: live.Spec.Backup.VolumeSnapshot.DeepCopy(),
	}
	return nil
}
