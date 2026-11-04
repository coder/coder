package foundation_test

import (
	"archive/zip"
	"bytes"
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const foundationDataSource = `
data "coder_foundation" "current" {}
`

func TestScanOutputReferences(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		archive  []byte
		names    []string
		resolved bool
	}{
		{
			name: "DirectReferences",
			archive: buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
resource "coder_agent" "dev" {
  env = {
    NAMESPACE = data.coder_foundation.current.outputs.namespace
    REGISTRY  = "https://${data.coder_foundation.current.outputs.registry}/npm"
  }
}
`}),
			names:    []string{"namespace", "registry"},
			resolved: true,
		},
		{
			name: "IndexReferences",
			archive: buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
locals {
  host = data.coder_foundation.current.outputs["db-host"]
  port = try(data.coder_foundation.current.outputs["db-port"], 5432)
}
`}),
			names:    []string{"db-host", "db-port"},
			resolved: true,
		},
		{
			name: "SensitiveOutputs",
			archive: buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
resource "coder_agent" "dev" {
  env = {
    DATABASE_URL = data.coder_foundation.current.sensitive_outputs.database_url
    TOKEN        = nonsensitive(data.coder_foundation.current.sensitive_outputs["token"])
  }
}
`}),
			names:    []string{"database_url", "token"},
			resolved: true,
		},
		{
			name: "AcrossRootFiles",
			archive: buildTar(t,
				tarEntry{name: "./main.tf", content: foundationDataSource},
				tarEntry{name: "agent.tf", content: `locals { a = data.coder_foundation.current.outputs.a }`},
				tarEntry{name: "pod.tf", content: `locals { b = data.coder_foundation.current.outputs.b }`},
			),
			names:    []string{"a", "b"},
			resolved: true,
		},
		{
			name: "CountIndexedDataSource",
			archive: buildTar(t, tarEntry{name: "main.tf", content: `
data "coder_foundation" "current" {
  count = 1
}
locals {
  namespace = data.coder_foundation.current[0].outputs.namespace
}
`}),
			names:    []string{"namespace"},
			resolved: true,
		},
		{
			name: "OtherAttributes",
			archive: buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
locals {
  id       = data.coder_foundation.current.id
  name     = data.coder_foundation.current.name
  covered  = contains(data.coder_foundation.current.template_ids, "x")
  snapshot = data.coder_foundation.current.snapshot_id
  output   = local.outputs.namespace
}
`}),
			names:    []string{},
			resolved: true,
		},
		{
			name: "NoReferences",
			archive: buildTar(t,
				tarEntry{name: "main.tf", content: `resource "null_resource" "x" {}`},
				tarEntry{name: "README.md", content: "data.coder_foundation.current.outputs"},
			),
			names:    []string{},
			resolved: true,
		},
		{
			name:     "EmptyArchive",
			archive:  []byte{},
			names:    []string{},
			resolved: true,
		},
		{
			// Child module directories are only read through module blocks.
			name: "IgnoresSubdirectories",
			archive: buildTar(t,
				tarEntry{name: "main.tf", content: foundationDataSource},
				tarEntry{name: "unused/main.tf", content: `locals { a = data.coder_foundation.current.outputs }`},
			),
			names:    []string{},
			resolved: true,
		},
		{
			name: "DynamicIndex",
			archive: buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
variable "key" {
  type = string
}
locals {
  known   = data.coder_foundation.current.outputs.namespace
  dynamic = data.coder_foundation.current.outputs[var.key]
}
`}),
			names:    []string{"namespace"},
			resolved: false,
		},
		{
			name: "NumericIndex",
			archive: buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
locals {
  first = data.coder_foundation.current.outputs[0]
}
`}),
			names:    []string{},
			resolved: false,
		},
		{
			name: "OutputsPassedToFunction",
			archive: buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
locals {
  namespace = lookup(data.coder_foundation.current.outputs, "namespace", "default")
}
`}),
			names:    []string{},
			resolved: false,
		},
		{
			name: "OutputsInForExpression",
			archive: buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
resource "coder_agent" "dev" {
  env = { for k, v in data.coder_foundation.current.sensitive_outputs : upper(k) => v }
}
`}),
			names:    []string{},
			resolved: false,
		},
		{
			name: "WholeDataSource",
			archive: buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
locals {
  foundation = data.coder_foundation.current
}
`}),
			names:    []string{},
			resolved: false,
		},
		{
			name: "LocalModule",
			archive: buildTar(t,
				tarEntry{name: "main.tf", content: foundationDataSource + `
module "agent" {
  source    = "./modules/agent"
  namespace = data.coder_foundation.current.outputs.namespace
}
`},
				tarEntry{name: "modules/agent/main.tf", content: foundationDataSource},
			),
			names:    []string{"namespace"},
			resolved: false,
		},
		{
			name: "RemoteModule",
			archive: buildTar(t, tarEntry{name: "main.tf", content: `
module "code-server" {
  source   = "registry.coder.com/coder/code-server/coder"
  version  = "1.0.0"
  agent_id = "x"
}
`}),
			names:    []string{},
			resolved: false,
		},
		{
			name: "JSONConfiguration",
			archive: buildTar(t,
				tarEntry{name: "main.tf", content: foundationDataSource},
				tarEntry{name: "agent.tf.json", content: `{"locals": {"a": "${data.coder_foundation.current.outputs.a}"}}`},
			),
			names:    []string{},
			resolved: false,
		},
		{
			name: "InvalidHCL",
			archive: buildTar(t,
				tarEntry{name: "main.tf", content: `locals { a = data.coder_foundation.current.outputs.a }`},
				tarEntry{name: "broken.tf", content: `resource "x" {`},
			),
			names:    []string{"a"},
			resolved: false,
		},
		{
			name:     "NotATar",
			archive:  []byte("this is not a tar archive"),
			names:    []string{},
			resolved: false,
		},
		{
			name:     "ZipArchive",
			archive:  buildZip(t, map[string]string{"main.tf": foundationDataSource}),
			names:    []string{},
			resolved: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := foundation.ScanOutputReferences(tt.archive)
			assert.Equal(t, tt.names, got.Names)
			assert.Equal(t, tt.resolved, got.Resolved)
		})
	}
}

func TestChangedOutputNames(t *testing.T) {
	t.Parallel()

	got := foundation.ChangedOutputNames([]codersdk.FoundationOutputChange{
		{Name: "updated", Actions: []string{"update"}},
		{Name: "deleted", Actions: []string{"delete"}},
		{Name: "created", Actions: []string{"create"}},
		{Name: "unchanged", Actions: []string{"no-op"}},
		{Name: "unknown", Actions: []string{"no-op"}, AfterUnknown: true},
		{Name: "created_unknown", Actions: []string{"create"}, AfterUnknown: true},
		{Name: "updated", Actions: []string{"update"}, Sensitive: true},
		// Type and sensitivity changes break consumers even when the plan
		// reports no change to the value.
		{Name: "retyped", Actions: []string{"no-op"}, TypeChanged: true},
		{Name: "now_sensitive", Actions: []string{"no-op"}, Sensitive: true, SensitivityChanged: true},
	})
	assert.Equal(t, []string{"created_unknown", "deleted", "now_sensitive", "retyped", "unknown", "updated"}, got)
	assert.Equal(t, []string{}, foundation.ChangedOutputNames(nil))
}

func TestFindOutputReferences(t *testing.T) {
	t.Parallel()

	// archiveStore serves archives by file ID and counts loads.
	type archiveStore struct {
		archives map[uuid.UUID][]byte
		loads    map[uuid.UUID]int
	}
	newStore := func() *archiveStore {
		return &archiveStore{archives: map[uuid.UUID][]byte{}, loads: map[uuid.UUID]int{}}
	}
	add := func(store *archiveStore, archive []byte) (uuid.UUID, int64) {
		id := uuid.New()
		store.archives[id] = archive
		return id, int64(len(archive))
	}
	load := func(store *archiveStore) foundation.ArchiveLoader {
		return func(_ context.Context, fileID uuid.UUID) ([]byte, error) {
			store.loads[fileID]++
			archive, ok := store.archives[fileID]
			if !ok {
				return nil, xerrors.New("file not found")
			}
			return archive, nil
		}
	}
	consumer := func(fileID uuid.UUID, size int64) foundation.ConsumerVersion {
		return foundation.ConsumerVersion{
			TemplateID:        uuid.New(),
			TemplateVersionID: uuid.New(),
			FileID:            fileID,
			FileSize:          size,
		}
	}
	references := func(names ...string) []byte {
		content := foundationDataSource + "locals {\n"
		for i, name := range names {
			content += "  ref" + string(rune('a'+i)) + " = data.coder_foundation.current.outputs." + name + "\n"
		}
		content += "}\n"
		return buildTar(t, tarEntry{name: "main.tf", content: content})
	}

	t.Run("Intersection", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		store := newStore()

		usesBoth := consumer(add(store, references("namespace", "registry", "cluster")))
		usesNone := consumer(add(store, references("cluster")))
		dynamic := consumer(add(store, buildTar(t, tarEntry{name: "main.tf", content: foundationDataSource + `
locals {
  value = data.coder_foundation.current.outputs[var.key]
}
`})))
		missing := consumer(uuid.New(), 10)
		noFile := consumer(uuid.Nil, 0)

		got, err := foundation.FindOutputReferences(ctx,
			[]foundation.ConsumerVersion{usesBoth, usesNone, dynamic, missing, noFile},
			[]string{"namespace", "registry", "removed"},
			foundation.DefaultReferenceScanLimits, load(store))
		require.NoError(t, err)
		assert.Equal(t, []codersdk.FoundationOutputReference{
			{TemplateID: usesBoth.TemplateID, TemplateVersionID: usesBoth.TemplateVersionID, OutputNames: []string{"namespace", "registry"}, Resolved: true},
			{TemplateID: dynamic.TemplateID, TemplateVersionID: dynamic.TemplateVersionID, OutputNames: []string{}, Resolved: false},
			{TemplateID: missing.TemplateID, TemplateVersionID: missing.TemplateVersionID, OutputNames: []string{}, Resolved: false},
			{TemplateID: noFile.TemplateID, TemplateVersionID: noFile.TemplateVersionID, OutputNames: []string{}, Resolved: false},
		}, got)
	})

	t.Run("Matching", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		store := newStore()

		// The target publishes only namespace, so every other output
		// matches, including ones nobody listed up front.
		usesOthers := consumer(add(store, references("namespace", "registry", "cluster")))
		usesTarget := consumer(add(store, references("namespace")))

		got, err := foundation.FindMatchingOutputReferences(ctx,
			[]foundation.ConsumerVersion{usesOthers, usesTarget},
			func(name string) bool { return name != "namespace" },
			foundation.DefaultReferenceScanLimits, load(store))
		require.NoError(t, err)
		assert.Equal(t, []codersdk.FoundationOutputReference{
			{TemplateID: usesOthers.TemplateID, TemplateVersionID: usesOthers.TemplateVersionID, OutputNames: []string{"cluster", "registry"}, Resolved: true},
		}, got)
	})

	t.Run("NothingChanged", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		store := newStore()
		version := consumer(add(store, references("namespace")))

		got, err := foundation.FindOutputReferences(ctx, []foundation.ConsumerVersion{version}, nil,
			foundation.DefaultReferenceScanLimits, load(store))
		require.NoError(t, err)
		assert.Equal(t, []codersdk.FoundationOutputReference{}, got)
		assert.Empty(t, store.loads, "no archive is read when nothing changed")
	})

	t.Run("DedupesVersionsAndFiles", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		store := newStore()
		fileID, size := add(store, references("namespace"))
		first := consumer(fileID, size)
		second := consumer(fileID, size)

		got, err := foundation.FindOutputReferences(ctx,
			[]foundation.ConsumerVersion{first, first, second},
			[]string{"namespace"},
			foundation.ReferenceScanLimits{MaxArchives: 1, MaxBytes: size}, load(store))
		require.NoError(t, err)
		assert.Equal(t, []codersdk.FoundationOutputReference{
			{TemplateID: first.TemplateID, TemplateVersionID: first.TemplateVersionID, OutputNames: []string{"namespace"}, Resolved: true},
			{TemplateID: second.TemplateID, TemplateVersionID: second.TemplateVersionID, OutputNames: []string{"namespace"}, Resolved: true},
		}, got)
		assert.Equal(t, 1, store.loads[fileID], "a shared archive is read once and counts once against the budget")
	})

	t.Run("ArchiveBudget", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		store := newStore()
		first := consumer(add(store, references("namespace")))
		second := consumer(add(store, references("namespace")))

		got, err := foundation.FindOutputReferences(ctx,
			[]foundation.ConsumerVersion{first, second},
			[]string{"namespace"},
			foundation.ReferenceScanLimits{MaxArchives: 1, MaxBytes: 1 << 20}, load(store))
		require.NoError(t, err)
		assert.Equal(t, []codersdk.FoundationOutputReference{
			{TemplateID: first.TemplateID, TemplateVersionID: first.TemplateVersionID, OutputNames: []string{"namespace"}, Resolved: true},
			{TemplateID: second.TemplateID, TemplateVersionID: second.TemplateVersionID, OutputNames: []string{}, Resolved: false},
		}, got)
		assert.Zero(t, store.loads[second.FileID], "versions beyond the budget are not read")
	})

	t.Run("ByteBudget", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		store := newStore()
		small := consumer(add(store, references("namespace")))
		large := consumer(add(store, references("namespace")))
		large.FileSize = 1 << 20
		fits := consumer(add(store, references("namespace")))

		got, err := foundation.FindOutputReferences(ctx,
			[]foundation.ConsumerVersion{small, large, fits},
			[]string{"namespace"},
			foundation.ReferenceScanLimits{MaxArchives: 10, MaxBytes: small.FileSize + fits.FileSize}, load(store))
		require.NoError(t, err)
		assert.Equal(t, []codersdk.FoundationOutputReference{
			{TemplateID: small.TemplateID, TemplateVersionID: small.TemplateVersionID, OutputNames: []string{"namespace"}, Resolved: true},
			{TemplateID: large.TemplateID, TemplateVersionID: large.TemplateVersionID, OutputNames: []string{}, Resolved: false},
			{TemplateID: fits.TemplateID, TemplateVersionID: fits.TemplateVersionID, OutputNames: []string{"namespace"}, Resolved: true},
		}, got)
		assert.Zero(t, store.loads[large.FileID])
	})

	t.Run("Canceled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitShort))
		cancel()
		store := newStore()
		version := consumer(add(store, references("namespace")))

		_, err := foundation.FindOutputReferences(ctx, []foundation.ConsumerVersion{version}, []string{"namespace"},
			foundation.DefaultReferenceScanLimits, load(store))
		require.ErrorIs(t, err, context.Canceled)
	})
}

func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()

	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for name, content := range files {
		file, err := writer.Create(name)
		require.NoError(t, err)
		_, err = file.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	return buf.Bytes()
}
