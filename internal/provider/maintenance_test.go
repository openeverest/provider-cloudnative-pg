package provider

import (
	"context"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-cloudnative-pg/internal/common"
)

func TestGateDisruptiveClusterChanges(t *testing.T) {
	t.Run("new cluster proceeds without maintenance", func(t *testing.T) {
		c := maintenanceContext(t, 3, nil)
		desired := maintenanceCluster("18.7", "1")

		allowed, err := gateDisruptiveClusterChanges(c, desired)

		require.NoError(t, err)
		assert.True(t, allowed)
		assert.Empty(t, c.GetPendingMaintenance())
	})

	t.Run("non-disruptive HBA change proceeds", func(t *testing.T) {
		live := maintenanceCluster("18.7", "1")
		live.Spec.PostgresConfiguration.PgHBA = []string{"host old"}
		c := maintenanceContext(t, 3, nil, live)
		desired := maintenanceCluster("18.7", "1")
		desired.Spec.PostgresConfiguration.PgHBA = []string{"host new"}

		allowed, err := gateDisruptiveClusterChanges(c, desired)

		require.NoError(t, err)
		assert.True(t, allowed)
		assert.Equal(t, []string{"host new"}, desired.Spec.PostgresConfiguration.PgHBA)
		assert.Empty(t, c.GetPendingMaintenance())
	})

	t.Run("resource rollout is held at the live spec", func(t *testing.T) {
		live := maintenanceCluster("18.7", "1")
		c := maintenanceContext(t, 3, nil, live)
		desired := maintenanceCluster("18.7", "2")

		allowed, err := gateDisruptiveClusterChanges(c, desired)

		require.NoError(t, err)
		assert.False(t, allowed)
		assert.Equal(t, live.Spec.Resources, desired.Spec.Resources)
		pending := c.GetPendingMaintenance()
		require.Len(t, pending, 1)
		assert.Equal(t, corev1alpha1.MaintenanceRollingRestart, pending[0].Severity)
		assert.Contains(t, pending[0].ApprovalToken, "postgresql-rollout-")
	})

	t.Run("single node rollout is downtime", func(t *testing.T) {
		live := maintenanceCluster("18.7", "1")
		c := maintenanceContext(t, 1, nil, live)

		allowed, err := gateDisruptiveClusterChanges(c, maintenanceCluster("18.7", "2"))

		require.NoError(t, err)
		assert.False(t, allowed)
		require.Len(t, c.GetPendingMaintenance(), 1)
		assert.Equal(t, corev1alpha1.MaintenanceDowntime, c.GetPendingMaintenance()[0].Severity)
	})

	t.Run("PostgreSQL major upgrade is downtime", func(t *testing.T) {
		live := maintenanceCluster("18.7", "1")
		c := maintenanceContext(t, 3, nil, live)

		allowed, err := gateDisruptiveClusterChanges(c, maintenanceCluster("19.0", "1"))

		require.NoError(t, err)
		assert.False(t, allowed)
		require.Len(t, c.GetPendingMaintenance(), 1)
		assert.Equal(t, corev1alpha1.MaintenanceDowntime, c.GetPendingMaintenance()[0].Severity)
	})

	t.Run("OpenTelemetry env rollout is held at the live spec", func(t *testing.T) {
		live := maintenanceCluster("18.7", "1")
		c := maintenanceContext(t, 3, nil, live)
		desired := maintenanceCluster("18.7", "1")
		desired.Spec.Env = []corev1.EnvVar{{Name: "OTEL_EXPORTER_OTLP_ENDPOINT", Value: "https://otel:4318"}}

		allowed, err := gateDisruptiveClusterChanges(c, desired)

		require.NoError(t, err)
		assert.False(t, allowed)
		assert.Empty(t, desired.Spec.Env)
		require.Len(t, c.GetPendingMaintenance(), 1)
	})

	t.Run("approved extension rollout applies", func(t *testing.T) {
		live := maintenanceCluster("18.7", "1")
		desired := maintenanceCluster("18.7", "1")
		desired.Spec.PostgresConfiguration.Extensions = []cnpgv1.ExtensionConfiguration{{Name: "postgis"}}
		token := maintenanceToken("postgresql-rollout",
			disruptiveSpec(defaultedCluster(live)), disruptiveSpec(defaultedCluster(desired)))
		c := maintenanceContext(t, 3, &corev1alpha1.MaintenanceSpec{Approved: token}, live)

		allowed, err := gateDisruptiveClusterChanges(c, desired)

		require.NoError(t, err)
		assert.True(t, allowed)
		assert.Empty(t, c.GetPendingMaintenance())
		assert.Equal(t, "postgis", desired.Spec.PostgresConfiguration.Extensions[0].Name)
	})
}

func maintenanceContext(
	t *testing.T,
	replicas int32,
	maintenance *corev1alpha1.MaintenanceSpec,
	objects ...runtime.Object,
) *controller.Context {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1alpha1.AddToScheme(scheme))
	require.NoError(t, cnpgv1.SchemeBuilder.AddToScheme(scheme))
	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "db"},
		Spec: corev1alpha1.InstanceSpec{
			Maintenance: maintenance,
			Components: map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: {Replicas: ptr.To(replicas)},
			},
		},
	}
	clientObjects := make([]runtime.Object, 0, len(objects)+1)
	clientObjects = append(clientObjects, instance)
	clientObjects = append(clientObjects, objects...)
	return controller.NewContext(context.Background(),
		fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(clientObjects...).Build(),
		instance, "provider-cloudnative-pg",
	)
}

func maintenanceCluster(postgresVersion, cpu string) *cnpgv1.Cluster {
	return &cnpgv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "db"},
		Spec: cnpgv1.ClusterSpec{
			ImageName: "ghcr.io/cloudnative-pg/postgresql:" + postgresVersion + "-standard-trixie",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)},
			},
		},
	}
}
