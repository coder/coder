import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { withToaster } from "#/testHelpers/storybook";
import { OrganizationModelsContext } from "../organizationModels";
import {
	MockAnthropicProviderState,
	MockAzureProviderState,
	MockOpenAIProviderState,
	mockGPT5,
} from "../testFixtures";
import { ModelForm } from "./ModelForm";

const withOrganizationModels = (Story: React.FC) => (
	<OrganizationModelsContext.Provider
		value={{
			organization: MockDefaultOrganization,
			accessibleOrganizations: [MockDefaultOrganization],
			permissions: MockOrganizationPermissions,
			requestedOrganizationDenied: false,
		}}
	>
		<Story />
	</OrganizationModelsContext.Provider>
);

const meta: Meta<typeof ModelForm> = {
	title: "pages/AISettingsPage/ModelsPage/ModelForm",
	component: ModelForm,
	decorators: [withToaster, withOrganizationModels],
	args: {
		providerStates: [MockOpenAIProviderState, MockAnthropicProviderState],
		selectedProviderState: MockOpenAIProviderState,
		onProviderChange: fn(),
		isSaving: false,
		isDeleting: false,
		onCreateModel: fn(async () => undefined),
		onUpdateModel: fn(async () => undefined),
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/ai/settings/models/add" },
			routing: [
				{ path: "/ai/settings/models/add", useStoryElement: true },
				{ path: "/ai/settings/models", element: <div>Models</div> },
			],
		}),
	},
};

export default meta;
type Story = StoryObj<typeof ModelForm>;

const openProviderConfig = (canvasElement: HTMLElement) => {
	const canvas = within(canvasElement);
	return userEvent.click(
		canvas.getByRole("button", { name: /provider configuration/i }),
	);
};

// String enums render as dropdowns, booleans as on/off/default switches, and
// every control shares the same column width with its label on top. OpenAI is
// the densest provider, so it exercises the mixed grid layout.
export const ProviderConfigOpenAI: Story = {
	play: async ({ canvasElement }) => {
		await openProviderConfig(canvasElement);
	},
};

// Anthropic is boolean-heavy, so it exercises the stacked tri-state switches.
export const ProviderConfigAnthropic: Story = {
	args: {
		selectedProviderState: MockAnthropicProviderState,
	},
	play: async ({ canvasElement }) => {
		await openProviderConfig(canvasElement);
	},
};

// Enabling web search reveals the gated search_context_size dropdown and the
// full-width allowed_domains JSON field.
export const ProviderConfigOpenAIWebSearch: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await openProviderConfig(canvasElement);
		const webSearch = canvas.getByRole("radiogroup", {
			name: /web search enabled/i,
		});
		await userEvent.click(within(webSearch).getByRole("radio", { name: "On" }));
	},
};

// A saved selection fills a dropdown instead of its Default empty state.
export const ProviderConfigOpenAIReasoningMode: Story = {
	args: {
		editingModel: {
			...mockGPT5,
			model_config: {
				provider_options: { openai: { reasoning_mode: "pro" } },
			},
		},
	},
	play: async ({ canvasElement }) => {
		await openProviderConfig(canvasElement);
	},
};

// Azure shares the OpenAI field group but not its OpenAI-only fields, so the
// grid renders without reasoning_mode.
export const ProviderConfigAzure: Story = {
	args: {
		providerStates: [MockOpenAIProviderState, MockAzureProviderState],
		selectedProviderState: MockAzureProviderState,
	},
	play: async ({ canvasElement }) => {
		await openProviderConfig(canvasElement);
	},
};
