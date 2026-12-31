package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/reconciler/persistentvolumeclaim"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/specs"
	"github.com/cloudnative-pg/cloudnative-pg/pkg/utils"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

// Data retention
//
// CloudNativePG owns its PVCs, so they are garbage-collected with the Cluster.
// To retain them, Cleanup stops the operator from reconciling the Cluster,
// removes the Cluster's ownership of the PVCs and only then deletes it. A new
// Cluster with the same name adopts ownerless PVCs on its first reconcile
// instead of running initdb.
//
// With Retain the Cluster has no owner reference to the Instance: a foreground
// deletion of the Instance would otherwise delete the Cluster, and the PVCs
// with it, before Cleanup released them. The provider applies it with
// controller.WithoutOwner, which marks it with controller.InstanceUIDAnnotation
// instead, so that Apply keeps writing it.

// retainsStorage reports whether the engine's storageReclaimPolicy is Retain.
// The default is Delete.
func retainsStorage(c *controller.Context) bool {
	// Decoded alone: an error in another parameter must not turn Retain into
	// Delete.
	var params struct {
		StorageReclaimPolicy string `json:"storageReclaimPolicy"`
	}
	raw := c.Instance().Spec.Components[common.ComponentEngine].Parameters
	if raw == nil || json.Unmarshal(raw.Raw, &params) != nil {
		return false
	}
	return strings.EqualFold(params.StorageReclaimPolicy, common.StorageReclaimPolicyRetain)
}

// getCluster returns the Instance's Cluster, or nil if there is none.
func getCluster(c *controller.Context) (*cnpgv1.Cluster, error) {
	live := &cnpgv1.Cluster{}
	if err := c.Get(live, c.Name()); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get CloudNativePG Cluster %q: %w", c.Name(), err)
	}
	return live, nil
}

// managesCluster reports whether Context.Apply manages live for the Instance:
// the Instance controls it, or it has no controller and is marked for the
// Instance. A Cluster that only shares the Instance's name is not its own.
func managesCluster(c *controller.Context, live *cnpgv1.Cluster) bool {
	if metav1.IsControlledBy(live, c.Instance()) {
		return true
	}
	uid := c.Instance().UID
	return uid != "" && metav1.GetControllerOf(live) == nil &&
		live.Annotations[controller.InstanceUIDAnnotation] == string(uid)
}

// releaseCluster removes the Instance's ownership of its Cluster once the
// volumes are to be retained. It marks the Cluster with
// controller.InstanceUIDAnnotation in the same patch, as Apply with
// controller.WithoutOwner does, so that applyCluster keeps writing it.
func releaseCluster(c *controller.Context) error {
	if !retainsStorage(c) {
		return nil
	}
	live, err := getCluster(c)
	if err != nil || live == nil {
		return err
	}
	owned := func(ref metav1.OwnerReference) bool { return ref.UID == c.Instance().UID }
	if !slices.ContainsFunc(live.OwnerReferences, owned) {
		return nil
	}
	base := live.DeepCopy()
	live.OwnerReferences = slices.DeleteFunc(slices.Clone(live.OwnerReferences), owned)
	if live.Annotations == nil {
		live.Annotations = map[string]string{}
	}
	live.Annotations[controller.InstanceUIDAnnotation] = string(c.Instance().UID)
	patch := client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})
	if err := c.Client().Patch(c.Context(), live, patch); err != nil {
		return fmt.Errorf("release %T %s: %w", live, live.GetName(), err)
	}
	return nil
}

// applyCluster applies the Cluster, without an owner if its volumes are to be
// retained. A missing Cluster is only created if CloudNativePG can safely use
// the volumes left under its name.
func applyCluster(c *controller.Context, pg *cnpgv1.Cluster) error {
	live, err := getCluster(c)
	if err != nil {
		return err
	}
	if live == nil {
		if err := checkRetainedVolumes(c, pg); err != nil {
			return err
		}
	}
	if !retainsStorage(c) {
		return c.Apply(pg)
	}
	return c.Apply(pg, controller.WithoutOwner())
}

// removeOwner removes the matching owner references from obj.
func removeOwner(c *controller.Context, obj client.Object, match func(metav1.OwnerReference) bool) error {
	if !slices.ContainsFunc(obj.GetOwnerReferences(), match) {
		return nil
	}
	base := obj.DeepCopyObject().(client.Object)
	obj.SetOwnerReferences(slices.DeleteFunc(slices.Clone(obj.GetOwnerReferences()), match))
	patch := client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})
	if err := c.Client().Patch(c.Context(), obj, patch); err != nil {
		return fmt.Errorf("release %T %s: %w", obj, obj.GetName(), err)
	}
	return nil
}

func isClusterReference(ref metav1.OwnerReference, name string) bool {
	return ref.APIVersion == cnpgv1.SchemeGroupVersion.String() && ref.Kind == cnpgv1.ClusterKind && ref.Name == name
}

func clusterPVCs(c *controller.Context) ([]corev1.PersistentVolumeClaim, error) {
	pvcs := &corev1.PersistentVolumeClaimList{}
	if err := c.List(pvcs, client.MatchingLabels{utils.ClusterLabelName: c.Name()}); err != nil {
		return nil, fmt.Errorf("list the volumes of Cluster %q: %w", c.Name(), err)
	}
	return pvcs.Items, nil
}

// checkRetainedVolumes refuses to create a Cluster over volumes CloudNativePG
// would not adopt as they are: it could bootstrap an empty database next to
// them, or start PostgreSQL on incomplete data.
func checkRetainedVolumes(c *controller.Context, pg *cnpgv1.Cluster) error {
	pvcs, err := clusterPVCs(c)
	if err != nil || len(pvcs) == 0 {
		return err
	}

	refuse := func(format string, args ...any) error {
		return fmt.Errorf("cannot create the instance over the volumes retained under the name %q: "+
			format+" (see \"Data retention\" in the provider README)", append([]any{c.Name()}, args...)...)
	}

	major := cnpg.PostgresMajor(c.Instance().Spec.Components[common.ComponentEngine].Version, c.Instance().Spec.Version)
	instances := map[int][]string{}
	for _, pvc := range pvcs {
		ofCluster := slices.ContainsFunc(pvc.OwnerReferences, func(ref metav1.OwnerReference) bool {
			return isClusterReference(ref, c.Name())
		})
		if pvc.DeletionTimestamp != nil || ofCluster {
			return controller.WaitFor(fmt.Sprintf("volume %s of the previous Cluster to be released or deleted", pvc.Name))
		}
		if len(pvc.OwnerReferences) > 0 {
			return refuse("volume %s belongs to another object", pvc.Name)
		}
		serial, err := specs.GetNodeSerial(pvc.ObjectMeta)
		if err != nil {
			return refuse("volume %s has no %s annotation", pvc.Name, utils.ClusterSerialAnnotationName)
		}
		if pvc.Status.Phase != corev1.ClaimBound && pvc.Status.Phase != corev1.ClaimPending {
			return refuse("volume %s is %s", pvc.Name, pvc.Status.Phase)
		}
		// CloudNativePG marks every adopted volume ready, finished or not.
		if pvc.Annotations[utils.PVCStatusAnnotationName] != persistentvolumeclaim.StatusReady {
			return refuse("volume %s was never fully initialized, delete it", pvc.Name)
		}
		if old := pvc.Annotations[common.AnnotationPostgresMajor]; old != "" && major != "" && old != major {
			return refuse("volume %s holds PostgreSQL %s data, not %s", pvc.Name, old, major)
		}
		instances[serial] = append(instances[serial], pvc.Name)
	}

	for serial, names := range instances {
		expected := persistentvolumeclaim.GetExpectedInstancePVCNamesFromCluster(pg, specs.GetInstanceName(c.Name(), serial))
		slices.Sort(expected)
		slices.Sort(names)
		if !slices.Equal(expected, names) {
			return refuse("the volumes %v don't match the storage layout of the spec, which needs %v", names, expected)
		}
	}

	// Adopted data replaces the bootstrap, so the requested data would be
	// silently missing.
	b := pg.Spec.Bootstrap
	if c.Instance().Spec.DataSource != nil || b != nil &&
		(b.Recovery != nil || b.PgBaseBackup != nil || b.InitDB != nil && b.InitDB.Import != nil) {
		return refuse("remove the data source, restore or import from the spec to use them, or delete them")
	}
	return nil
}

// retainVolumes releases the PVCs from the Cluster about to be deleted, live
// being nil if it is already gone.
func retainVolumes(c *controller.Context, live *cnpgv1.Cluster) error {
	if live != nil && !utils.IsReconciliationDisabled(&live.ObjectMeta) {
		base := live.DeepCopy()
		if live.Annotations == nil {
			live.Annotations = map[string]string{}
		}
		live.Annotations[utils.ReconciliationLoopAnnotationName] = "disabled"
		if err := c.Client().Patch(c.Context(), live, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("pause CloudNativePG reconciliation: %w", err)
		}
	}

	pvcs, err := clusterPVCs(c)
	if err != nil {
		return err
	}
	ofCluster := func(ref metav1.OwnerReference) bool { return isClusterReference(ref, c.Name()) }
	for i := range pvcs {
		pvc := &pvcs[i]
		if pvc.DeletionTimestamp != nil || !slices.ContainsFunc(pvc.OwnerReferences, ofCluster) {
			continue
		}
		if live != nil && live.Status.PGDataImageInfo != nil {
			base := pvc.DeepCopy()
			if pvc.Annotations == nil {
				pvc.Annotations = map[string]string{}
			}
			pvc.Annotations[common.AnnotationPostgresMajor] = strconv.Itoa(live.Status.PGDataImageInfo.MajorVersion)
			if err := c.Client().Patch(c.Context(), pvc, client.MergeFrom(base)); err != nil {
				return fmt.Errorf("record the PostgreSQL version of volume %s: %w", pvc.Name, err)
			}
		}
		if err := removeOwner(c, pvc, ofCluster); err != nil {
			return err
		}
		log.FromContext(c.Context()).Info("Retained volume", "pvc", pvc.Name)
	}
	return nil
}

// deleteCluster releases the volumes if they are to be retained, then deletes
// the Cluster and waits until it and its pods are gone. A Cluster owned by the
// Instance is otherwise left to the garbage collector, and one it does not
// manage, which Sync refused to take over, is left alone.
func deleteCluster(c *controller.Context) error {
	live, err := getCluster(c)
	if err != nil {
		return err
	}
	if live != nil && !managesCluster(c, live) {
		return nil
	}

	if retainsStorage(c) {
		if err := retainVolumes(c, live); err != nil {
			return err
		}
	} else if live != nil && metav1.IsControlledBy(live, c.Instance()) {
		return nil
	}

	// A Cluster still unowned after a switch from Retain is deleted here too.
	if live == nil {
		return nil
	}
	if live.DeletionTimestamp == nil {
		if err := c.Client().Delete(c.Context(), live,
			client.PropagationPolicy(metav1.DeletePropagationForeground),
			client.Preconditions{UID: &live.UID},
		); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete CloudNativePG Cluster %q: %w", c.Name(), err)
		}
	}
	return controller.WaitFor("the CloudNativePG Cluster to be deleted")
}

// instanceOfCluster maps a Cluster to the Instance of the same name.
func instanceOfCluster(_ context.Context, obj client.Object) []reconcile.Request {
	return []reconcile.Request{{
		NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()},
	}}
}
