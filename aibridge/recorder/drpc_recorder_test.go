package recorder_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/coderd/aibridged/proto"
)

// tokenUsageClient captures the token usage request a [recorder.DRPCRecorder]
// sends. Calling any other method panics on the nil embedded client.
type tokenUsageClient struct {
	proto.DRPCRecorderClient
	sent *proto.RecordTokenUsageRequest
}

func (c *tokenUsageClient) RecordTokenUsage(_ context.Context, in *proto.RecordTokenUsageRequest) (*proto.RecordTokenUsageResponse, error) {
	c.sent = in
	return &proto.RecordTokenUsageResponse{}, nil
}

// TestDRPCRecorderTokenUsageLeavesRecordUnchanged guards the record a caller
// passes to every recorder in the chain: merging extra token types into the
// sent metadata must not write them into the caller's metadata.
func TestDRPCRecorderTokenUsageLeavesRecordUnchanged(t *testing.T) {
	t.Parallel()

	client := &tokenUsageClient{}
	rec := recorder.NewDRPCRecorder(func(context.Context) (proto.DRPCRecorderClient, error) {
		return client, nil
	})
	metadata := recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"}

	err := rec.RecordTokenUsage(context.Background(), &recorder.TokenUsageRecord{
		InterceptionID:  "interception",
		Metadata:        metadata,
		ExtraTokenTypes: map[string]int64{"output_reasoning": 7},
		CreatedAt:       time.Now(),
	})
	require.NoError(t, err)

	require.Equal(t, recorder.Metadata{recorder.MetadataKeyServiceTier: "priority"}, metadata)
	require.NotNil(t, client.sent)
	require.Contains(t, client.sent.Metadata, recorder.MetadataKeyServiceTier)
	require.Contains(t, client.sent.Metadata, "output_reasoning")
	var reasoning structpb.Value
	require.NoError(t, client.sent.Metadata["output_reasoning"].UnmarshalTo(&reasoning))
	require.EqualValues(t, 7, reasoning.GetNumberValue())
}
