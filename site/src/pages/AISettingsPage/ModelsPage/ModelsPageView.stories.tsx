import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import type { ChatModel } from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockOrganization2,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import ModelsPageView from "./ModelsPageView";
import { OrganizationModelsContext } from "./organizationModels";
import {
	MockAnthropicProviderState,
	MockBedrockProviderState,
	MockDisabledProviderState,
	MockOpenAIProviderState,
	mockBedrockClaude,
	mockClaude,
	mockDisabledModel,
	mockGPT5,
	mockOrphanedModel,
	mockProviderDisabledModel,
} from "./testFixtures";

const meta: Meta<typeof ModelsPageView> = {
	title: "pages/AISettingsPage/ModelsPage/ModelsPageView",
	component: ModelsPageView,
	decorators: [
		(Story) => (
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
		),
	],
	args: {
		isLoading: false,
		loadError: null,
		refetchError: null,
		models: [mockGPT5, mockClaude, mockDisabledModel, mockBedrockClaude],
		providerStates: [
			MockOpenAIProviderState,
			MockAnthropicProviderState,
			MockBedrockProviderState,
		],
		providerTypeByID: new Map<string, string>([
			["prov-openai", "openai"],
			["prov-anthropic", "anthropic"],
			["prov-bedrock", "bedrock"],
		]),
		canCreateModel: true,
	},
	parameters: {
		// TODO: Stories in this file fail when pixel runs their play functions. Fix them and remove the exclude.
		pixel: { exclude: true },
		reactRouter: reactRouterParameters({
			location: { path: "/ai/settings/models" },
			routing: [
				{ path: "/ai/settings/models", useStoryElement: true },
				{ path: "/ai/settings/models/add", useStoryElement: true },
				{ path: "/ai/settings/models/:modelId", useStoryElement: true },
			],
		}),
	},
};

export default meta;
type Story = StoryObj<typeof ModelsPageView>;

export const Default: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await expect(canvas.getAllByText("OpenAI").length).toBeGreaterThan(0);

		// The Add model menu lists each provider by exact accessible name; a
		// regressed icon would turn a name into "Anthropic Anthropic".
		await userEvent.click(canvas.getByRole("button", { name: /add model/i }));
		const menu = await within(document.body).findByRole("menu");
		await within(menu).findByRole("menuitem", { name: "Anthropic" });
		await userEvent.keyboard("{Escape}");
	},
};

export const CreateOnlyUserCanAdd: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: /add model/i }));
		await within(document.body).findByRole("menu");
	},
};

export const ReadOnlyUserCannotAdd: Story = {
	args: { canCreateModel: false },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await expect(canvas.getByText("GPT-5")).toBeVisible();
	},
};

export const SearchByName: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const search = canvas.getByRole("searchbox", { name: /search models/i });
		await userEvent.type(search, "claude");
	},
};

export const WithOrganizationFilter: Story = {
	decorators: [
		(Story) => (
			<OrganizationModelsContext.Provider
				value={{
					organization: MockDefaultOrganization,
					accessibleOrganizations: [MockDefaultOrganization, MockOrganization2],
					permissions: MockOrganizationPermissions,
					requestedOrganizationDenied: false,
				}}
			>
				<Story />
			</OrganizationModelsContext.Provider>
		),
	],
};

export const FilterByProvider: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const providerFilter = canvas.getByRole("combobox", {
			name: "Provider: All",
		});
		await userEvent.click(providerFilter);
		const listbox = await within(document.body).findByRole("listbox");
		const anthropicOption = await within(listbox).findByRole("option", {
			name: "Anthropic",
		});
		await userEvent.click(anthropicOption);
	},
};

export const NoMatchingModels: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const search = canvas.getByRole("searchbox", { name: /search models/i });
		await userEvent.type(search, "no-such-model");
	},
};

export const DisabledProviderModelsStillListed: Story = {
	args: {
		models: [mockGPT5, mockProviderDisabledModel],
		providerStates: [MockOpenAIProviderState, MockDisabledProviderState],
		providerTypeByID: new Map<string, string>([
			["prov-openai", "openai"],
			["prov-openai-disabled", "openai"],
		]),
	},
};

// An orphaned model is one whose ai_provider_id references a provider row
// that has been deleted. In production `deriveProviderStates` drops such
// models entirely, so the row reaches "Unset" via a map-miss and the
// `?? false` fallback at ModelsPageView.tsx wiring. Reproduce that shape
// here: the model appears in `models` but is not present in any
// providerState.models, so a `?? true` regression would hide the
// unavailable notice and be caught.
export const OrphanedModelShowsUnset: Story = {
	args: {
		models: [mockGPT5, mockOrphanedModel],
		providerStates: [MockOpenAIProviderState],
		providerTypeByID: new Map<string, string>([["prov-openai", "openai"]]),
	},
};

export const Loading: Story = {
	args: {
		isLoading: true,
		models: [],
	},
};

export const Empty: Story = {
	args: {
		models: [],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await expect(
			canvas.getAllByRole("button", { name: /add model/i }).length,
		).toBe(2);
	},
};

export const LoadError: Story = {
	args: {
		loadError: new Error("Failed to load models"),
		models: [],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await expect(canvas.getByText("Failed to load models")).toBeVisible();
	},
};

export const RefetchError: Story = {
	args: {
		refetchError: new Error("Failed to refresh models"),
		models: [mockGPT5, mockClaude],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await expect(canvas.getByText("Failed to refresh models")).toBeVisible();
		await expect(canvas.getByText("GPT-5")).toBeVisible();
		await expect(canvas.getByText("Claude Sonnet 4.6")).toBeVisible();
	},
};

const manyModels: ChatModel[] = Array.from({ length: 23 }, (_, i) => ({
	...mockClaude,
	id: `model-${i}`,
	model: `model-${i}`,
	display_name: `Model ${i}`,
	is_default: false,
}));

export const Paginated: Story = {
	args: {
		models: manyModels,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: /next page/i }));
	},
};
