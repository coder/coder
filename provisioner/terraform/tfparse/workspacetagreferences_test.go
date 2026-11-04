package tfparse_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/provisioner/terraform/tfparse"
)

func TestWorkspaceTagDataSourceReferences(t *testing.T) {
	t.Parallel()

	const foundation = `data "coder_foundation" "current" {}
`
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{
			name: "Direct",
			files: map[string]string{
				"main.tf": foundation + `data "coder_workspace_tags" "tags" {
					tags = {
						"pool" = data.coder_foundation.current.outputs["pool"]
					}
				}`,
			},
			want: []string{"data.coder_foundation.current"},
		},
		{
			name: "InTemplateString",
			files: map[string]string{
				"main.tf": foundation + `data "coder_workspace_tags" "tags" {
					tags = {
						"pool" = "pool-${data.coder_foundation.current.id}"
					}
				}`,
			},
			want: []string{"data.coder_foundation.current"},
		},
		{
			name: "InKey",
			files: map[string]string{
				"main.tf": foundation + `data "coder_workspace_tags" "tags" {
					tags = {
						(data.coder_foundation.current.name) = "true"
					}
				}`,
			},
			want: []string{"data.coder_foundation.current"},
		},
		{
			name: "Count",
			files: map[string]string{
				"main.tf": foundation + `data "coder_workspace_tags" "tags" {
					count = data.coder_foundation.current.id == "" ? 0 : 1
					tags  = { "pool" = "static" }
				}`,
			},
			want: []string{"data.coder_foundation.current"},
		},
		{
			name: "ThroughLocals",
			files: map[string]string{
				"main.tf": foundation + `locals {
					outputs = data.coder_foundation.current.outputs
					pool    = local.outputs["pool"]
				}`,
				"tags.tf": `data "coder_workspace_tags" "tags" {
					tags = { "pool" = local.pool }
				}`,
			},
			want: []string{"data.coder_foundation.current"},
		},
		{
			name: "ThroughParameterDefault",
			files: map[string]string{
				"main.tf": foundation + `data "coder_parameter" "pool" {
					name    = "pool"
					type    = "string"
					default = data.coder_foundation.current.outputs["pool"]
				}
				data "coder_workspace_tags" "tags" {
					tags = { "pool" = data.coder_parameter.pool.value }
				}`,
			},
			want: []string{"data.coder_foundation.current"},
		},
		{
			name: "CyclicLocals",
			files: map[string]string{
				"main.tf": `locals {
					a = local.b
					b = local.a
				}
				data "coder_workspace_tags" "tags" {
					tags = { "pool" = local.a }
				}`,
			},
			want: []string{},
		},
		{
			name: "JSON",
			files: map[string]string{
				"main.tf.json": `{
					"data": {
						"coder_workspace_tags": {
							"tags": {
								"tags": {"pool": "${data.coder_foundation.current.outputs.pool}"}
							}
						}
					}
				}`,
			},
			want: []string{"data.coder_foundation.current"},
		},
		{
			name: "Multiple",
			files: map[string]string{
				"main.tf": `data "coder_foundation" "a" {}
				data "coder_foundation" "b" {}
				data "coder_workspace_tags" "tags" {
					tags = {
						"a" = data.coder_foundation.b.id
						"b" = data.coder_foundation.a.id
					}
				}`,
			},
			want: []string{"data.coder_foundation.a", "data.coder_foundation.b"},
		},
		{
			name: "OutputsUsedElsewhere",
			files: map[string]string{
				"main.tf": foundation + `variable "region" {
					default = "us"
				}
				data "coder_parameter" "zone" {
					name    = "zone"
					type    = "string"
					default = "a"
				}
				locals {
					namespace = data.coder_foundation.current.outputs["namespace"]
				}
				resource "null_resource" "example" {
					triggers = { namespace = local.namespace }
				}
				data "coder_workspace_tags" "tags" {
					tags = {
						"region" = var.region
						"zone"   = data.coder_parameter.zone.value
					}
				}`,
			},
			want: []string{},
		},
		{
			name: "OtherDataSource",
			files: map[string]string{
				"main.tf": `data "coder_workspace" "me" {}
				data "coder_workspace_tags" "tags" {
					tags = { "owner" = data.coder_workspace.me.owner }
				}`,
			},
			want: []string{},
		},
		{
			name: "ChildModuleNotInspected",
			files: map[string]string{
				"main.tf": `data "coder_workspace_tags" "tags" {
					tags = { "pool" = "static" }
				}`,
				"modules/child/main.tf": foundation + `data "coder_workspace_tags" "tags" {
					tags = { "pool" = data.coder_foundation.current.id }
				}`,
			},
			want: []string{},
		},
		{
			name: "UnparsableFile",
			files: map[string]string{
				"broken.tf": `this is { not hcl`,
				"main.tf": foundation + `data "coder_workspace_tags" "tags" {
					tags = { "pool" = data.coder_foundation.current.id }
				}`,
			},
			want: []string{"data.coder_foundation.current"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{}
			for name, content := range tc.files {
				fsys[name] = &fstest.MapFile{Data: []byte(content)}
			}
			got, err := tfparse.WorkspaceTagDataSourceReferences(fsys, "coder_foundation")
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
