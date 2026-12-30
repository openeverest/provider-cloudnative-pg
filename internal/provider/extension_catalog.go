package provider

import (
	"context"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

// extensionCatalogChanged passes changes of the images and of the annotations,
// which hold the SQL versions, of the provider's extensions catalog.
func (p *Provider) extensionCatalogChanged() predicate.Predicate {
	return predicate.And[client.Object](
		predicate.NewPredicateFuncs(func(obj client.Object) bool { return obj.GetName() == p.extensionCatalog }),
		predicate.Or[client.Object](predicate.GenerationChangedPredicate{}, predicate.AnnotationChangedPredicate{}),
	)
}

// instancesOfExtensionCatalog maps the extensions catalog to the Instances
// that take an extension image from it.
func (p *Provider) instancesOfExtensionCatalog(ctx context.Context, _ client.Object) []reconcile.Request {
	instances := &corev1alpha1.InstanceList{}
	if err := p.client.List(ctx, instances); err != nil {
		log.FromContext(ctx).Error(err, "Listing instances to enqueue for the extensions catalog failed")
		return nil
	}
	var requests []reconcile.Request
	for i := range instances.Items {
		in := &instances.Items[i]
		if in.Spec.ProviderRef.Name != common.ProviderName {
			continue
		}
		custom, err := engineCustomSpec(in.Spec.Components[common.ComponentEngine])
		if err != nil || !cnpg.UsesExtensionCatalog(&custom) {
			continue
		}
		requests = append(requests, reconcile.Request{
			NamespacedName: types.NamespacedName{Namespace: in.Namespace, Name: in.Name},
		})
	}
	return requests
}
