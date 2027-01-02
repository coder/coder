import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import type { TemplateDraftCheck } from "#/api/typesGenerated";
import {
	MockTemplateDraft,
	MockTemplateDraftAcceptedFiles,
	MockTemplateDraftFiles,
	MockTemplateDraftProposal,
} from "#/testHelpers/chatEntities";
import { mockApiError } from "#/testHelpers/entities";
import {
	TemplateAIEditNotice,
	TemplateAIEditPageView,
} from "./TemplateAIEditPageView";
import { NO_CHECK_PROGRESS, type TranscriptEntry } from "./templateSession";

const mockPrompt: TranscriptEntry = {
	key: "1-0",
	kind: "user",
	text: "Add a parameter for the disk size.",
};

const passedCheck: TemplateDraftCheck = { id: "check-1", status: "passed" };

const failedCheck: TemplateDraftCheck = {
	id: "check-2",
	status: "failed",
	error: "terraform plan: exit status 1",
	error_logs: [
		"Error: Unsupported argument",
		'on main.tf line 4: An argument named "size_gb" is not expected here.',
	],
};

const meta: Meta<typeof TemplateAIEditPageView> = {
	title: "pages/TemplateAIEditPage/TemplateAIEditPageView",
	component: TemplateAIEditPageView,
	parameters: { layout: "fullscreen" },
	args: {
		templateName: "Docker",
		templateLink: "/templates/docker",
		isLoading: false,
		loadError: undefined,
		isUnavailable: false,
		notReady: undefined,
		accessLost: false,
		isWritingTurnedOff: false,
		draft: undefined,
		transcript: [],
		hasOlderMessages: false,
		isBusy: false,
		checkProgress: NO_CHECK_PROGRESS,
		chatError: undefined,
		files: MockTemplateDraftAcceptedFiles,
		proposal: [],
		proposalCheck: undefined,
		isSending: false,
		isResolving: false,
		isStartingCheck: false,
		isPublishing: false,
		sendError: undefined,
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
		files: MockTemplateDraftFiles,
		proposal: MockTemplateDraftProposal,
		proposalCheck: passedCheck,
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
				text: "Check failed: terraform plan: exit status 1",
				details: failedCheck.error_logs,
			},
		],
		checkProgress: {
			failedChecks: 1,
			stopped: false,
			lastError: "terraform plan: exit status 1",
			lastErrorLogs: failedCheck.error_logs ?? [],
		},
		files: MockTemplateDraftFiles,
		proposal: MockTemplateDraftProposal,
		proposalCheck: failedCheck,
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
				text: "I added a `disk_size` parameter to **main.tf**.\n\n| Name | Type | Default |\n|---|---|---|\n| `disk_size` | number | 10 |",
			},
		],
		files: MockTemplateDraftFiles,
		proposal: MockTemplateDraftProposal,
		proposalCheck: passedCheck,
	},
};

/** The model gave up on a failed check and left the broken change waiting. */
export const ProposalFailedItsCheck: Story = {
	args: {
		transcript: [
			mockPrompt,
			{ key: "2-0", kind: "tool", text: "Proposed a change" },
			{
				key: "3-0",
				kind: "tool-error",
				text: "Check failed: terraform plan: exit status 1",
				details: failedCheck.error_logs,
			},
			{
				key: "4-0",
				kind: "assistant",
				text: "I could not fix the error. Reject the change, or tell me what to try.",
			},
		],
		files: MockTemplateDraftFiles,
		proposal: MockTemplateDraftProposal,
		proposalCheck: failedCheck,
	},
};

export const StoppedAfterFailedChecks: Story = {
	args: {
		transcript: [
			mockPrompt,
			{
				key: "2-0",
				kind: "tool-error",
				text: "Check failed: missing brace",
			},
			{
				key: "3-0",
				kind: "tool-error",
				text: "Check failed: missing brace",
			},
			{
				key: "4-0",
				kind: "tool-error",
				text: "Check failed: missing brace",
			},
		],
		checkProgress: {
			failedChecks: 3,
			stopped: true,
			lastError: "missing brace",
			lastErrorLogs: ["Error: Missing closing brace", "on main.tf line 9"],
		},
	},
};

export const ChatError: Story = {
	args: {
		transcript: [mockPrompt],
		chatError: {
			message: "Authentication with Anthropic failed.",
			kind: "auth",
		},
	},
};

export const ChatStoppedWhenAccessWasLost: Story = {
	args: {
		transcript: [mockPrompt],
		chatError: {
			message: "You can no longer edit this template.",
			kind: "template_access_lost",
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

export const AccessLostAfterRefusedAction: Story = {
	args: {
		transcript: [mockPrompt],
		accessLost: true,
		actionError: mockApiError({
			message: "You can no longer edit this template.",
		}),
	},
};

export const ActionError: Story = {
	args: {
		transcript: [mockPrompt],
		files: MockTemplateDraftFiles,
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

export const NotEnabled: Story = {
	render: (args) => (
		<TemplateAIEditNotice
			templateName={args.templateName}
			templateLink={args.templateLink}
			notReady={{ reason: "experiment_not_enabled", canFix: false }}
		/>
	),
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

/** The model checks its own proposal, which is not a check the user started. */
export const CheckingProposal: Story = {
	args: {
		transcript: [
			mockPrompt,
			{ key: "2-0", kind: "tool", text: "Proposed a change" },
		],
		isBusy: true,
		draft: { ...MockTemplateDraft, has_proposal: true },
		files: MockTemplateDraftFiles,
		proposal: MockTemplateDraftProposal,
		proposalCheck: { id: "check-1", status: "running" },
	},
};

/** The proposal's own check is shown, not the older check of the draft. */
export const ProposalCheckedAfterDraftCheckFailed: Story = {
	args: {
		transcript: [mockPrompt],
		draft: {
			...MockTemplateDraft,
			has_proposal: true,
			last_check: failedCheck,
		},
		files: MockTemplateDraftFiles,
		proposal: MockTemplateDraftProposal,
		proposalCheck: passedCheck,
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

const mockChangedDraft = { ...mockCheckedDraft, template_changed: true };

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

export const TemplateChanged: Story = {
	args: {
		transcript: [mockPrompt],
		draft: mockChangedDraft,
	},
};

export const PublishDialogTemplateChanged: Story = {
	args: {
		transcript: [mockPrompt],
		draft: mockChangedDraft,
	},
	play: openPublishDialog,
};

export const PublishRefusedTemplateChanged: Story = {
	args: {
		transcript: [mockPrompt],
		draft: mockChangedDraft,
		publishError: mockApiError({
			message: "The template changed since this draft started.",
		}),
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

export const SessionWhileTurnedOff: Story = {
	args: {
		transcript: [mockPrompt],
		draft: mockCheckedDraft,
		isWritingTurnedOff: true,
	},
};

export const PublishedWhileTurnedOff: Story = {
	args: {
		transcript: [mockPrompt],
		draft: { ...mockCheckedDraft, published_version_id: "version-2" },
		isWritingTurnedOff: true,
	},
};

export const SendRefused: Story = {
	args: {
		transcript: [mockPrompt],
		draft: mockCheckedDraft,
		isWritingTurnedOff: true,
		sendError: mockApiError({
			message: "AI template writing is turned off on this deployment.",
		}),
	},
};

/** A conversation longer than its column opens at the newest message. */
export const LongConversation: Story = {
	args: {
		transcript: Array.from({ length: 12 }, (_, turn): TranscriptEntry[] => [
			{ ...mockPrompt, key: `${turn}-prompt` },
			{ key: `${turn}-tool`, kind: "tool", text: "Proposed a change" },
			{
				key: `${turn}-answer`,
				kind: "assistant",
				text: `Change ${turn + 1}: I added a \`disk_size\` parameter to **main.tf**.`,
			},
		]).flat(),
		draft: mockCheckedDraft,
	},
};
