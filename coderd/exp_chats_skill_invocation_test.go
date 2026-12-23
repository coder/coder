package coderd_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestChatSkillInvocation(t *testing.T) {
	t.Parallel()

	client, db := newChatClientWithDatabase(t, withChatWorkerDisabled)
	firstUser := coderdtest.CreateFirstUser(t, client.Client)
	_ = createChatModel(t, client)
	ctx := testutil.Context(t, testutil.WaitLong)
	_, err := client.CreateUserSkill(ctx, codersdk.Me, codersdk.CreateSkillRequest{
		Content: "---\nname: notes\ndescription: Notes\n---\n\nTake notes.\n",
	})
	require.NoError(t, err)

	notes := codersdk.ChatInputPart{Type: codersdk.ChatInputPartTypeSkillInvocation, SkillSource: codersdk.ChatSkillSourcePersonal, SkillName: "notes"}
	unknown := codersdk.ChatInputPart{Type: codersdk.ChatInputPartTypeSkillInvocation, SkillSource: "team", SkillName: "review"}
	for _, tt := range []struct {
		name   string
		part   codersdk.ChatInputPart
		detail string
	}{
		{
			name:   "UnknownSource",
			part:   unknown,
			detail: `content[0].skill_source "team" is not supported.`,
		},
		{
			name:   "InvalidName",
			part:   codersdk.ChatInputPart{Type: codersdk.ChatInputPartTypeSkillInvocation, SkillSource: codersdk.ChatSkillSourcePersonal, SkillName: "Bad_Name"},
			detail: "content[0].skill_name must be a kebab-case skill name.",
		},
	} {
		_, err := client.CreateChat(ctx, codersdk.CreateChatRequest{
			OrganizationID: firstUser.OrganizationID,
			Content:        []codersdk.ChatInputPart{tt.part},
		})
		sdkErr := requireSDKError(t, err, http.StatusBadRequest)
		require.Equal(t, "Invalid input part.", sdkErr.Message, tt.name)
		require.Equal(t, tt.detail, sdkErr.Detail, tt.name)
	}

	tooMany := slices.Repeat([]codersdk.ChatInputPart{notes}, chatd.MaxSkillInvocationsPerMessage+1)
	_, err = client.CreateChat(ctx, codersdk.CreateChatRequest{OrganizationID: firstUser.OrganizationID, Content: tooMany})
	tooManyErr := requireSDKError(t, err, http.StatusBadRequest)
	require.Equal(t, "Too many skill invocations.", tooManyErr.Message)
	require.Equal(t, "content can invoke at most 8 skills.", tooManyErr.Detail)

	// The body is stored with the message but never returned by the API.
	chat, err := client.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: firstUser.OrganizationID,
		Content: []codersdk.ChatInputPart{
			notes,
			{Type: codersdk.ChatInputPartTypeText, Text: "go"},
		},
	})
	require.NoError(t, err)
	messages, err := db.GetChatMessagesByChatID(dbauthz.AsSystemRestricted(ctx), database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
	require.NoError(t, err)
	userMessage := findUserMessage(t, messages)
	stored, err := chatprompt.ParseContent(userMessage)
	require.NoError(t, err)
	require.Equal(t, codersdk.ChatMessagePartTypeSkillInvocation, stored[0].Type)
	require.Equal(t, "Take notes.", stored[0].SkillBody)

	response, err := client.GetChatMessages(ctx, chat.ID, nil)
	require.NoError(t, err)
	var returned []codersdk.ChatMessagePart
	for _, message := range response.Messages {
		for _, part := range message.Content {
			if part.Type == codersdk.ChatMessagePartTypeSkillInvocation {
				returned = append(returned, part)
			}
		}
	}
	require.Equal(t, []codersdk.ChatMessagePart{
		codersdk.ChatMessageSkillInvocation(codersdk.ChatSkillSourcePersonal, "notes"),
	}, returned)

	sent, err := client.CreateChatMessage(ctx, chat.ID, codersdk.CreateChatMessageRequest{
		Content:      []codersdk.ChatInputPart{notes},
		BusyBehavior: codersdk.ChatBusyBehaviorQueue,
	})
	require.NoError(t, err)
	require.NotNil(t, sent.QueuedMessage)
	queuedID := sent.QueuedMessage.ID

	require.NoError(t, client.DeleteUserSkill(ctx, codersdk.Me, "notes"))
	_, err = client.CreateUserSkill(ctx, codersdk.Me, codersdk.CreateSkillRequest{
		Content: "---\nname: review\ndescription: Review\n---\n\nReview the changes.\n",
	})
	require.NoError(t, err)

	_, err = client.CreateChatMessage(ctx, chat.ID, codersdk.CreateChatMessageRequest{Content: []codersdk.ChatInputPart{notes}})
	sdkErr := requireSDKError(t, err, http.StatusBadRequest)
	require.Equal(t, "Skill personal/notes is not available.", sdkErr.Message)
	_, err = client.CreateChatMessage(ctx, chat.ID, codersdk.CreateChatMessageRequest{Content: []codersdk.ChatInputPart{unknown}})
	sdkErr = requireSDKError(t, err, http.StatusBadRequest)
	require.Equal(t, `content[0].skill_source "team" is not supported.`, sdkErr.Detail)

	// The unknown source must not resolve to the personal skill of the same name.
	content := []codersdk.ChatInputPart{
		notes,
		{Type: codersdk.ChatInputPartTypeText, Text: "edited"},
		unknown,
		{Type: codersdk.ChatInputPartTypeSkillInvocation, SkillSource: codersdk.ChatSkillSourcePersonal, SkillName: "review"},
	}
	want := []codersdk.ChatMessagePart{
		codersdk.ChatMessageText("/notes"),
		codersdk.ChatMessageText("edited"),
		codersdk.ChatMessageText("/review"),
		codersdk.ChatMessageSkillInvocation(codersdk.ChatSkillSourcePersonal, "review"),
	}

	require.NoError(t, client.EditChatQueuedMessage(ctx, chat.ID, queuedID, codersdk.EditChatQueuedMessageRequest{Content: content}))
	row, err := db.GetChatQueuedMessageByID(dbauthz.AsSystemRestricted(ctx), database.GetChatQueuedMessageByIDParams{ID: queuedID, ChatID: chat.ID})
	require.NoError(t, err)
	var queuedParts []codersdk.ChatMessagePart
	require.NoError(t, json.Unmarshal(row.Content, &queuedParts))
	wantQueued := slices.Clone(want)
	wantQueued[3].SkillBody = "Review the changes."
	require.Equal(t, wantQueued, queuedParts)

	edited, err := client.EditChatMessage(ctx, chat.ID, userMessage.ID, codersdk.EditChatMessageRequest{Content: content})
	require.NoError(t, err)
	require.Equal(t, want, edited.Message.Content)
}
