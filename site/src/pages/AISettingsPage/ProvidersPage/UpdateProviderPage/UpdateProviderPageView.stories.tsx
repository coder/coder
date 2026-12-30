import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, spyOn, userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import type { AIProvider } from "#/api/typesGenerated";
import {
	MockAIProviderAnthropic,
	MockAIProviderBedrock,
	MockAIProviderClaudePlatformAWS,
	MockAIProviderClaudePlatformAWSAPIKey,
	MockAIProviderCopilot,
	MockAIProviderOpenAI,
	mockApiError,
} from "#/testHelpers/entities";
import { withToaster } from "#/testHelpers/storybook";
import UpdateProviderPageView from "./UpdateProviderPageView";

const routingFor = (path: string) =>
	reactRouterParameters({
		location: { path },
		routing: [
			{ path: "/ai/settings/providers", useStoryElement: true },
			{ path: "/ai/settings/providers/:providerId", useStoryElement: true },
		],
	});

const seed = (provider: AIProvider) => ({
	queries: [{ key: ["ai", "providers", provider.name], data: provider }],
});

const meta: Meta<typeof UpdateProviderPageView> = {
	title: "pages/AISettingsPage/UpdateProviderPageView",
	component: UpdateProviderPageView,
	decorators: [withToaster],
};

export default meta;
type Story = StoryObj<typeof UpdateProviderPageView>;

export const OpenAI: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderOpenAI.name}`,
		),
		...seed(MockAIProviderOpenAI),
	},
};

export const Anthropic: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderAnthropic.name}`,
		),
		...seed(MockAIProviderAnthropic),
	},
};

export const Bedrock: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderBedrock.name}`,
		),
		...seed(MockAIProviderBedrock),
	},
};

// Copilot has no stored credential, so the edit form renders no API key
// field and keeps the immutable name disabled.
export const Copilot: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderCopilot.name}`,
		),
		...seed(MockAIProviderCopilot),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByLabelText(/^name/i);
	},
};

export const ClaudePlatformKeyless: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderClaudePlatformAWS.name}`,
		),
		...seed(MockAIProviderClaudePlatformAWS),
	},
};

export const ClaudePlatformSavedWorkspaceKey: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderClaudePlatformAWSAPIKey.name}`,
		),
		...seed(MockAIProviderClaudePlatformAWSAPIKey),
	},
};

const clickTestConnection = async (canvasElement: HTMLElement) => {
	const canvas = within(canvasElement);
	await userEvent.click(
		await canvas.findByRole("button", { name: "Test connection" }),
	);
};

export const TestConnectionSucceeded: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderOpenAI.name}`,
		),
		...seed(MockAIProviderOpenAI),
	},
	beforeEach: () => {
		spyOn(API, "testAIProvider").mockResolvedValue({ ok: true });
	},
	play: async ({ canvasElement }) => {
		await clickTestConnection(canvasElement);
		await screen.findByText("Provider connection succeeded.");
	},
};

export const TestConnectionFailed: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderOpenAI.name}`,
		),
		...seed(MockAIProviderOpenAI),
	},
	beforeEach: () => {
		spyOn(API, "testAIProvider").mockResolvedValue({
			ok: false,
			message: "The provider rejected the API key.",
		});
	},
	play: async ({ canvasElement }) => {
		await clickTestConnection(canvasElement);
		await screen.findByText("Provider connection failed.");
	},
};

export const TestConnectionUnavailable: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderOpenAI.name}`,
		),
		...seed(MockAIProviderOpenAI),
	},
	beforeEach: () => {
		spyOn(API, "testAIProvider").mockRejectedValue(
			mockApiError({ message: "No AI Gateway is available to run the test." }),
		);
	},
	play: async ({ canvasElement }) => {
		await clickTestConnection(canvasElement);
		await screen.findByText("No AI Gateway is available to run the test.");
	},
};

// No seeded query: the page renders the loader while useQuery fetches.
export const Loading: Story = {
	parameters: {
		reactRouter: routingFor("/ai/settings/providers/loading-provider"),
	},
};

export const DeleteDialogOpen: Story = {
	parameters: {
		reactRouter: routingFor(
			`/ai/settings/providers/${MockAIProviderOpenAI.name}`,
		),
		...seed(MockAIProviderOpenAI),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const deleteButton = await canvas.findByRole("button", {
			name: /^delete$/i,
		});
		await userEvent.click(deleteButton);
		// DeleteDialog renders via Radix portal, so search the document, not
		// just the story canvas.
		await screen.findByRole("dialog");
		await screen.findByText(/irreversible/i);
	},
};
