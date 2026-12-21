package provider

import (
	"testing"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/provider-cloudnative-pg/definition/components"
)

func TestBuildBootstrap(t *testing.T) {
	t.Parallel()

	t.Run("initdb", func(t *testing.T) {
		initdb := &cnpgv1.BootstrapInitDB{Database: "app", Owner: "app"}
		got := buildBootstrap(components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{InitDB: initdb},
		})

		require.Same(t, initdb, got.InitDB)
		require.Nil(t, got.Recovery)
	})

	t.Run("volume snapshot", func(t *testing.T) {
		secret := &cnpgv1.LocalObjectReference{Name: "app-secret"}
		got := buildBootstrap(components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{
				InitDB: &cnpgv1.BootstrapInitDB{
					Database: "app",
					Owner:    "app",
					Secret:   secret,
				},
				VolumeSnapshot: &components.VolumeSnapshotSource{Name: "source-snapshot"},
			},
		})

		require.Nil(t, got.InitDB)
		require.NotNil(t, got.Recovery)
		require.Equal(t, "source-snapshot", got.Recovery.VolumeSnapshots.Storage.Name)
		require.Equal(t, "app", got.Recovery.Database)
		require.Equal(t, "app", got.Recovery.Owner)
		require.Same(t, secret, got.Recovery.Secret)
	})

	t.Run("none", func(t *testing.T) {
		require.Nil(t, buildBootstrap(components.CNPGCustomSpec{}))
	})

	t.Run("initdb import keeps InitDB", func(t *testing.T) {
		initdb := &cnpgv1.BootstrapInitDB{
			Database: "app",
			Owner:    "app",
			Import: &cnpgv1.Import{
				Type:      cnpgv1.MicroserviceSnapshotType,
				Databases: []string{"angus"},
				Source:    cnpgv1.ImportSource{ExternalCluster: "source-pg"},
			},
		}
		got := buildBootstrap(components.CNPGCustomSpec{
			Bootstrap: &components.BootstrapConfiguration{InitDB: initdb},
		})
		require.Same(t, initdb, got.InitDB)
		require.Equal(t, cnpgv1.MicroserviceSnapshotType, got.InitDB.Import.Type)
		require.Nil(t, got.Recovery)
	})
}
