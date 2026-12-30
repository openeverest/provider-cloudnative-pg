package provider

import (
	"fmt"
	"os"

	cmv1 "github.com/cert-manager/cert-manager/pkg/apis/certmanager/v1"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	barmancloudv1 "github.com/cloudnative-pg/plugin-barman-cloud/api/v1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-cloudnative-pg/definition/backupclasses"
	"github.com/openeverest/provider-cloudnative-pg/definition/components"
	"github.com/openeverest/provider-cloudnative-pg/internal/cnpg"
	barman "github.com/openeverest/provider-cloudnative-pg/internal/cnpg/barman"
	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

// Compile-time check that Provider implements the required interface.
var (
	_ controller.ProviderInterface = (*Provider)(nil)
	_ controller.BackupImporter    = (*Provider)(nil)
)

// Provider implements controller.ProviderInterface for the provider-cloudnative-pg provider.
type Provider struct {
	controller.BaseProvider

	// extensionCatalog is the ClusterImageCatalog with the extension images.
	extensionCatalog string
	// client reads BackupStorage credentials during BackupImport discovery.
	client client.Client
}

// SetClient injects the Kubernetes client used by backup discovery.
func (p *Provider) SetClient(c client.Client) {
	p.client = c
}

// New creates a new Provider instance.
func New() *Provider {
	extensionCatalog := os.Getenv("EXTENSION_CATALOG")
	if extensionCatalog == "" {
		extensionCatalog = common.DefaultExtensionCatalog
	}
	p := &Provider{
		extensionCatalog: extensionCatalog,
		BaseProvider: controller.BaseProvider{
			ProviderName: common.ProviderName,
			WatchConfigs: []controller.WatchConfig{
				// The Cluster may have no owner reference, see retention.go.
				controller.WatchExternal(&cnpgv1.Cluster{},
					handler.EnqueueRequestsFromMapFunc(instanceOfCluster)),
				controller.WatchOwned(&cnpgv1.Database{}),
				controller.WatchOwned(&cnpgv1.Pooler{}),
				controller.WatchExternal(&appsv1.Deployment{},
					handler.EnqueueRequestsFromMapFunc(instanceOfPoolerDeployment)),
				// Connection details publish the LoadBalancer address or NodePort
				// once the managed exposure Service is assigned.
				controller.WatchExternal(&corev1.Service{},
					handler.EnqueueRequestsFromMapFunc(instanceOfManagedService)),
				controller.WatchOwned(&barmancloudv1.ObjectStore{}),
				controller.WatchOwned(&cnpgv1.ScheduledBackup{}),
			},
			SchemeFuncs: []func(*runtime.Scheme) error{
				cnpgv1.SchemeBuilder.AddToScheme,
				addBarmanCloudScheme,
				batchv1.AddToScheme,
				appsv1.AddToScheme,
				cmv1.AddToScheme,
				cnpg.AddVolumeSnapshotToScheme,
			},
		},
	}
	p.SetShippedBackupClasses(backupclasses.Shipped())
	return p
}

func addBarmanCloudScheme(scheme *runtime.Scheme) error {
	barmancloudv1.AddKnownTypes(scheme)
	return nil
}

// Sync ensures all required resources exist and are configured correctly.
func (p *Provider) Sync(c *controller.Context) error {
	l := log.FromContext(c.Context())
	l.Info("Syncing instance", "name", c.Name())
	// First, so that nothing failing below leaves retained volumes exposed to
	// a foreground deletion.
	if err := releaseCluster(c); err != nil {
		return err
	}
	dataSource, err := c.ReconcileDataSource()
	if err != nil {
		return fmt.Errorf("reconcile data source: %w", err)
	}

	engine := c.Instance().Spec.Components[common.ComponentEngine]

	var custom components.CNPGCustomSpec
	if c.TryDecodeComponentParameters(engine, &custom) {
		if err := c.DecodeComponentParameters(engine, &custom); err != nil {
			return fmt.Errorf("failed to decode component custom spec: %w", err)
		}
	}
	if err := cnpg.ApplyConfiguration(&custom); err != nil {
		return err
	}
	if err := cnpg.DefaultPgStatStatements(c, &custom); err != nil {
		return err
	}
	// Before the bootstrap is built: initdb, or the recovery from a data
	// source, which takes the owner's Secret from initdb.
	if err := applyUserSecret(c, &custom); err != nil {
		return err
	}
	tls, err := cnpg.TLS(c.Instance())
	if err != nil {
		return err
	}

	pg := &cnpgv1.Cluster{
		ObjectMeta: c.ObjectMeta(c.Name()),
		Spec:       buildClusterSpec(engine, custom),
	}

	if custom.PostgresConfiguration != nil {
		pg.Spec.PostgresConfiguration = *custom.PostgresConfiguration
	}
	if err := cnpg.ApplyPgHBA(pg, &custom); err != nil {
		return err
	}
	cnpg.ApplyTLS(pg, tls, c.Name())
	cnpg.ApplyReplicationSlots(pg, &custom, engine.Version, c.Instance().Spec.Version)

	if custom.Managed != nil {
		pg.Spec.Managed = custom.Managed
	}
	applyService(pg, engine.Service)

	if custom.Affinity != nil {
		pg.Spec.Affinity = *custom.Affinity
	}
	applyScheduling(pg, engine.SchedulingPolicy)

	pg.Spec.Bootstrap = buildBootstrap(custom)
	if len(custom.ExternalClusters) > 0 {
		pg.Spec.ExternalClusters = custom.ExternalClusters
	}

	var providerSpec *corev1alpha1.ProviderSpec
	if engine.Image == "" {
		providerSpec, err = c.ProviderSpec()
		if err != nil {
			return err
		}
	}
	pg.Spec.ImageName = resolveEngineImage(engine, providerSpec)

	if pg.Spec.ImagePullPolicy == "" {
		pg.Spec.ImagePullPolicy = corev1.PullIfNotPresent
	}

	if custom.Monitoring != nil {
		pg.Spec.Monitoring = custom.Monitoring
	}

	// CNPG has no pod template; inheritedMetadata reaches the instance pods
	// (not the bootstrap job pods), so the runtime counts them in status.components.
	pg.Spec.InheritedMetadata = &cnpgv1.EmbeddedObjectMetadata{
		Labels: c.PodLabels(common.ComponentEngine),
	}

	extensionImages, err := cnpg.ResolveExtensionImages(c, p.extensionCatalog, &custom, engine.Version, c.Instance().Spec.Version)
	if err != nil {
		return err
	}
	cnpg.ApplyExtensions(pg, &custom, extensionImages)
	cnpg.ApplyOutputPlugins(pg, &custom, engine.Version, c.Instance().Spec.Version)
	cnpg.ApplyQueryStatisticsMonitoring(pg, &custom)
	disableOperatorPodMonitor(pg)
	if err := syncMonitorRole(c, pg); err != nil {
		return err
	}

	if c.Instance().Spec.DataSource != nil {
		recovery, externalClusters, err := barman.SyncRecoveryConfig(c, custom, dataSource.State)
		if err != nil {
			return err
		}

		pg.Spec.Bootstrap = &cnpgv1.BootstrapConfiguration{
			Recovery: recovery,
		}

		if len(externalClusters) > 0 {
			pg.Spec.ExternalClusters = externalClusters
		}
	}

	plugins, err := barman.SyncBackupInfrastructure(c)
	if err != nil {
		return err
	}
	if len(plugins) > 0 {
		pg.Spec.Plugins = plugins
	}

	// CNPG volume snapshot backups need Cluster.spec.backup.volumeSnapshot
	// alongside the Barman plugin (see CNPG appendix A). Both may be set.
	if err := cnpg.ApplyVolumeSnapshotBackup(c, pg); err != nil {
		return err
	}

	if err := cnpg.ApplyQueryStatisticsConfigMap(c, &custom); err != nil {
		return err
	}

	if err := syncCertificates(c, pg, tls); err != nil {
		return err
	}

	rolloutAllowed, err := gateDisruptiveClusterChanges(c, pg)
	if err != nil {
		return err
	}

	applyStop(c, pg)

	if err := applyCluster(c, pg); err != nil {
		return err
	}

	if err := cnpg.DeleteQueryStatisticsConfigMap(c, &custom); err != nil {
		return err
	}

	// Releases before the monitoring contract created a PodMonitor.
	if err := deleteLegacyPodMonitor(c); err != nil {
		return err
	}

	if err := syncPooler(c, cnpg.RequireTLS(tls)); err != nil {
		return err
	}

	// The application database and its backups only exist once a restore is done.
	if !dataSource.Done {
		return nil
	}

	if rolloutAllowed {
		databaseCustom := custom
		databaseCustom.Managed = pg.Spec.Managed
		if err := cnpg.SyncExtensionsDatabase(c, &databaseCustom, extensionImages); err != nil {
			return err
		}
	}

	return barman.SyncScheduledBackups(c)
}

func buildBootstrap(custom components.CNPGCustomSpec) *cnpgv1.BootstrapConfiguration {
	if custom.Bootstrap == nil {
		return nil
	}
	if custom.Bootstrap.VolumeSnapshot != nil {
		return &cnpgv1.BootstrapConfiguration{
			Recovery: cnpg.VolumeSnapshotRecovery(custom.Bootstrap),
		}
	}
	return &cnpgv1.BootstrapConfiguration{
		InitDB: custom.Bootstrap.InitDB,
	}
}

// Cleanup handles deletion of provider-managed resources.
//
// Resources created via c.Apply() carry owner references and are garbage
// collected with the Instance. To retain the volumes, the Cluster has none and
// is deleted here once they are released. The PodMonitor of earlier releases
// is deleted explicitly, in case it never got another Sync after the upgrade.
func (p *Provider) Cleanup(c *controller.Context) error {
	l := log.FromContext(c.Context())
	l.Info("Cleaning up instance", "name", c.Name())
	if err := deleteLegacyPodMonitor(c); err != nil {
		return err
	}
	return deleteCluster(c)
}
