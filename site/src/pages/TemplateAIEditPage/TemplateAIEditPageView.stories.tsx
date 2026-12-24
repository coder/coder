import type { Meta, StoryObj } from "@storybook/react-vite";
import { MockTemplateDraftProposal } from "#/testHelpers/chatEntities";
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
		transcript: [],
		hasOlderMessages: false,
		isBusy: false,
		checkProgress: { failedChecks: 0, stopped: false, lastError: "" },
		chatError: undefined,
		proposal: [],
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
		chatError: "The model provider returned an error.",
	},
};

export const ActionError: Story = {
	args: {
		transcript: [mockPrompt],
		proposal: MockTemplateDraftProposal,
		actionError: mockApiError({ message: "Draft has no proposal." }),
	},
};
