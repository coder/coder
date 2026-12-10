package chatd_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
)

func countMessagesContaining(req *chattest.OpenAIRequest, text string) int {
	n := 0
	for _, msg := range req.Messages {
		if strings.Contains(msg.Content, text) {
			n++
		}
	}
	return n
}

// TestProjectMemoryIndexKeepsPromptPrefixStable drives a project chat through
// a memory write and a second turn, and checks that the memory index reaches
// the model as appended history while tool definitions and earlier messages,
// the provider's cached prefix, stay byte-identical.
func TestProjectMemoryIndexKeepsPromptPrefixStable(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		requests []*chattest.OpenAIRequest
	)
	env := newChatEnv(t, withOpenAI(func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		mu.Lock()
		requests = append(requests, req)
		n := len(requests)
		mu.Unlock()
		if n == 1 {
			return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(openAIToolCallSpec{
				id:   "call_save",
				name: chattool.SaveMemoryToolName,
				args: `{"name":"deploy-day","description":"Deploys happen on Tuesdays","body":"The team deploys every Tuesday."}`,
			}))
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("ok")...)
	}))
	project := dbgen.ChatProject(t, env.db, database.ChatProject{
		OrganizationID: env.org.ID,
		OwnerID:        env.user.ID,
		Name:           "platform",
	})
	dbgen.ChatProjectMemory(t, env.db, database.ChatProjectMemory{
		ProjectID:      project.ID,
		OrganizationID: env.org.ID,
		CreatedBy:      env.user.ID,
		Name:           "release-owner",
		Description:    "Alice owns releases",
		Body:           "Alice owns releases.",
	})

	chat := env.createChat("remember deploy day", func(o *chatd.CreateOptions) {
		o.ProjectID = uuid.NullUUID{UUID: project.ID, Valid: true}
		o.Title = "memory-index"
	})
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	env.sendMessage(chat.ID, "what do you know?")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, requests, 3, "save step, answer step, second turn")

	snapshot := chattool.FormatMemoryIndexSnapshot([]chattool.MemoryIndexEntry{{Name: "release-owner", Description: "Alice owns releases"}})
	update := chattool.FormatMemoryIndexUpdate([]chattool.MemoryIndexEntry{{Name: "deploy-day", Description: "Deploys happen on Tuesdays"}}, nil)

	for i, req := range requests {
		require.Equal(t, 1, countMessagesContaining(req, snapshot), "request %d carries the turn-one snapshot once", i)
		// Tool definitions lead the cached prefix and must not change when a
		// memory is written.
		require.Equal(t, requests[0].Tools, req.Tools, "request %d tools", i)
		// Every earlier message is replayed unchanged.
		prev := requests[max(i-1, 0)]
		require.GreaterOrEqual(t, len(req.Messages), len(prev.Messages))
		require.Equal(t, prev.Messages, req.Messages[:len(prev.Messages)], "request %d history prefix", i)
	}
	// The write in turn one reaches the model at the start of turn two, not
	// mid-turn.
	require.Zero(t, countMessagesContaining(requests[1], update))
	require.Equal(t, 1, countMessagesContaining(requests[2], update))

	promptRows := env.promptMessages(chat.ID)
	var indexRows int
	for _, msg := range promptRows {
		if msg.Visibility == database.ChatMessageVisibilityModel && msg.Role == database.ChatMessageRoleUser {
			indexRows++
		}
	}
	require.Equal(t, 2, indexRows, "one snapshot and one update")
}

// TestMovedChatUsesNewProject moves a chat between two turns and checks that
// the next turn uses the instructions and the memory of the chat's new
// project, or of no project once the chat leaves its project.
func TestMovedChatUsesNewProject(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// toBilling moves the chat to Billing instead of out of any project.
		toBilling bool
		// want are texts that appear once in the second turn's request.
		want []string
	}{
		{
			name:      "ToProject",
			toBilling: true,
			// The model saw the Platform index in turn one, so turn two adds
			// the Billing memories and removes the Platform ones.
			want: []string{
				`in the project "Billing"`,
				"Write all dates in ISO 8601.",
				chattool.FormatMemoryIndexUpdate(
					[]chattool.MemoryIndexEntry{{Name: "invoice-format", Description: "Invoices use ISO dates"}},
					[]string{"deploy-day"},
				),
			},
		},
		{
			name: "OutOfProject",
			want: []string{chattool.FormatMemoryIndexUpdate(nil, []string{"deploy-day"})},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var (
				mu       sync.Mutex
				requests []*chattest.OpenAIRequest
			)
			env := newChatEnv(t, withOpenAI(func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				mu.Lock()
				requests = append(requests, req)
				mu.Unlock()
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("ok")...)
			}))
			platform := dbgen.ChatProject(t, env.db, database.ChatProject{
				OrganizationID: env.org.ID,
				OwnerID:        env.user.ID,
				Name:           "Platform",
			})
			billing := dbgen.ChatProject(t, env.db, database.ChatProject{
				OrganizationID: env.org.ID,
				OwnerID:        env.user.ID,
				Name:           "Billing",
			})
			_, err := env.db.UpsertChatProjectInstructions(env.ctx, database.UpsertChatProjectInstructionsParams{
				ProjectID:    billing.ID,
				Instructions: "Write all dates in ISO 8601.",
				UpdatedBy:    env.user.ID,
			})
			require.NoError(t, err)
			dbgen.ChatProjectMemory(t, env.db, database.ChatProjectMemory{
				ProjectID:      platform.ID,
				OrganizationID: env.org.ID,
				CreatedBy:      env.user.ID,
				Name:           "deploy-day",
				Description:    "Deploys happen on Tuesdays",
				Body:           "The team deploys every Tuesday.",
			})
			dbgen.ChatProjectMemory(t, env.db, database.ChatProjectMemory{
				ProjectID:      billing.ID,
				OrganizationID: env.org.ID,
				CreatedBy:      env.user.ID,
				Name:           "invoice-format",
				Description:    "Invoices use ISO dates",
				Body:           "Invoices use ISO 8601 dates.",
			})

			chat := env.createChat("hi", func(o *chatd.CreateOptions) {
				o.ProjectID = uuid.NullUUID{UUID: platform.ID, Valid: true}
				o.Title = "moved"
			})
			env.waitStatus(chat.ID, database.ChatStatusWaiting)

			target := uuid.NullUUID{}
			if tc.toBilling {
				target = uuid.NullUUID{UUID: billing.ID, Valid: true}
			}
			require.NoError(t, env.server.MoveChatToProject(env.ctx, chat, target))
			env.sendMessage(chat.ID, "what do you know?")
			env.waitStatus(chat.ID, database.ChatStatusWaiting)

			mu.Lock()
			defer mu.Unlock()
			require.Len(t, requests, 2, "one request per turn")
			last := requests[1]
			require.Zero(t, countMessagesContaining(last, `in the project "Platform"`))
			for _, text := range tc.want {
				require.Equal(t, 1, countMessagesContaining(last, text), text)
			}
		})
	}
}
