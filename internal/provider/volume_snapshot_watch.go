package provider

import (
	"context"
	"fmt"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

// SetupVolumeSnapshotClassWatch watches CSI VolumeSnapshotClass objects when
// the cluster serves that CRD. Creating a missing class then requeues the
// Instances that named it. The watch is skipped when the CRDs are absent so
// the provider can still start for Barman-only backups.
func (p *Provider) SetupVolumeSnapshotClassWatch() error {
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("get kubeconfig for VolumeSnapshotClass watch: %w", err)
	}
	scheme := runtime.NewScheme()
	if err := corev1alpha1.AddToScheme(scheme); err != nil {
		return err
	}
	if err := cnpg.AddVolumeSnapshotToScheme(scheme); err != nil {
		return err
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create VolumeSnapshotClass watch client: %w", err)
	}
	return p.WatchVolumeSnapshotClassesIfAvailable(c.RESTMapper(), c)
}

// WatchVolumeSnapshotClassesIfAvailable registers the VolumeSnapshotClass
// watch when mapper serves that type.
func (p *Provider) WatchVolumeSnapshotClassesIfAvailable(mapper meta.RESTMapper, reader client.Reader) error {
	available, err := cnpg.VolumeSnapshotClassCRDAvailable(mapper)
	if err != nil {
		return fmt.Errorf("discover VolumeSnapshotClass: %w", err)
	}
	if !available {
		return nil
	}
	p.WatchConfigs = append(p.WatchConfigs, controller.WatchExternal(
		cnpg.VolumeSnapshotClassObject(),
		handler.EnqueueRequestsFromMapFunc(instancesForVolumeSnapshotClass(reader)),
	))
	return nil
}

func instancesForVolumeSnapshotClass(reader client.Reader) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		return listInstancesForVolumeSnapshotClass(ctx, reader, obj.GetName())
	}
}

func listInstancesForVolumeSnapshotClass(ctx context.Context, reader client.Reader, className string) []reconcile.Request {
	var instances corev1alpha1.InstanceList
	if err := reader.List(ctx, &instances); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range instances.Items {
		in := &instances.Items[i]
		if in.Spec.ProviderRef.Name != common.ProviderName {
			continue
		}
		backup := in.Spec.Backup
		if backup == nil || !backup.Enabled || backup.VolumeSnapshot == nil {
			continue
		}
		if backup.VolumeSnapshot.ClassName != className {
			continue
		}
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(in)})
	}
	return reqs
}
