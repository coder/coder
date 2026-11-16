package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scripts/docgenenv"
)

//nolint:paralleltest,tparallel // The generator normalizes the process environment.
func TestDeploymentSchema(t *testing.T) {
	for _, env := range os.Environ() {
		name, value, _ := strings.Cut(env, "=")
		if strings.HasPrefix(name, "CODER_") {
			t.Setenv(name, value)
		}
	}
	for _, name := range []string{"CLIDOCGEN_CACHE_DIRECTORY", "CLIDOCGEN_CONFIG_DIRECTORY", "TMPDIR"} {
		t.Setenv(name, os.Getenv(name))
	}
	docgenenv.Prepare()
	// Match normal generator binaries rather than the Go test telemetry default.
	t.Setenv("CODER_TEST_TELEMETRY_DEFAULT_ENABLE", "true")
	var values codersdk.DeploymentValues
	opts := values.Options()
	generated, err := generate(opts, formatJSONSchema)
	require.NoError(t, err)
	snapshot, err := os.ReadFile("../../docs/admin/setup/configuration.schema.json")
	require.NoError(t, err)
	require.True(t, bytes.Equal(snapshot, generated), "schema snapshot is stale; run make docs/admin/setup/configuration.schema.json")
	var schema jsonschema.Schema
	require.NoError(t, json.Unmarshal(generated, &schema))
	resolved, err := schema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
	require.NoError(t, err)

	validate := func(t *testing.T, doc []byte) error {
		t.Helper()
		var instance any
		require.NoError(t, yaml.Unmarshal(doc, &instance))
		return resolved.Validate(instance)
	}
	t.Run("emitted defaults", func(t *testing.T) {
		t.Parallel()
		var values codersdk.DeploymentValues
		opts := values.Options()
		require.NoError(t, opts.SetDefaults())
		node, err := opts.MarshalYAML()
		require.NoError(t, err)
		doc, err := yaml.Marshal(node)
		require.NoError(t, err)
		require.NoError(t, validate(t, doc))
	})
	files, err := filepath.Glob("testdata/configs/*")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			t.Parallel()
			doc, err := os.ReadFile(file)
			require.NoError(t, err)
			require.NoError(t, validate(t, doc))
			var values codersdk.DeploymentValues
			opts := values.Options()
			var node yaml.Node
			require.NoError(t, yaml.Unmarshal(doc, &node))
			require.NoError(t, opts.UnmarshalYAML(&node))
		})
	}
	for name, doc := range map[string]string{
		"wrong scalar":       "pgConnMaxOpen: wrong\n",
		"unknown nested key": "networking: {bogusKey: true}\n",
		"unknown root key":   "bogusKey: true\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Error(t, validate(t, []byte(doc)))
		})
	}
	t.Run("runtime validator", func(t *testing.T) {
		t.Parallel()
		doc := []byte("pgConnMaxOpen: 0\n")
		require.NoError(t, validate(t, doc))
		var values codersdk.DeploymentValues
		opts := values.Options()
		var node yaml.Node
		require.NoError(t, yaml.Unmarshal(doc, &node))
		require.ErrorContains(t, opts.UnmarshalYAML(&node), "must be greater than zero")
	})
	t.Run("stable output", func(t *testing.T) {
		t.Parallel()
		var values codersdk.DeploymentValues
		repeated, err := generate(values.Options(), formatJSONSchema)
		require.NoError(t, err)
		require.True(t, bytes.Equal(generated, repeated))
	})
}
