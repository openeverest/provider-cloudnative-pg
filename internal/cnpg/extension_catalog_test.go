package cnpg

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

const (
	chartValuesPath = "../../charts/provider-cloudnative-pg/values.yaml"
	versionsPath    = "../../definition/versions.yaml"
)

type chartExtension struct {
	Name         string `json:"name"`
	Extension    string `json:"extension"`
	Source       string `json:"source"`
	SupportLevel string `json:"supportLevel"`
	SQLVersion   string `json:"sqlVersion"`
	MinVersion   string `json:"minVersion"`
	MaxVersion   string `json:"maxVersion"`
	Image        struct {
		Reference string `json:"reference"`
	} `json:"image"`
}

func TestChartExtensionCatalogContract(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(chartValuesPath)
	require.NoError(t, err)
	var values struct {
		ExtensionCatalog struct {
			Images []struct {
				Major      int              `json:"major"`
				Extensions []chartExtension `json:"extensions"`
			} `json:"images"`
		} `json:"extensionCatalog"`
	}
	require.NoError(t, yaml.Unmarshal(data, &values))
	require.Len(t, values.ExtensionCatalog.Images, 1)
	require.Equal(t, 18, values.ExtensionCatalog.Images[0].Major)

	data, err = os.ReadFile(versionsPath)
	require.NoError(t, err)
	var catalog struct {
		Versions []struct {
			Name string `json:"name"`
		} `json:"versions"`
	}
	require.NoError(t, yaml.Unmarshal(data, &catalog))

	entries := values.ExtensionCatalog.Images[0].Extensions
	byExtension := map[string][]chartExtension{}
	names := map[string]bool{}
	for _, entry := range entries {
		require.NotEmpty(t, entry.Name)
		assert.False(t, names[entry.Name], "duplicate catalog entry %q", entry.Name)
		names[entry.Name] = true

		assert.Contains(t, []string{"managed", "available"}, entry.SupportLevel,
			"entry %q support level", entry.Name)
		switch entry.Source {
		case "cloudnative-pg/postgres-extensions-containers":
			assert.True(t, strings.HasPrefix(entry.Image.Reference, "ghcr.io/cloudnative-pg/"),
				"entry %q reference does not match source %q", entry.Name, entry.Source)
		case "solanicaio/postgresql-extensions":
			assert.True(t, strings.HasPrefix(entry.Image.Reference, "ghcr.io/solanicaio/"),
				"entry %q reference does not match source %q", entry.Name, entry.Source)
		case "cnpg-extensions/postgres-extensions-containers":
			assert.True(t, strings.HasPrefix(entry.Image.Reference, "ghcr.io/cnpg-extensions/"),
				"entry %q reference does not match source %q", entry.Name, entry.Source)
		default:
			t.Errorf("entry %q has unknown source %q", entry.Name, entry.Source)
		}
		assert.Regexp(t, `@sha256:[0-9a-f]{64}$`, entry.Image.Reference,
			"entry %q is not digest pinned", entry.Name)
		if entry.MinVersion != "" && entry.MaxVersion != "" {
			assert.True(t, versionAtLeast(entry.MaxVersion, entry.MinVersion) &&
				entry.MaxVersion != entry.MinVersion,
				"entry %q has invalid version range %s..%s", entry.Name, entry.MinVersion, entry.MaxVersion)
		}

		extensionName := entry.Extension
		if extensionName == "" {
			extensionName = entry.Name
		}
		byExtension[extensionName] = append(byExtension[extensionName], entry)
	}

	for _, ext := range firstClassExtensions {
		if ext.catalogEntry == "" {
			continue
		}
		for _, version := range catalog.Versions {
			if !strings.HasPrefix(version.Name, "18.") {
				continue
			}
			if ext.minPostgresVersion != "" && !versionAtLeast(version.Name, ext.minPostgresVersion) {
				continue
			}
			matches := 0
			for _, entry := range byExtension[ext.catalogEntry] {
				if entry.MinVersion != "" && !versionAtLeast(version.Name, entry.MinVersion) {
					continue
				}
				if entry.MaxVersion != "" && versionAtLeast(version.Name, entry.MaxVersion) {
					continue
				}
				matches++
			}
			assert.Equal(t, 1, matches, "extension %q matches PostgreSQL %s %d times",
				ext.catalogEntry, version.Name, matches)
		}
	}
}
