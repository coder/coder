package chattool_test

import (
	"context"
	"net/http"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
)

func sharedPlanPathResolvedMessage(requestedPath, planPath string) string {
	return "the plan path " + requestedPath +
		" is no longer supported at the home root; use the chat-specific plan path: " + planPath
}

func planPathVerificationMessage(requestedPath string) string {
	return "the plan path " + requestedPath +
		" could not be verified because the workspace is currently unavailable to resolve the chat-specific plan path, try again shortly"
}

func editFilesBatchRejectedMessage(message string) string {
	return message + "; no files in this batch were applied"
}

func relativePlanPathMessage() string {
	return "plan files must use absolute paths; use the chat-specific absolute plan path"
}

type planPathToolSpec struct {
	toolName            string
	hasResolvePath      bool
	skipPlanTurnGeneric bool
	skipNonShared       bool
	wrapBatchErr        func(string) string
	makeTool            func(getConn func(context.Context) (workspacesdk.AgentConn, error), resolve func(context.Context) (string, string, error), isPlanTurn bool) fantasy.AgentTool
	makeInput           func(path string) string
	expectSuccess       func(conn *agentconnmock.MockAgentConn, path string)
	assertSuccess       func(t *testing.T, resp fantasy.ToolResponse)
}

func runPlanPathContractTests(t *testing.T, spec planPathToolSpec) {
	t.Helper()
	wrap := func(msg string) string {
		if spec.wrapBatchErr != nil {
			return spec.wrapBatchErr(msg)
		}
		return msg
	}
	const planPath = "/home/coder/.coder/plans/PLAN-test-uuid.md"
	const perChatPath = "/home/coder/.coder/plans/PLAN-123e4567-e89b-12d3-a456-426614174000.md"

	if !spec.skipPlanTurnGeneric {
		t.Run("PlanTurnRejectsNonPlanPath", func(t *testing.T) {
			t.Parallel()
			connCalled := false
			tool := spec.makeTool(
				func(context.Context) (workspacesdk.AgentConn, error) { connCalled = true; return newMockConn(t), nil },
				func(context.Context) (string, string, error) { return planPath, "/home/coder", nil },
				true,
			)
			resp := runTool(t, tool, spec.toolName, spec.makeInput("/home/coder/README.md"))
			assert.True(t, resp.IsError)
			assert.Equal(t, "during plan turns, "+spec.toolName+" is restricted to "+planPath, resp.Content)
			assert.False(t, connCalled)
		})

		t.Run("PlanTurnAllowsResolvedPlanPath", func(t *testing.T) {
			t.Parallel()
			conn := newMockConn(t)
			if spec.hasResolvePath {
				conn.EXPECT().ResolvePath(gomock.Any(), planPath).Return(planPath, nil)
			}
			spec.expectSuccess(conn, planPath)
			resolveCalls := 0
			tool := spec.makeTool(
				func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
				func(context.Context) (string, string, error) { resolveCalls++; return planPath, "/home/coder", nil },
				true,
			)
			resp := runTool(t, tool, spec.toolName, spec.makeInput(planPath))
			assert.False(t, resp.IsError, resp.Content)
			assert.Equal(t, 1, resolveCalls)
			if spec.assertSuccess != nil {
				spec.assertSuccess(t, resp)
			}
		})
	}

	if spec.hasResolvePath {
		t.Run("PlanTurnRejectsPlanPathNotResolvingToItself", func(t *testing.T) {
			t.Parallel()
			notFound := codersdk.NewError(http.StatusNotFound, codersdk.Response{Message: "Route not found."})
			internal := codersdk.NewError(http.StatusInternalServerError, codersdk.Response{Message: "Internal error."})
			for _, tc := range []struct {
				name, resolved, want string
				err                  error
			}{
				{"Symlinked", "/home/coder/README.md", "the chat-specific plan path " + planPath + " resolves to /home/coder/README.md; symlinked plan paths are not allowed during plan turns", nil},
				{"ResolvePathNotFound", "", "resolve plan path: " + notFound.Error(), notFound},
				{"ResolvePathError", "", "resolve plan path: " + internal.Error(), internal},
				{"ResolvePathTransportError", "", "resolve plan path: do request: connection refused", xerrors.New("do request: connection refused")},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					conn := newMockConn(t)
					conn.EXPECT().ResolvePath(gomock.Any(), planPath).Return(tc.resolved, tc.err)
					tool := spec.makeTool(
						func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
						func(context.Context) (string, string, error) { return planPath, "/home/coder", nil },
						true,
					)
					resp := runTool(t, tool, spec.toolName, spec.makeInput(planPath))
					assert.True(t, resp.IsError)
					assert.Equal(t, tc.want, resp.Content)
				})
			}
		})
	}

	t.Run("RejectsHomeRootPlanVariants", func(t *testing.T) {
		t.Parallel()
		for _, requested := range []string{chattool.LegacySharedPlanPath, "/home/coder/plan.md", "/home/coder/Plan.md"} {
			conn := newMockConn(t)
			tool := spec.makeTool(
				func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
				func(context.Context) (string, string, error) {
					return "/home/coder/.coder/plans/PLAN-chat.md", "/home/coder", nil
				},
				false,
			)
			resp := runTool(t, tool, spec.toolName, spec.makeInput(requested))
			assert.True(t, resp.IsError, requested)
			assert.Equal(t, wrap(sharedPlanPathResolvedMessage(requested, "/home/coder/.coder/plans/PLAN-chat.md")), resp.Content)
		}
	})

	t.Run("RejectsRelativePlanPaths", func(t *testing.T) {
		t.Parallel()
		for _, requested := range []string{"plan.md", "./plan.md"} {
			conn := newMockConn(t)
			resolveCalled := false
			tool := spec.makeTool(
				func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
				func(context.Context) (string, string, error) {
					resolveCalled = true
					return "/home/coder/.coder/plans/PLAN-chat.md", "/home/coder", nil
				},
				false,
			)
			resp := runTool(t, tool, spec.toolName, spec.makeInput(requested))
			assert.True(t, resp.IsError, requested)
			assert.False(t, resolveCalled)
			assert.Equal(t, wrap(relativePlanPathMessage()), resp.Content)
		}
	})

	t.Run("RejectsSharedPlanPathWhenResolverFails", func(t *testing.T) {
		t.Parallel()
		conn := newMockConn(t)
		tool := spec.makeTool(
			func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
			func(context.Context) (string, string, error) { return "", "", xerrors.New("workspace unavailable") },
			false,
		)
		resp := runTool(t, tool, spec.toolName, spec.makeInput("/home/coder/plan.md"))
		assert.True(t, resp.IsError)
		assert.Equal(t, wrap(planPathVerificationMessage("/home/coder/plan.md")), resp.Content)
	})

	t.Run("AllowsValidPlanPaths", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			path        string
			resolve     func(context.Context) (string, string, error)
			wantResolve bool
		}{
			{
				name: "PerChatPlanPath",
				path: perChatPath,
				resolve: func(context.Context) (string, string, error) {
					return perChatPath, "/home/coder", nil
				},
			},
			{
				name: "NestedWhenResolverFails",
				path: "/home/coder/myproject/plan.md",
				resolve: func(context.Context) (string, string, error) {
					return "", "", xerrors.New("workspace unavailable")
				},
				wantResolve: true,
			},
			{
				name: "NestedUnderHome",
				path: "/home/coder/myproject/plan.md",
				resolve: func(context.Context) (string, string, error) {
					return "/home/coder/.coder/plans/PLAN-chat.md", "/home/coder", nil
				},
				wantResolve: true,
			},
			{
				name: "SharedWhenResolverNil",
				path: chattool.LegacySharedPlanPath,
			},
		}
		if !spec.skipNonShared {
			cases = append(cases, struct {
				name        string
				path        string
				resolve     func(context.Context) (string, string, error)
				wantResolve bool
			}{
				name: "NonSharedPath",
				path: "/home/dev/my-plan.md",
				resolve: func(context.Context) (string, string, error) {
					return "", "", xerrors.New("should not be called")
				},
			})
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				spec.expectSuccess(conn, tc.path)
				resolveCalled := false
				var resolveFn func(context.Context) (string, string, error)
				if tc.resolve != nil {
					resolveFn = func(ctx context.Context) (string, string, error) {
						resolveCalled = true
						return tc.resolve(ctx)
					}
				}
				tool := spec.makeTool(func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil }, resolveFn, false)
				resp := runTool(t, tool, spec.toolName, spec.makeInput(tc.path))
				assert.False(t, resp.IsError, resp.Content)
				assert.Equal(t, tc.wantResolve, resolveCalled)
			})
		}
	})
}
