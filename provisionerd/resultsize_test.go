package provisionerd_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	protobuf "google.golang.org/protobuf/proto"

	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// The daemon sends no result of more than 4 MiB for a job that is not a
// foundation build. It fails the job with the size.
func TestResultSize(t *testing.T) {
	t.Parallel()

	large := make([]byte, drpcsdk.MaxMessageSize)

	for _, tc := range []struct {
		name string
		// send has the daemon send a result of the job "job".
		send func(ctx context.Context, daemon *provisionerd.Server) (size int, err error)
		// wantCompleted is true when the result is sent and not failed.
		wantCompleted bool
		// wantFailed has the type of the failure that is sent in place of
		// a result that is too large.
		wantFailed *proto.FailedJob
		// wantUploaded is the size of the module files that are uploaded
		// apart from the result.
		wantUploaded int
	}{
		{
			name: "CompletedWorkspaceBuild",
			send: func(ctx context.Context, daemon *provisionerd.Server) (int, error) {
				completed := &proto.CompletedJob{JobId: "job", Type: &proto.CompletedJob_WorkspaceBuild_{
					WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{State: large},
				}}
				return protobuf.Size(completed), daemon.CompleteJob(ctx, completed)
			},
			wantFailed: &proto.FailedJob{Type: &proto.FailedJob_WorkspaceBuild_{WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{}}},
		},
		{
			name: "FailedWorkspaceBuild",
			send: func(ctx context.Context, daemon *provisionerd.Server) (int, error) {
				failed := &proto.FailedJob{JobId: "job", Error: "apply failed", Type: &proto.FailedJob_WorkspaceBuild_{
					WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{State: large},
				}}
				return protobuf.Size(failed), daemon.FailJob(ctx, failed)
			},
			wantFailed: &proto.FailedJob{Type: &proto.FailedJob_WorkspaceBuild_{WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{}}},
		},
		{
			name: "FailedTemplateImport",
			send: func(ctx context.Context, daemon *provisionerd.Server) (int, error) {
				failed := &proto.FailedJob{JobId: "job", Error: string(large), Type: &proto.FailedJob_TemplateImport_{
					TemplateImport: &proto.FailedJob_TemplateImport{},
				}}
				return protobuf.Size(failed), daemon.FailJob(ctx, failed)
			},
			wantFailed: &proto.FailedJob{Type: &proto.FailedJob_TemplateImport_{TemplateImport: &proto.FailedJob_TemplateImport{}}},
		},
		{
			name: "FailedTemplateDryRun",
			send: func(ctx context.Context, daemon *provisionerd.Server) (int, error) {
				failed := &proto.FailedJob{JobId: "job", Error: string(large), Type: &proto.FailedJob_TemplateDryRun_{
					TemplateDryRun: &proto.FailedJob_TemplateDryRun{},
				}}
				return protobuf.Size(failed), daemon.FailJob(ctx, failed)
			},
			wantFailed: &proto.FailedJob{Type: &proto.FailedJob_TemplateDryRun_{TemplateDryRun: &proto.FailedJob_TemplateDryRun{}}},
		},
		{
			name: "CompletedTemplateDryRun",
			send: func(ctx context.Context, daemon *provisionerd.Server) (int, error) {
				completed := &proto.CompletedJob{JobId: "job", Type: &proto.CompletedJob_TemplateDryRun_{
					TemplateDryRun: &proto.CompletedJob_TemplateDryRun{Resources: []*sdkproto.Resource{{Name: string(large)}}},
				}}
				return protobuf.Size(completed), daemon.CompleteJob(ctx, completed)
			},
			wantFailed: &proto.FailedJob{Type: &proto.FailedJob_TemplateDryRun_{TemplateDryRun: &proto.FailedJob_TemplateDryRun{}}},
		},
		{
			// The module files are not what makes this result too large.
			name: "CompletedTemplateImport",
			send: func(ctx context.Context, daemon *provisionerd.Server) (int, error) {
				completed := &proto.CompletedJob{JobId: "job", Type: &proto.CompletedJob_TemplateImport_{
					TemplateImport: &proto.CompletedJob_TemplateImport{Plan: large, ModuleFiles: []byte("module files")},
				}}
				return protobuf.Size(completed), daemon.CompleteJob(ctx, completed)
			},
			wantFailed: &proto.FailedJob{Type: &proto.FailedJob_TemplateImport_{TemplateImport: &proto.FailedJob_TemplateImport{}}},
		},
		{
			// The module files are what makes this result too large. They
			// are uploaded first, and the result is sent without them.
			name: "CompletedTemplateImportLargeModuleFiles",
			send: func(ctx context.Context, daemon *provisionerd.Server) (int, error) {
				completed := &proto.CompletedJob{JobId: "job", Type: &proto.CompletedJob_TemplateImport_{
					TemplateImport: &proto.CompletedJob_TemplateImport{ModuleFiles: large},
				}}
				return protobuf.Size(completed), daemon.CompleteJob(ctx, completed)
			},
			wantCompleted: true,
			wantUploaded:  len(large),
		},
		{
			name: "CompletedWorkspaceBuildThatFits",
			send: func(ctx context.Context, daemon *provisionerd.Server) (int, error) {
				completed := &proto.CompletedJob{JobId: "job", Type: &proto.CompletedJob_WorkspaceBuild_{
					WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{State: large[:len(large)-128]},
				}}
				return protobuf.Size(completed), daemon.CompleteJob(ctx, completed)
			},
			wantCompleted: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			done := make(chan struct{})
			t.Cleanup(func() { close(done) })
			var (
				mu        sync.Mutex
				completed []*proto.CompletedJob
				failed    []*proto.FailedJob
				uploaded  []byte
			)
			daemon := createProvisionerd(t, func(context.Context) (proto.DRPCProvisionerDaemonClient, error) {
				return createProvisionerDaemonClient(t, done, provisionerDaemonTestServer{
					completeJob: func(_ context.Context, job *proto.CompletedJob) (*proto.Empty, error) {
						mu.Lock()
						defer mu.Unlock()
						completed = append(completed, job)
						return &proto.Empty{}, nil
					},
					failJob: func(_ context.Context, job *proto.FailedJob) (*proto.Empty, error) {
						mu.Lock()
						defer mu.Unlock()
						failed = append(failed, job)
						return &proto.Empty{}, nil
					},
					uploadFile: func(stream proto.DRPCProvisionerDaemon_UploadFileStream) error {
						file, err := provisionersdk.HandleReceivingDataUpload(stream)
						if err != nil {
							return err
						}
						data, err := file.Complete()
						if err != nil {
							return err
						}
						mu.Lock()
						defer mu.Unlock()
						uploaded = data
						return stream.SendAndClose(&proto.Empty{})
					},
				}), nil
			}, provisionerd.LocalProvisioners{})

			size, err := tc.send(ctx, daemon)

			require.NoError(t, err)
			require.NoError(t, daemon.Close())
			mu.Lock()
			defer mu.Unlock()
			if tc.wantCompleted {
				require.Len(t, completed, 1)
				require.Empty(t, failed)
				require.Len(t, uploaded, tc.wantUploaded)
				require.Empty(t, completed[0].GetTemplateImport().GetModuleFiles())
				return
			}
			require.Empty(t, completed)
			require.Len(t, failed, 1)
			// The failure has the type of the result, and nothing of it.
			tc.wantFailed.JobId = "job"
			tc.wantFailed.Error = fmt.Sprintf("payload was too big: %d > %d", size, drpcsdk.MaxMessageSize)
			require.True(t, protobuf.Equal(tc.wantFailed, failed[0]), "the failure sent has the type %T", failed[0].GetType())
		})
	}
}
