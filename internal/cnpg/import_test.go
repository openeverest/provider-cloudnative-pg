package cnpg

import (
	"context"
	"strings"
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/provider-cloudnative-pg/definition/components"
)

func TestValidateImport(t *testing.T) {
	t.Parallel()
	path := field.NewPath("bootstrap", "initdb", "import")

	t.Run("microservice ok", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      cnpgv1.MicroserviceSnapshotType,
			Databases: []string{"angus"},
		})
		require.Empty(t, errs)
	})

	t.Run("microservice needs one database", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      cnpgv1.MicroserviceSnapshotType,
			Databases: []string{"a", "b"},
		})
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Detail, "single database")
	})

	t.Run("microservice rejects roles", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      cnpgv1.MicroserviceSnapshotType,
			Databases: []string{"angus"},
			Roles:     []string{"app"},
		})
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Detail, "cannot specify roles")
	})

	t.Run("microservice rejects wildcard", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      cnpgv1.MicroserviceSnapshotType,
			Databases: []string{"*foo"},
		})
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Detail, "wildcard")
	})

	t.Run("monolith ok", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      cnpgv1.MonolithSnapshotType,
			Databases: []string{"accounting", "banking"},
			Roles:     []string{"accountant"},
		})
		require.Empty(t, errs)
	})

	t.Run("monolith wildcard alone ok", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      cnpgv1.MonolithSnapshotType,
			Databases: []string{"*"},
			Roles:     []string{"*"},
		})
		require.Empty(t, errs)
	})

	t.Run("monolith needs a database", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      cnpgv1.MonolithSnapshotType,
			Databases: []string{},
		})
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Detail, "at least a database")
	})

	t.Run("monolith rejects wildcard with names", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      cnpgv1.MonolithSnapshotType,
			Databases: []string{"bar", "*"},
		})
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Detail, "Wildcard import cannot be used along other database names")
	})

	t.Run("monolith rejects roles wildcard with names", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      cnpgv1.MonolithSnapshotType,
			Databases: []string{"foo"},
			Roles:     []string{"baz", "*"},
		})
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Detail, "Wildcard import cannot be used along other role names")
	})

	t.Run("monolith rejects postImportApplicationSQL", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:                     cnpgv1.MonolithSnapshotType,
			Databases:                []string{"foo"},
			PostImportApplicationSQL: []string{"SELECT 1"},
		})
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Detail, "postImportApplicationSQL is not allowed")
	})

	t.Run("unrecognized type", func(t *testing.T) {
		errs := ValidateImport(path, &cnpgv1.Import{
			Type:      "other",
			Databases: []string{"foo"},
		})
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Detail, "Unrecognized import type")
	})
}

func TestValidateExternalClusters(t *testing.T) {
	t.Parallel()
	path := field.NewPath("externalClusters")

	t.Run("connectionParameters ok", func(t *testing.T) {
		errs := ValidateExternalClusters(path, []cnpgv1.ExternalCluster{{
			Name: "source",
			ConnectionParameters: map[string]string{
				"host": "pg.example.com",
				"user": "postgres",
			},
		}})
		require.Empty(t, errs)
	})

	t.Run("requires a connection source", func(t *testing.T) {
		errs := ValidateExternalClusters(path, []cnpgv1.ExternalCluster{{Name: "source"}})
		require.NotEmpty(t, errs)
		require.Contains(t, errs[0].Detail, "connectionParameters")
	})

	t.Run("rejects duplicate names", func(t *testing.T) {
		conn := map[string]string{"host": "pg.example.com"}
		errs := ValidateExternalClusters(path, []cnpgv1.ExternalCluster{
			{Name: "source", ConnectionParameters: conn},
			{Name: "source", ConnectionParameters: conn},
		})
		require.NotEmpty(t, errs)
		require.Contains(t, errs[len(errs)-1].Detail, "duplicate")
	})

	t.Run("rejects unsafe name", func(t *testing.T) {
		errs := ValidateExternalClusters(path, []cnpgv1.ExternalCluster{{
			Name:                 "..",
			ConnectionParameters: map[string]string{"host": "pg.example.com"},
		}})
		require.NotEmpty(t, errs)
		require.Contains(t, errs[0].Detail, "path separator")
	})

	t.Run("rejects unsafe ssl secret name", func(t *testing.T) {
		errs := ValidateExternalClusters(path, []cnpgv1.ExternalCluster{{
			Name:                 "source",
			ConnectionParameters: map[string]string{"host": "pg.example.com"},
			SSLCert:              &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "a/b"}, Key: "tls.crt"},
		}})
		require.NotEmpty(t, errs)
		require.Contains(t, errs[0].Field, "sslCert")
	})
}

func TestValidateImportBootstrap(t *testing.T) {
	t.Parallel()
	path := field.NewPath("parameters")

	source := []cnpgv1.ExternalCluster{{
		Name: "source-pg",
		ConnectionParameters: map[string]string{
			"host":   "source-pg-rw",
			"user":   "postgres",
			"dbname": "postgres",
		},
		Password: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "source-pg-superuser"},
			Key:                  "password",
		},
	}}

	t.Run("microservice with source", func(t *testing.T) {
		custom := &components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{
				InitDB: &cnpgv1.BootstrapInitDB{
					Import: &cnpgv1.Import{
						Type:      cnpgv1.MicroserviceSnapshotType,
						Databases: []string{"angus"},
						Source:    cnpgv1.ImportSource{ExternalCluster: "source-pg"},
					},
				},
			},
			ExternalClusters: source,
		}
		require.Empty(t, ValidateImportBootstrap(path, custom, false))
	})

	t.Run("missing external cluster", func(t *testing.T) {
		custom := &components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{
				InitDB: &cnpgv1.BootstrapInitDB{
					Import: &cnpgv1.Import{
						Type:      cnpgv1.MicroserviceSnapshotType,
						Databases: []string{"angus"},
						Source:    cnpgv1.ImportSource{ExternalCluster: "missing"},
					},
				},
			},
			ExternalClusters: source,
		}
		errs := ValidateImportBootstrap(path, custom, false)
		require.NotEmpty(t, errs)
		require.True(t, strings.Contains(errs[0].Error(), "not found") ||
			strings.Contains(errs[len(errs)-1].Error(), "not found"))
	})

	t.Run("empty source name", func(t *testing.T) {
		custom := &components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{
				InitDB: &cnpgv1.BootstrapInitDB{
					Import: &cnpgv1.Import{
						Type:      cnpgv1.MicroserviceSnapshotType,
						Databases: []string{"angus"},
					},
				},
			},
			ExternalClusters: source,
		}
		errs := ValidateImportBootstrap(path, custom, false)
		require.NotEmpty(t, errs)
		require.Contains(t, errs[len(errs)-1].Error(), "externalCluster")
	})

	t.Run("rejects import with volumeSnapshot", func(t *testing.T) {
		custom := &components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{
				InitDB: &cnpgv1.BootstrapInitDB{
					Import: &cnpgv1.Import{
						Type:      cnpgv1.MicroserviceSnapshotType,
						Databases: []string{"angus"},
						Source:    cnpgv1.ImportSource{ExternalCluster: "source-pg"},
					},
				},
				VolumeSnapshot: &components.VolumeSnapshotSource{Name: "snap"},
			},
			ExternalClusters: source,
		}
		errs := ValidateImportBootstrap(path, custom, false)
		require.NotEmpty(t, errs)
		require.Contains(t, errs[0].Detail, "volumeSnapshot")
	})

	t.Run("rejects import with dataSource", func(t *testing.T) {
		custom := &components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{
				InitDB: &cnpgv1.BootstrapInitDB{
					Import: &cnpgv1.Import{
						Type:      cnpgv1.MicroserviceSnapshotType,
						Databases: []string{"angus"},
						Source:    cnpgv1.ImportSource{ExternalCluster: "source-pg"},
					},
				},
			},
			ExternalClusters: source,
		}
		errs := ValidateImportBootstrap(path, custom, true)
		require.NotEmpty(t, errs)
		require.Contains(t, errs[0].Detail, "dataSource")
	})

	t.Run("rejects externalClusters with dataSource", func(t *testing.T) {
		custom := &components.CNPGCustomSpec{ExternalClusters: source}
		errs := ValidateImportBootstrap(path, custom, true)
		require.Len(t, errs, 1)
		require.Contains(t, errs[0].Detail, "dataSource")
	})

	t.Run("rejects import source without connectionParameters", func(t *testing.T) {
		custom := &components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{
				InitDB: &cnpgv1.BootstrapInitDB{
					Import: &cnpgv1.Import{
						Type:      cnpgv1.MicroserviceSnapshotType,
						Databases: []string{"angus"},
						Source:    cnpgv1.ImportSource{ExternalCluster: "barman-only"},
					},
				},
			},
			ExternalClusters: []cnpgv1.ExternalCluster{{
				Name: "barman-only",
				BarmanObjectStore: &cnpgv1.BarmanObjectStoreConfiguration{
					DestinationPath: "s3://bucket",
				},
			}},
		}
		errs := ValidateImportBootstrap(path, custom, false)
		require.NotEmpty(t, errs)
		require.Contains(t, errs[len(errs)-1].Error(), "connectionParameters")
	})

	t.Run("rejects import source with empty connectionParameters", func(t *testing.T) {
		custom := &components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{
				InitDB: &cnpgv1.BootstrapInitDB{
					Import: &cnpgv1.Import{
						Type:      cnpgv1.MicroserviceSnapshotType,
						Databases: []string{"angus"},
						Source:    cnpgv1.ImportSource{ExternalCluster: "empty-conn"},
					},
				},
			},
			ExternalClusters: []cnpgv1.ExternalCluster{{
				Name:                 "empty-conn",
				ConnectionParameters: map[string]string{},
				BarmanObjectStore: &cnpgv1.BarmanObjectStoreConfiguration{
					DestinationPath: "s3://bucket",
				},
			}},
		}
		errs := ValidateImportBootstrap(path, custom, false)
		require.NotEmpty(t, errs)
		require.Contains(t, errs[len(errs)-1].Error(), "connectionParameters")
	})
}

func TestValidateImportImmutable(t *testing.T) {
	t.Parallel()

	importSpec := &cnpgv1.Import{
		Type:      cnpgv1.MicroserviceSnapshotType,
		Databases: []string{"angus"},
		Source:    cnpgv1.ImportSource{ExternalCluster: "source-pg"},
	}
	withImport := &components.CNPGCustomSpec{
		Bootstrap: &components.BootstrapConfiguration{
			InitDB: &cnpgv1.BootstrapInitDB{Import: importSpec},
		},
	}
	clusterWithImport := func() *cnpgv1.Cluster {
		return &cnpgv1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns"},
			Spec: cnpgv1.ClusterSpec{
				Bootstrap: &cnpgv1.BootstrapConfiguration{
					InitDB: &cnpgv1.BootstrapInitDB{
						Import: importSpec.DeepCopy(),
					},
				},
			},
		}
	}

	tests := []struct {
		name    string
		objects []client.Object
		custom  *components.CNPGCustomSpec
		wantErr string
	}{
		{name: "no cluster yet", custom: withImport},
		{name: "cluster with same import", objects: []client.Object{clusterWithImport()}, custom: withImport},
		{
			name:    "import changed",
			objects: []client.Object{clusterWithImport()},
			custom: &components.CNPGCustomSpec{
				Bootstrap: &components.BootstrapConfiguration{
					InitDB: &cnpgv1.BootstrapInitDB{
						Import: &cnpgv1.Import{
							Type:      cnpgv1.MicroserviceSnapshotType,
							Databases: []string{"other"},
							Source:    cnpgv1.ImportSource{ExternalCluster: "source-pg"},
						},
					},
				},
			},
			wantErr: "immutable",
		},
		{
			name:    "import added to existing cluster",
			objects: []client.Object{&cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns"}}},
			custom:  withImport,
			wantErr: "immutable",
		},
		{
			name:    "import removed from existing cluster",
			objects: []client.Object{clusterWithImport()},
			custom:  &components.CNPGCustomSpec{},
			wantErr: "immutable",
		},
		{
			name:    "existing cluster without import",
			objects: []client.Object{&cnpgv1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns"}}},
			custom:  &components.CNPGCustomSpec{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{cnpgv1.AddToScheme, corev1alpha1.AddToScheme} {
				require.NoError(t, add(scheme))
			}
			instance := &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "pg", Namespace: "ns"}}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tt.objects...).Build()
			err := ValidateImportImmutable(controller.NewContext(context.Background(), cl, instance, "provider-cloudnative-pg"), tt.custom)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.wantErr)
		})
	}
}
