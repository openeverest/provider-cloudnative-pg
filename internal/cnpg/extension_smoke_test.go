package cnpg

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedExtensionsHaveIntegrationSmokeCoverage(t *testing.T) {
	t.Parallel()

	root := "../../test/integration/extensions"
	var corpus strings.Builder
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		corpus.Write(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tests := corpus.String()

	for _, ext := range firstClassExtensions {
		enabled := ext.field + ":\n" + "            enabled: true"
		// pg_stat_statements is enabled by default and its dedicated suite tests
		// disabling the default plus re-enabling behavior.
		if ext.field != "pgStatStatements" && !strings.Contains(tests, enabled) {
			t.Errorf("extensions.%s is not enabled in an integration smoke test", ext.field)
		}
		probe := ext.sqlExtension
		if probe == "" {
			probe = ext.outputPlugin
		}
		if probe != "" && !strings.Contains(tests, probe) {
			t.Errorf("extensions.%s has no integration smoke probe for %q", ext.field, probe)
		}
	}
}
