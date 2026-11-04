package echo_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	protobuf "google.golang.org/protobuf/proto"

	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

func TestEcho(t *testing.T) {
	t.Parallel()

	workdir := t.TempDir()

	// Create an in-memory provisioner to communicate with.
	client, server := drpcsdk.MemTransportPipe()
	ctx, cancelFunc := context.WithCancel(context.Background())
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		cancelFunc()
	})
	go func() {
		err := echo.Serve(ctx, &provisionersdk.ServeOptions{
			Listener:      server,
			WorkDirectory: workdir,
		})
		assert.NoError(t, err)
	}()
	api := proto.NewDRPCProvisionerClient(client)

	t.Run("Parse", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(ctx, testutil.WaitShort)
		defer cancel()

		responses := []*proto.Response{
			{
				Type: &proto.Response_Log{
					Log: &proto.Log{
						Output: "log-output",
					},
				},
			},
			{
				Type: &proto.Response_Parse{
					Parse: &proto.ParseComplete{},
				},
			},
		}
		data, err := echo.Tar(&echo.Responses{
			Parse:         responses,
			ProvisionInit: echo.InitComplete,
		})
		require.NoError(t, err)
		client, err := api.Session(ctx)
		require.NoError(t, err)
		defer func() {
			err := client.Close()
			require.NoError(t, err)
		}()
		err = client.Send(&proto.Request{Type: &proto.Request_Config{Config: &proto.Config{}}})
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Init{Init: &proto.InitRequest{
			TemplateSourceArchive: data,
		}}})
		require.NoError(t, err)
		_, err = client.Recv()
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Parse{Parse: &proto.ParseRequest{}}})
		require.NoError(t, err)

		log, err := client.Recv()
		require.NoError(t, err)
		require.Equal(t, responses[0].GetLog().Output, log.GetLog().Output)
		complete, err := client.Recv()
		require.NoError(t, err)
		require.NotNil(t, complete)
	})

	t.Run("Provision", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(ctx, testutil.WaitShort)
		defer cancel()

		graphResponses := []*proto.Response{
			{
				Type: &proto.Response_Log{
					Log: &proto.Log{
						Level:  proto.LogLevel_INFO,
						Output: "log-output",
					},
				},
			},
			{
				Type: &proto.Response_Graph{
					Graph: &proto.GraphComplete{
						Resources: []*proto.Resource{{
							Name: "resource",
						}},
					},
				},
			},
		}

		data, err := echo.Tar(&echo.Responses{
			ProvisionGraph: graphResponses,
			ProvisionApply: echo.ApplyComplete,
			ProvisionPlan:  echo.PlanComplete,
			ProvisionInit:  echo.InitComplete,
		})
		require.NoError(t, err)
		client, err := api.Session(ctx)
		require.NoError(t, err)
		defer func() {
			err := client.Close()
			require.NoError(t, err)
		}()
		err = client.Send(&proto.Request{Type: &proto.Request_Config{Config: &proto.Config{}}})
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Init{Init: &proto.InitRequest{
			TemplateSourceArchive: data,
		}}})
		require.NoError(t, err)
		_, err = client.Recv()
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Plan{Plan: &proto.PlanRequest{}}})
		require.NoError(t, err)
		_, err = client.Recv()
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{}}})
		require.NoError(t, err)
		_, err = client.Recv()
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Graph{Graph: &proto.GraphRequest{
			Source: proto.GraphSource_SOURCE_STATE,
		}}})
		require.NoError(t, err)

		log, err := client.Recv()
		require.NoError(t, err)
		require.Equal(t, graphResponses[0].GetLog().Output, log.GetLog().Output)
		complete, err := client.Recv()
		require.NoError(t, err)
		require.Equal(t, graphResponses[1].GetGraph().Resources[0].Name,
			complete.GetGraph().Resources[0].Name)
	})

	t.Run("ProvisionStop", func(t *testing.T) {
		t.Parallel()

		// Stop responses should be returned when the workspace is being stopped.
		data, err := echo.Tar(&echo.Responses{
			ProvisionApply: echo.ApplyComplete,
			ProvisionPlan:  echo.PlanComplete,
			ProvisionGraph: graphCompleteResource("DEFAULT"),
			ProvisionGraphMap: map[proto.WorkspaceTransition][]*proto.Response{
				proto.WorkspaceTransition_STOP: graphCompleteResource("STOP"),
			},
		})
		require.NoError(t, err)

		client, err := api.Session(ctx)
		require.NoError(t, err)
		defer func() {
			err := client.Close()
			require.NoError(t, err)
		}()
		err = client.Send(&proto.Request{Type: &proto.Request_Config{Config: &proto.Config{}}})
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Init{Init: &proto.InitRequest{
			TemplateSourceArchive: data,
		}}})
		require.NoError(t, err)
		_, err = client.Recv()
		require.NoError(t, err)

		// Do stop.
		err = client.Send(&proto.Request{
			Type: &proto.Request_Plan{
				Plan: &proto.PlanRequest{
					Metadata: &proto.Metadata{
						WorkspaceTransition: proto.WorkspaceTransition_STOP,
					},
				},
			},
		})
		require.NoError(t, err)

		_, err = client.Recv()
		require.NoError(t, err)

		err = client.Send(&proto.Request{
			Type: &proto.Request_Graph{
				Graph: &proto.GraphRequest{
					Metadata: &proto.Metadata{
						WorkspaceTransition: proto.WorkspaceTransition_STOP,
					},
					Source: proto.GraphSource_SOURCE_STATE,
				},
			},
		})
		require.NoError(t, err)

		complete, err := client.Recv()
		require.NoError(t, err)
		require.Equal(t,
			"STOP",
			complete.GetGraph().Resources[0].Name,
		)

		// Do start.
		err = client.Send(&proto.Request{
			Type: &proto.Request_Graph{
				Graph: &proto.GraphRequest{
					Metadata: &proto.Metadata{
						WorkspaceTransition: proto.WorkspaceTransition_START,
					},
				},
			},
		})
		require.NoError(t, err)

		complete, err = client.Recv()
		require.NoError(t, err)
		require.Equal(t,
			"DEFAULT",
			complete.GetGraph().Resources[0].Name,
		)
	})

	t.Run("Foundation", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(ctx, testutil.WaitShort)
		defer cancel()

		summary := &proto.FoundationPlanSummary{
			ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
				{Address: "terraform_data.network", Actions: []string{"create"}},
			},
			OutputChanges: []*proto.FoundationPlanSummary_OutputChange{
				{Name: "network_id", Actions: []string{"create"}, AfterUnknown: true},
			},
		}
		outputs := []*proto.FoundationOutput{{
			Name:  "network_id",
			Value: []byte(`"net-1"`),
			Type:  []byte(`"string"`),
		}}
		data, err := echo.Tar(&echo.Responses{
			ProvisionPlan: []*proto.Response{{
				Type: &proto.Response_Plan{Plan: &proto.PlanComplete{
					FoundationPlanSummary: summary,
				}},
			}},
			ProvisionApplyMap: map[proto.WorkspaceTransition][]*proto.Response{
				// A successful apply defaults to authoritative state.
				proto.WorkspaceTransition_START: {{
					Type: &proto.Response_Apply{Apply: &proto.ApplyComplete{
						State:             []byte("state"),
						FoundationOutputs: outputs,
					}},
				}},
				// A failed apply keeps the configured value.
				proto.WorkspaceTransition_STOP: {{
					Type: &proto.Response_Apply{Apply: &proto.ApplyComplete{
						State:                []byte("checkpoint"),
						Error:                "failed!",
						StateIsAuthoritative: true,
					}},
				}},
				proto.WorkspaceTransition_DESTROY: {{
					Type: &proto.Response_Apply{Apply: &proto.ApplyComplete{
						Error: "failed!",
					}},
				}},
			},
		})
		require.NoError(t, err)

		client, err := api.Session(ctx)
		require.NoError(t, err)
		defer func() {
			err := client.Close()
			require.NoError(t, err)
		}()
		err = client.Send(&proto.Request{Type: &proto.Request_Config{Config: &proto.Config{}}})
		require.NoError(t, err)
		err = client.Send(&proto.Request{Type: &proto.Request_Init{Init: &proto.InitRequest{
			TemplateSourceArchive: data,
		}}})
		require.NoError(t, err)
		_, err = client.Recv()
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Plan{Plan: &proto.PlanRequest{}}})
		require.NoError(t, err)
		resp, err := client.Recv()
		require.NoError(t, err)
		require.True(t, protobuf.Equal(summary, resp.GetPlan().GetFoundationPlanSummary()))

		apply := func(transition proto.WorkspaceTransition) *proto.ApplyComplete {
			err := client.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{
				Metadata: &proto.Metadata{WorkspaceTransition: transition},
			}}})
			require.NoError(t, err)
			resp, err := client.Recv()
			require.NoError(t, err)
			complete := resp.GetApply()
			require.NotNil(t, complete)
			return complete
		}

		started := apply(proto.WorkspaceTransition_START)
		require.Empty(t, started.GetError())
		require.True(t, started.GetStateIsAuthoritative())
		require.Len(t, started.GetFoundationOutputs(), 1)
		require.True(t, protobuf.Equal(outputs[0], started.GetFoundationOutputs()[0]))

		stopped := apply(proto.WorkspaceTransition_STOP)
		require.Equal(t, "failed!", stopped.GetError())
		require.Equal(t, []byte("checkpoint"), stopped.GetState())
		require.True(t, stopped.GetStateIsAuthoritative())

		destroyed := apply(proto.WorkspaceTransition_DESTROY)
		require.Equal(t, "failed!", destroyed.GetError())
		require.False(t, destroyed.GetStateIsAuthoritative())
	})

	t.Run("ProvisionWithLogLevel", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(ctx, testutil.WaitShort)
		defer cancel()

		responses := []*proto.Response{{
			Type: &proto.Response_Log{
				Log: &proto.Log{
					Level:  proto.LogLevel_TRACE,
					Output: "log-output-trace",
				},
			},
		}, {
			Type: &proto.Response_Log{
				Log: &proto.Log{
					Level:  proto.LogLevel_INFO,
					Output: "log-output-info",
				},
			},
		}, {
			Type: &proto.Response_Graph{
				Graph: &proto.GraphComplete{
					Resources: []*proto.Resource{{
						Name: "resource",
					}},
				},
			},
		}}
		data, err := echo.Tar(&echo.Responses{
			ProvisionPlan:  echo.PlanComplete,
			ProvisionApply: echo.ApplyComplete,
			ProvisionInit:  echo.InitComplete,
			ProvisionGraph: responses,
		})
		require.NoError(t, err)
		client, err := api.Session(ctx)
		require.NoError(t, err)
		defer func() {
			err := client.Close()
			require.NoError(t, err)
		}()
		err = client.Send(&proto.Request{Type: &proto.Request_Config{Config: &proto.Config{
			ProvisionerLogLevel: "debug",
		}}})
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Init{Init: &proto.InitRequest{
			TemplateSourceArchive: data,
		}}})
		require.NoError(t, err)
		_, err = client.Recv()
		require.NoError(t, err)

		// Plan is required before apply
		err = client.Send(&proto.Request{Type: &proto.Request_Plan{Plan: &proto.PlanRequest{}}})
		require.NoError(t, err)
		complete, err := client.Recv()
		require.NoError(t, err)
		require.NotNil(t, complete.GetPlan())

		err = client.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{}}})
		require.NoError(t, err)
		_, err = client.Recv()
		require.NoError(t, err)

		err = client.Send(&proto.Request{Type: &proto.Request_Graph{Graph: &proto.GraphRequest{
			Source: proto.GraphSource_SOURCE_STATE,
		}}})
		require.NoError(t, err)

		log, err := client.Recv()
		require.NoError(t, err)
		// Skip responses[0] as it's trace level
		require.Equal(t, responses[1].GetLog().Output, log.GetLog().Output)
		complete, err = client.Recv()
		require.NoError(t, err)
		require.Equal(t, responses[2].GetGraph().Resources[0].Name,
			complete.GetGraph().Resources[0].Name)
	})
}

func graphCompleteResource(name string) []*proto.Response {
	return []*proto.Response{{
		Type: &proto.Response_Graph{
			Graph: &proto.GraphComplete{
				Resources: []*proto.Resource{{
					Name: name,
				}},
			},
		},
	}}
}
