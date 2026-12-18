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

	for name, invalidate := range map[string]func(*agentproto.ContextResource){
		"SourcePathTooLong": func(r *agentproto.ContextResource) {
			r.SourcePath = new(strings.Repeat("p", agentsdk.MaxContextSourceBytes+1))
		},
		"ErrorTooLong": func(r *agentproto.ContextResource) {
			r.Error = strings.Repeat("e", agentsdk.MaxContextErrorBytes+1)
		},
		"SizeOverflowsInt64": func(r *agentproto.ContextResource) {
			r.SizeBytes = math.MaxInt64 + 1
		},
		"UnknownStatus": func(r *agentproto.ContextResource) {
			r.Status = agentproto.ContextResource_Status(99)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := &agentproto.ContextResource{
				Source: "/skills/example",
				Status: agentproto.ContextResource_INVALID,
				Body:   &agentproto.ContextResource_Skill{},
			}
			invalidate(r)
			_, err := agentsdk.ValidateContextResource(r, "skill")
			require.Error(t, err)
		})
	}
}
