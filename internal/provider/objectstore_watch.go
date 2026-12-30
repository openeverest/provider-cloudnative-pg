package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	barmancloudv1 "github.com/cloudnative-pg/plugin-barman-cloud/api/v1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// objectStorePollInterval is how often the provider looks for an ObjectStore
// CRD that was missing when it started.
const objectStorePollInterval = 30 * time.Second

// ErrObjectStoreInstalled stops the manager once the ObjectStore CRD appears.
var ErrObjectStoreInstalled = errors.New("the ObjectStore CRD was installed; restarting to watch ObjectStores")

// WatchObjectStores adds the ObjectStore watch when the cluster serves the
// kind, and reports whether it does. A controller that watches a kind the
// cluster does not serve never starts, and the Barman Cloud plugin that brings
// this one is optional. Call it before reconciler.New, which reads the watches.
func (p *Provider) WatchObjectStores(d discovery.ServerResourcesInterface) (bool, error) {
	served, err := objectStoresServed(d)
	if err != nil {
		return false, err
	}
	if served {
		p.WatchConfigs = append(p.WatchConfigs, controller.WatchOwned(&barmancloudv1.ObjectStore{}))
	}
	return served, nil
}

func objectStoresServed(d discovery.ServerResourcesInterface) (bool, error) {
	gv := barmancloudv1.GroupVersion.String()
	list, err := d.ServerResourcesForGroupVersion(gv)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("discover %s: %w", gv, err)
	}
	for _, r := range list.APIResources {
		if r.Kind == "ObjectStore" {
			return true, nil
		}
	}
	return false, nil
}

// ObjectStoreCRDWaiter returns a runnable for a provider that started without
// the ObjectStore watch. It fails with ErrObjectStoreInstalled once the CRD
// appears, so that the provider restarts with the watch and reconciles the
// Instances that reported BarmanPluginMissing: nothing else would queue them.
func ObjectStoreCRDWaiter(d discovery.ServerResourcesInterface) manager.Runnable {
	return objectStoreCRDWaiter(d, objectStorePollInterval)
}

func objectStoreCRDWaiter(d discovery.ServerResourcesInterface, interval time.Duration) manager.Runnable {
	return manager.RunnableFunc(func(ctx context.Context) error {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				served, err := objectStoresServed(d)
				if err != nil {
					log.FromContext(ctx).Error(err, "unable to look for the ObjectStore CRD")
					continue
				}
				if served {
					return ErrObjectStoreInstalled
				}
			}
		}
	})
}
