package agentsdk_test

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/codersdk/agentsdk"
)

func TestValidateContextResource(t *testing.T) {
	t.Parallel()

	skill := func() *agentproto.ContextResource {
		return &agentproto.ContextResource{
			Source: "/skills/example",
			Status: agentproto.ContextResource_INVALID,
			Body:   &agentproto.ContextResource_Skill{},
		}
	}

	longPath := skill()
	longPath.SourcePath = new(strings.Repeat("p", agentsdk.MaxContextSourceBytes+1))
	longError := skill()
	longError.Error = strings.Repeat("e", agentsdk.MaxContextErrorBytes+1)
	overflow := skill()
	overflow.SizeBytes = math.MaxInt64 + 1

	for name, tc := range map[string]struct {
		resource *agentproto.ContextResource
		wantErr  string
	}{
		"Valid":              {resource: skill()},
		"Nil":                {wantErr: "skill is nil"},
		"SourcePathTooLong":  {resource: longPath, wantErr: "source path"},
		"ErrorTooLong":       {resource: longError, wantErr: "error is"},
		"SizeOverflowsInt64": {resource: overflow, wantErr: "int64 range"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := agentsdk.ValidateContextResource(tc.resource, "skill")
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}

	t.Run("UnknownStatus", func(t *testing.T) {
		t.Parallel()

		resource := skill()
		resource.Status = agentproto.ContextResource_Status(99)
		resource.Body = &agentproto.ContextResource_Skill{Skill: &agentproto.SkillMetaBody{Name: "example"}}

		body, err := agentsdk.ValidateContextResource(resource, "skill")
		require.ErrorContains(t, err, "unknown status")
		require.JSONEq(t, `{"name":"example"}`, string(body))
	})
}

// TestPluginBodyHasKnownFields fails when PluginBody gains a field. The
// stored plugin row body copies the scalar fields one by one and leaves out
// the nested lists, so a new field is dropped until the copy handles it.
func TestPluginBodyHasKnownFields(t *testing.T) {
	t.Parallel()

	fields := (&agentproto.PluginBody{}).ProtoReflect().Descriptor().Fields()
	var names []string
	for i := range fields.Len() {
		names = append(names, string(fields.Get(i).Name()))
	}
	require.ElementsMatch(t, []string{"name", "version", "description", "skills", "mcp_servers"}, names,
		"update the plugin case in marshalContextResourceBody to store or drop the new field")
}
