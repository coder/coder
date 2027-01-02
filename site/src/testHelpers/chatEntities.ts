import type {
	AdvisorConfig,
	AppPreviewSignInResponse,
	Chat,
	ChatAttachment,
	ChatAutomation,
	ChatContext,
	ChatContextResource,
	ChatCost,
	ChatDiffExternalAuth,
	ChatDiffStatus,
	ChatFileMetadata,
	ChatMessage,
	ChatQueuedMessage,
	MCPServerConfig,
	TemplateDraft,
	TemplateDraftFileDiff,
} from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockOrganization2,
	MockTemplateVersion,
	MockUserMember,
	MockUserOwner,
	MockWorkspace,
	MockWorkspaceAgent,
} from "./entities";

export const MOCK_TIMESTAMP = "2024-01-01T00:00:00Z";

export const MockChat: Chat = {
	id: "chat-1",
	organization_id: "test-org-id",
	owner_id: MockUserOwner.id,
	owner_username: MockUserOwner.username,
	owner_name: MockUserOwner.name,
	last_model_config_id: "model-config-1",
	title: "Agent",
	title_source: "generated",
	title_updated_at: MOCK_TIMESTAMP,
	status: "waiting",
	last_turn_summary: null,
	summary: null,
	created_at: MOCK_TIMESTAMP,
	updated_at: MOCK_TIMESTAMP,
	archived: false,
	shared: false,
	pin_order: 0,
	mcp_server_ids: [],
	labels: {},
	has_unread: false,
	client_type: "ui",
	children: [],
};

export const MockChatAutomation: ChatAutomation = {
	id: "daily-pr-review",
	organization_id: MockDefaultOrganization.id,
	owner_id: MockUserOwner.id,
	owner: {
		id: MockUserOwner.id,
		username: MockUserOwner.username,
		name: MockUserOwner.name,
		avatar_url: "",
	},
	name: "Daily PR review",
	kind: "schedule",
	enabled: true,
	target_mode: "existing_chat",
	target_chat_id: MockChat.id,
	target_chat: {
		id: MockChat.id,
		title: MockChat.title,
		archived: false,
	},
	created_by_chat_id: null,
	created_by_chat: null,
	new_chat_model_config_id: null,
	project_id: null,
	prompt:
		"Review open pull requests and summarize anything that needs attention.",
	schedule_cron: "*/5 * * * *",
	schedule_time_zone: "UTC",
	event: null,
	schedule_next_run_at: null,
	next_run_times: [],
	last_run: null,
	created_at: MOCK_TIMESTAMP,
	updated_at: MOCK_TIMESTAMP,
};

export const MockNewChatAutomation: ChatAutomation = {
	...MockChatAutomation,
	id: "release-notes",
	name: "Release notes",
	prompt: "Draft release notes from changes merged this week.",
	owner_id: MockUserMember.id,
	owner: {
		id: MockUserMember.id,
		username: MockUserMember.username,
		name: MockUserMember.name,
		avatar_url: "",
	},
	enabled: false,
	target_mode: "new_chat",
	target_chat_id: null,
	target_chat: null,
	new_chat_model_config_id: "model-config-1",
	schedule_cron: "0 9 * * 5",
};

export const MockSecondOrganizationAutomation: ChatAutomation = {
	...MockNewChatAutomation,
	organization_id: MockOrganization2.id,
};

export const MockEventChatAutomation: ChatAutomation = {
	...MockChatAutomation,
	id: "pr-opened",
	name: "PR opened",
	prompt: "Summarize new pull requests and highlight changes needing review.",
	kind: "mcp_event",
	schedule_cron: null,
	schedule_time_zone: null,
	event: {
		mcp_server_config_id: "mcp-server-1",
		event_name: "pull_request.opened",
		arguments: {},
		delivery: "webhook",
		state: "active",
	},
};

export const mockChatCost = (
	chatId: string,
	totalCostMicros = 0,
): ChatCost => ({
	chat_id: chatId,
	total_cost_micros: totalCostMicros,
	request_count: 3,
	unpriced_request_count: 0,
});

// Pinned workspace-context resources the prompt is built from.
const MockChatContextResources: ChatContextResource[] = [
	{
		source: "/home/coder/AGENTS.md",
		kind: "instruction_file",
		size_bytes: 248,
		status: "ok",
	},
	{
		source: "/home/coder/.coder/skills/deploy",
		kind: "skill",
		size_bytes: 96,
		status: "ok",
		skill_name: "deploy",
		skill_description: "Deploy the app to staging.",
	},
	{
		source: "/home/coder/.mcp.json",
		kind: "mcp_config",
		size_bytes: 184,
		status: "ok",
	},
	{
		source: "github",
		kind: "mcp_server",
		size_bytes: 512,
		status: "ok",
		tools: [
			{
				name: "search_issues",
				description: "Search issues and pull requests.",
			},
			{ name: "create_issue", description: "Open a new issue." },
		],
	},
	{
		// An invalid skill the agent rejected: surfaced as an issue with its
		// error rather than silently dropped.
		source: "/home/coder/test/.agents/skills/moo",
		kind: "skill",
		size_bytes: 356,
		status: "invalid",
		error: 'front-matter name "coder-review" does not match directory "moo"',
	},
];

export const MockChatContextClean: ChatContext = {
	dirty: false,
	resources: MockChatContextResources,
};

export const MockChatContextResourceFailures: ChatContext = {
	...MockChatContextClean,
	resources: [
		{
			source: "/home/coder/AGENTS.md",
			kind: "instruction_file",
			status: "unreadable",
			size_bytes: 0,
			error: "Permission denied reading AGENTS.md.",
		},
		{
			source: "/home/coder/skills/review",
			kind: "skill",
			status: "invalid",
			size_bytes: 0,
			error: "Skill is missing a description.",
		},
		{
			source: "/home/coder/.mcp.json",
			kind: "mcp_config",
			status: "invalid",
			size_bytes: 0,
			error: "Invalid MCP configuration.",
		},
		{
			source: "storybook",
			kind: "mcp_server",
			status: "unreadable",
			size_bytes: 0,
			error: "Failed to connect to MCP server.",
		},
		{
			source: "codex",
			kind: "acp_harness",
			status: "unreadable",
			size_bytes: 0,
			error: "Unable to start coding agent.",
		},
	],
};

/** A pinned context whose only resources are disconnected MCP servers. */
export const MockChatContextMCPServerFailures: ChatContext = {
	...MockChatContextClean,
	resources: ["storybook", "playwright", "github"].map<ChatContextResource>(
		(source) => ({
			source,
			kind: "mcp_server",
			status: "unreadable",
			size_bytes: 0,
			error: "Failed to connect to MCP server.",
		}),
	),
};

export const MockChatContextDirty: ChatContext = {
	dirty: true,
	dirty_since: "2024-01-02T00:00:00Z",
	resources: MockChatContextResources,
};

export const MockChatContextACPHarnesses: ChatContext = {
	dirty: false,
	resources: [
		{
			source: "claude-code",
			source_path: "/home/coder/.coder/acp",
			kind: "acp_harness",
			size_bytes: 120,
			status: "ok",
		},
		{
			source: "codex",
			source_path: "/home/coder/.coder/acp",
			kind: "acp_harness",
			size_bytes: 96,
			status: "ok",
		},
	],
};

export const MockChatContextACPHarnessIssue: ChatContext = {
	dirty: false,
	resources: [
		...(MockChatContextACPHarnesses.resources ?? []),
		{
			source: "broken",
			kind: "acp_harness",
			size_bytes: 0,
			status: "invalid",
			error: "cannot start harness",
		},
	],
};

export const MockAdvisorConfig: AdvisorConfig = {
	enabled: true,
	max_uses_per_run: 5,
	max_output_tokens: 2048,
};

export const MockMCPServerConfig: MCPServerConfig = {
	id: "mcp-1",
	organization_id: "00000000-0000-4000-8000-000000000001",
	display_name: "MCP Server",
	slug: "mcp-server",
	description: "",
	icon_url: "",
	transport: "streamable_http",
	url: "https://mcp.example.com/sse",
	auth_type: "none",
	has_oauth2_secret: false,
	has_api_key: false,
	has_custom_headers: false,
	has_signing_secret: false,
	tool_allow_list: [],
	tool_deny_list: [],
	availability: "default_on",
	enabled: true,
	model_intent: false,
	allow_in_plan_mode: false,
	forward_coder_headers: false,
	created_at: MOCK_TIMESTAMP,
	updated_at: MOCK_TIMESTAMP,
	auth_connected: false,
};

export const MockChatMessage: ChatMessage = {
	id: 1,
	chat_id: "chat-1",
	created_at: MOCK_TIMESTAMP,
	role: "user",
	content: [{ type: "text", text: "Hello" }],
};

/** A stored open_preview tool result for a port on MockWorkspaceAgent. */
export const MockOpenPreviewResult = {
	title: "Docs site",
	workspace_id: MockWorkspace.id,
	agent_name: MockWorkspaceAgent.name,
	port: 3000,
	preview_slug: "preview--3000",
};

/** The address of MockOpenPreviewResult's preview. */
export const MockPreviewAddressResponse: AppPreviewSignInResponse = {
	url: "https://preview--3000--a-workspace-agent--test-workspace--admin.apps.example.com/",
	origin:
		"https://preview--3000--a-workspace-agent--test-workspace--admin.apps.example.com",
	sandbox: "allow-scripts allow-same-origin allow-forms",
};

/** A sign-in response for MockOpenPreviewResult's preview. */
export const MockPreviewSignInResponse: AppPreviewSignInResponse = {
	url: "https://preview--3000--a-workspace-agent--test-workspace--admin.apps.example.com/?coder_preview_sign_in=token",
	origin:
		"https://preview--3000--a-workspace-agent--test-workspace--admin.apps.example.com",
	sandbox: "allow-scripts allow-same-origin allow-forms",
};

export const MockChatFileMetadata: ChatFileMetadata = {
	id: "chat-file-1",
	owner_id: MockUserOwner.id,
	organization_id: "test-org-id",
	name: "notes.txt",
	mime_type: "text/plain",
	size_bytes: 128,
	created_at: MOCK_TIMESTAMP,
};

export const MockChatAttachment: ChatAttachment = {
	message_id: MockChatMessage.id,
	part_index: 0,
	role: "user",
	file: {
		type: "file",
		media_type: MockChatFileMetadata.mime_type,
		name: MockChatFileMetadata.name,
		file_id: MockChatFileMetadata.id,
	},
};

export const MockChatCompactionMessage: ChatMessage = {
	...MockChatMessage,
	id: 3,
	role: "tool",
	content: [
		{
			type: "tool-result",
			tool_call_id: "summary-1",
			tool_name: "chat_summarized",
			result: {
				summary: "Compacted conversation",
				source: "manual",
				context_tokens: 90000,
				context_limit_tokens: 100000,
				estimated_context_tokens: 12000,
			},
		},
	],
};

export const MockChatQueuedMessage: ChatQueuedMessage = {
	id: 1,
	chat_id: "chat-1",
	content: [{ type: "text", text: "Queued message" }],
	busy_behavior: "queue",
	created_at: MOCK_TIMESTAMP,
};

export const MockChatQueuedMessageNotFoundError = {
	isAxiosError: true,
	status: 404,
	response: { status: 404, data: { message: "Queued message not found." } },
};

// Spread for variants, such as a merged PR or a branch without a PR
// yet.
export const MockChatDiffStatus: ChatDiffStatus = {
	chat_id: MockChat.id,
	remote_origin: "https://github.com/coder/coder",
	git_branch: "feat/example",
	url: "https://github.com/coder/coder/pull/123",
	pr_number: 123,
	pull_request_state: "open",
	pull_request_title: "fix: resolve race condition",
	pull_request_draft: false,
	changes_requested: false,
	additions: 1,
	deletions: 0,
	changed_files: 1,
};

export const MockChatDiffExternalAuth: ChatDiffExternalAuth = {
	provider_id: "github",
	display_name: "GitHub",
	display_icon: "/icon/github.svg",
	authenticate_url: "https://coder.example.com/external-auth/github",
};

export const MockChatQueuedMessageUnderEdit: ChatQueuedMessage = {
	...MockChatQueuedMessage,
	editing_since: MOCK_TIMESTAMP,
};

export const MockTemplateDraft: TemplateDraft = {
	chat_id: MockChat.id,
	template_id: "template-1",
	base_version_id: MockTemplateVersion.id,
	has_proposal: false,
	files_checked: false,
	hand_edited: false,
	template_changed: false,
	suggested_version_message: "",
	created_at: MockChat.created_at,
	updated_at: MockChat.updated_at,
};

export const MockTemplateDraftProposal: TemplateDraftFileDiff[] = [
	{
		path: "main.tf",
		status: "modified",
		before: 'resource "docker_volume" "home" {\n  name = "home"\n}\n',
		after:
			'data "coder_parameter" "disk_size" {\n  name    = "disk_size"\n  type    = "number"\n  default = 10\n}\n\nresource "docker_volume" "home" {\n  name = "home"\n}\n',
	},
	{
		path: "README.md",
		status: "added",
		before: "",
		after: "# Docker template\n",
	},
];

/** The files of a draft with MockTemplateDraftProposal applied. */
export const MockTemplateDraftFiles: Record<string, string> = {
	"main.tf": MockTemplateDraftProposal[0].after,
	"README.md": MockTemplateDraftProposal[1].after,
	"variables.tf": 'variable "region" {\n  type = string\n}\n',
};

/** The files of a draft with no proposal waiting. */
export const MockTemplateDraftAcceptedFiles: Record<string, string> = {
	"main.tf": MockTemplateDraftProposal[0].before,
	"variables.tf": 'variable "region" {\n  type = string\n}\n',
};
