import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import {
	MockTemplateDraft,
	MockTemplateDraftProposal,
} from "#/testHelpers/chatEntities";
import { mockApiError } from "#/testHelpers/entities";
import { TemplateAIEditPageView } from "./TemplateAIEditPageView";
import type { TranscriptEntry } from "./templateSession";

const mockPrompt: TranscriptEntry = {
	key: "1-0",
	kind: "user",
	text: "Add a parameter for the disk size.",
};

const meta: Meta<typeof TemplateAIEditPageView> = {
	title: "pages/TemplateAIEditPage/TemplateAIEditPageView",
	component: TemplateAIEditPageView,
	args: {
		templateName: "Docker",
		templateLink: "/templates/docker",
		isLoading: false,
		loadError: undefined,
		isUnavailable: false,
		notReady: undefined,
		accessLost: false,
		baseChanged: false,
		draft: undefined,
		transcript: [],
		hasOlderMessages: false,
		isBusy: false,
		checkProgress: { failedChecks: 0, stopped: false, lastError: "" },
		chatError: undefined,
		proposal: [],
		isSending: false,
		isResolving: false,
		isStartingCheck: false,
		isPublishing: false,
		actionError: undefined,
		publishError: undefined,
		onSend: fn(),
		onAccept: fn(),
		onReject: fn(),
		onCheck: fn(),
		onOpenPublish: fn(),
		onPublish: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof TemplateAIEditPageView>;

export const NewSession: Story = {};

export const Loading: Story = {
	args: { isLoading: true },
};

export const LoadError: Story = {
	args: {
		loadError: mockApiError({ message: "Chat has no template draft." }),
		isUnavailable: true,
	},
};

export const RefreshFailed: Story = {
	args: {
		transcript: [mockPrompt],
		hasOlderMessages: true,
		loadError: mockApiError({ message: "Internal error fetching messages." }),
	},
};

export const Sending: Story = {
	args: { isSending: true },
};

export const Resolving: Story = {
	args: {
		transcript: [mockPrompt],
		proposal: MockTemplateDraftProposal,
		isResolving: true,
	},
};

export const Working: Story = {
	args: { transcript: [mockPrompt], isBusy: true },
};

export const CheckFailedTryingAgain: Story = {
	args: {
		isBusy: true,
		transcript: [
			mockPrompt,
			{ key: "2-0", kind: "tool", text: "Proposed a change" },
			{
				key: "3-0",
				kind: "tool-error",
				text: 'Check failed: Unsupported argument "size_gb"',
			},
		],
		checkProgress: {
			failedChecks: 1,
			stopped: false,
			lastError: 'Unsupported argument "size_gb"',
		},
		proposal: MockTemplateDraftProposal,
	},
};

export const ProposalWaiting: Story = {
	args: {
		transcript: [
			mockPrompt,
			{ key: "2-0", kind: "tool", text: "Proposed a change" },
			{ key: "3-0", kind: "tool", text: "Check passed" },
			{
				key: "4-0",
				kind: "assistant",
				text: "I added a disk_size parameter with a default of 10.",
			},
		],
		proposal: MockTemplateDraftProposal,
	},
};

export const StoppedAfterFailedChecks: Story = {
	args: {
		transcript: [
			mockPrompt,
			{ key: "2-0", kind: "tool-error", text: "Check failed: missing brace" },
			{ key: "3-0", kind: "tool-error", text: "Check failed: missing brace" },
			{ key: "4-0", kind: "tool-error", text: "Check failed: missing brace" },
		],
		checkProgress: {
			failedChecks: 3,
			stopped: true,
			lastError: "missing brace",
		},
	},
};

export const ChatError: Story = {
	args: {
		transcript: [mockPrompt],
		chatError: {
			message: "Authentication with Anthropic failed.",
			detail: "Check the API key and permissions.",
		},
	},
};

export const ChatErrorWithProposal: Story = {
	args: {
		transcript: [mockPrompt],
		draft: { ...MockTemplateDraft, has_proposal: true },
		proposal: MockTemplateDraftProposal,
		chatError: { message: "The model provider is not responding." },
	},
};

export const AccessLost: Story = {
	args: {
		transcript: [mockPrompt],
		accessLost: true,
	},
};

export const ActionError: Story = {
	args: {
		transcript: [mockPrompt],
		proposal: MockTemplateDraftProposal,
		actionError: mockApiError({ message: "Draft has no proposal." }),
	},
};

export const NoProviderAdmin: Story = {
	args: { notReady: { reason: "no_provider", canFix: true } },
};

export const NoProviderMember: Story = {
	args: { notReady: { reason: "no_provider", canFix: false } },
};

export const NoModelAdmin: Story = {
	args: { notReady: { reason: "no_model", canFix: true } },
};

export const NoModelMember: Story = {
	args: { notReady: { reason: "no_model", canFix: false } },
};

export const NoAgentsAccess: Story = {
	args: { notReady: { reason: "no_agents_access", canFix: false } },
};

export const TurnedOff: Story = {
	args: { notReady: { reason: "disabled", canFix: false } },
};

export const NeedsCheck: Story = {
	args: { transcript: [mockPrompt], draft: MockTemplateDraft },
};

export const Checking: Story = {
	args: {
		transcript: [mockPrompt],
		draft: {
			...MockTemplateDraft,
			last_check: { id: "check-1", status: "running" },
		},
	},
};

export const LastCheckFailed: Story = {
	args: {
		transcript: [mockPrompt],
		draft: {
			...MockTemplateDraft,
			last_check: {
				id: "check-1",
				status: "failed",
				error: 'Unsupported argument "size_gb"',
			},
		},
	},
};

export const ProposalBlocksPublish: Story = {
	args: {
		transcript: [mockPrompt],
		draft: { ...MockTemplateDraft, has_proposal: true },
		proposal: MockTemplateDraftProposal,
	},
};

const mockCheckedDraft = {
	...MockTemplateDraft,
	files_checked: true,
	last_check: { id: "check-1", status: "passed" },
	suggested_version_message:
		"- Add a disk size parameter\n- Raise the default memory",
} as const;

export const ReadyToPublish: Story = {
	args: { transcript: [mockPrompt], draft: mockCheckedDraft },
};

const openPublishDialog: Story["play"] = async ({ canvas, userEvent }) => {
	await userEvent.click(canvas.getByRole("button", { name: "Publish" }));
};

export const PublishDialog: Story = {
	args: { transcript: [mockPrompt], draft: mockCheckedDraft },
	play: openPublishDialog,
};

export const Publishing: Story = {
	args: {
		transcript: [mockPrompt],
		draft: mockCheckedDraft,
		isPublishing: true,
	},
	play: openPublishDialog,
};

export const PublishError: Story = {
	args: {
		transcript: [mockPrompt],
		draft: mockCheckedDraft,
		publishError: mockApiError({
			message: "A version with this name already exists.",
			validations: [{ field: "name", detail: "This name is taken." }],
		}),
	},
	play: openPublishDialog,
};

export const PublishDialogBaseChanged: Story = {
	args: {
		transcript: [mockPrompt],
		draft: mockCheckedDraft,
		baseChanged: true,
	},
	play: openPublishDialog,
};

export const Published: Story = {
	args: {
		transcript: [mockPrompt],
		draft: { ...mockCheckedDraft, published_version_id: "version-2" },
	},
};

export const StartingCheck: Story = {
	args: {
		transcript: [mockPrompt],
		draft: MockTemplateDraft,
		isStartingCheck: true,
	},
};

export const WorkingWithDraft: Story = {
	args: {
		transcript: [mockPrompt],
		draft: mockCheckedDraft,
		isBusy: true,
	},
};

export const LastCheckFailedWithoutDetail: Story = {
	args: {
		transcript: [mockPrompt],
		draft: {
			...MockTemplateDraft,
			last_check: { id: "check-1", status: "failed" },
		},
	},
};
