import type { Meta, StoryObj } from "@storybook/react-vite";
import type { TemplateDraftCheck } from "#/api/typesGenerated";
import {
	MockTemplateDraftAcceptedFiles,
	MockTemplateDraftFiles,
	MockTemplateDraftProposal,
} from "#/testHelpers/chatEntities";
import { mockApiError } from "#/testHelpers/entities";
import { TemplateAIEditPageView } from "./TemplateAIEditPageView";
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
		actionError: undefined,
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
		chatError: "The model provider returned an error.",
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
