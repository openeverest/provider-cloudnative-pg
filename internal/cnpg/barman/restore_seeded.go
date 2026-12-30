package barman

import (
	"fmt"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	barmancloudv1 "github.com/cloudnative-pg/plugin-barman-cloud/api/v1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/provider-cloudnative-pg/definition/components"
)

func SyncRecoveryConfig(
	c *controller.Context,
	custom components.CNPGCustomSpec,
	state controller.DataSourceState,
) (*cnpgv1.BootstrapRecovery, []cnpgv1.ExternalCluster, error) {
	if state == controller.DataSourceStateSucceeded {
		recovery, externals, err := seededRecoveryConfig(c, custom)
		if err != nil || recovery != nil {
			return recovery, externals, err
		}
	}
	return BuildRecoveryConfig(c, custom)
}

func seededRecoveryConfig(
	c *controller.Context,
	custom components.CNPGCustomSpec,
) (*cnpgv1.BootstrapRecovery, []cnpgv1.ExternalCluster, error) {
	live := &cnpgv1.Cluster{}
	if err := c.Get(live, c.Name()); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("get CloudNativePG Cluster %q: %w", c.Name(), err)
	}
	if live.Status.CurrentPrimary == "" || live.Spec.Bootstrap == nil || live.Spec.Bootstrap.Recovery == nil {
		return nil, nil, nil
	}

	kept := live.Spec.Bootstrap.Recovery
	recovery := &cnpgv1.BootstrapRecovery{
		Backup:         kept.Backup,
		Source:         kept.Source,
		RecoveryTarget: kept.RecoveryTarget,
	}
	// These come from the Instance itself, which extensions also read them from.
	applyRecoveryDatabase(recovery, custom)

	if recovery.Source == "" {
		return recovery, nil, nil
	}

	// CloudNativePG admission requires the external cluster recovery.source names.
	external, found := live.ExternalCluster(recovery.Source)
	if !found || external.PluginConfiguration == nil {
		return nil, nil, nil
	}
	// The Barman plugin holds the Cluster's reconciliation while a referenced
	// ObjectStore is missing. Releases before v0.4.0 referenced the shared
	// ObjectStore of the storage, which rebuilding replaces.
	name := ObjectStoreName(c.Name(), RestoreSourceRole)
	if external.PluginConfiguration.Parameters[PluginParameterObjectStore] != name {
		return nil, nil, nil
	}
	store := &barmancloudv1.ObjectStore{}
	if err := c.Get(store, name); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, nil
		}
		if bce := ObjectStoreCRDMissing(err); bce != nil {
			return nil, nil, bce
		}
		return nil, nil, fmt.Errorf("get ObjectStore %q: %w", name, err)
	}
	if err := dropMissingRestoreSourceCA(c, store); err != nil {
		return nil, nil, err
	}

	return recovery, []cnpgv1.ExternalCluster{{
		Name: external.Name,
		PluginConfiguration: &cnpgv1.PluginConfiguration{
			Name:       external.PluginConfiguration.Name,
			Parameters: external.PluginConfiguration.Parameters,
		},
	}}, nil
}

func dropMissingRestoreSourceCA(c *controller.Context, store *barmancloudv1.ObjectStore) error {
	ca := store.Spec.Configuration.EndpointCA
	if ca == nil {
		return nil
	}
	secret := &corev1.Secret{}
	err := c.Get(secret, ca.Name)
	switch {
	case err == nil:
		if _, ok := secret.Data[ca.Key]; ok {
			return nil
		}
	case !apierrors.IsNotFound(err):
		return fmt.Errorf("get CA Secret %q of ObjectStore %q: %w", ca.Name, store.Name, err)
	}
	base := store.DeepCopy()
	store.Spec.Configuration.EndpointCA = nil
	if err := c.Client().Patch(c.Context(), store, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("remove endpointCA from ObjectStore %q: %w", store.Name, err)
	}
	return nil
}
