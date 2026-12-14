import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import { aiProvidersIncludingDeletedKey } from "#/api/queries/aiProviders";
import type { ChatModel } from "#/api/typesGenerated";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { parseFilterQuery } from "#/components/Filter/filterQuery";
import { getDefaultFilterProps } from "#/components/Filter/storyHelpers";
import {
	MockDefaultOrganization,
	MockOrganization2,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import ModelsPageView from "./ModelsPageView";
import { OrganizationModelsContext } from "./organizationModels";
import {
	MockAnthropicProviderStateInTwoOrganizations,
	MockBedrockProviderState,
	MockDisabledProviderState,
	MockModelAIProviders,
	MockOpenAIProviderState,
	mockAIModelGPT5,
	mockAIModelNoGateway,
	mockAIModelProviderDeleted,
	mockAIModelTwoAgentConfigs,
	mockBedrockClaude,
	mockClaude,
	mockDisabledModel,
	mockGPT5,
	mockOrphanedModel,
	mockProviderDisabledModel,
	mockSecondOrganizationClaude,
} from "./testFixtures";

const filterFor = (query: string): UseFilterResult =>
	getDefaultFilterProps<{ filter: UseFilterResult }>({
		query,
		values: parseFilterQuery(query),
		used: query !== "",
	}).filter;

const meta: Meta<typeof ModelsPageView> = {
	title: "pages/AISettingsPage/ModelsPage/ModelsPageView",
	component: ModelsPageView,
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
	args: {
		filter: filterFor(""),
		showOrganizations: true,
		isLoading: false,
		loadError: null,
		modelsFailed: false,
		partialError: null,
		models: [
			mockClaude,
			mockBedrockClaude,
			mockDisabledModel,
			mockGPT5,
			mockSecondOrganizationClaude,
		],
		isAdminView: false,
		aiModels: [],
		providerStates: [
			MockOpenAIProviderState,
			MockAnthropicProviderStateInTwoOrganizations,
			MockBedrockProviderState,
		],
		providerTypeByID: new Map<string, string>([
			["prov-openai", "openai"],
			["prov-anthropic", "anthropic"],
			["prov-bedrock", "bedrock"],
		]),
		providerNameByID: new Map(
			MockModelAIProviders.map((provider) => [provider.id, provider.name]),
		),
		organizationFilterMatchesNone: false,
		addModelOrganization: MockDefaultOrganization,
	},
	parameters: {
		queries: [
			{ key: aiProvidersIncludingDeletedKey, data: MockModelAIProviders },
		],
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

export const Default: Story = {};

export const ActiveOrganizationFilter: Story = {
	args: {
		filter: filterFor(`organization:${MockDefaultOrganization.name}`),
		models: [mockClaude, mockBedrockClaude, mockDisabledModel, mockGPT5],
	},
};

export const SeveralOrganizationsFilter: Story = {
	args: {
		filter: filterFor(
			`organization:${MockDefaultOrganization.name} organization:${MockOrganization2.name}`,
		),
	},
};

export const OrganizationWithoutModels: Story = {
	args: {
		filter: filterFor(`organization:${MockOrganization2.name}`),
		models: [],
	},
};

export const OrganizationFilterMatchesNone: Story = {
	args: {
		filter: filterFor("organization:no-such-organization"),
		organizationFilterMatchesNone: true,
		models: [],
	},
};

export const WithoutOrganizations: Story = {
	args: {
		showOrganizations: false,
		models: [mockClaude, mockBedrockClaude, mockDisabledModel, mockGPT5],
	},
};

export const CreateOnlyUserCanAdd: Story = {
	parameters: {
		// TODO: This story fails when pixel runs its play function. Fix it and remove the exclude.
		pixel: { exclude: true },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button", { name: /add model/i }));
	},
};

export const ReadOnlyUserCannotAdd: Story = {
	args: { addModelOrganization: undefined },
};

export const SearchByName: Story = {
	args: { filter: filterFor("opus") },
};

export const FilterByProvider: Story = {
	args: { filter: filterFor("provider:anthropic") },
};

export const NoMatchingModels: Story = {
	args: { filter: filterFor("no-such-model") },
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
// models entirely, so the row reaches "Unset" via a map-miss in the view.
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
};

export const LoadError: Story = {
	args: {
		loadError: new Error("Failed to load models"),
		models: [],
	},
};

export const SelectedOrganizationsFailed: Story = {
	args: {
		modelsFailed: true,
		models: [],
	},
};

export const PartialError: Story = {
	args: {
		partialError: new Error("Failed to load models"),
		models: [mockGPT5, mockClaude],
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
};

export const AdminView: Story = {
	args: {
		isAdminView: true,
		models: [],
		aiModels: [
			mockAIModelGPT5,
			mockAIModelProviderDeleted,
			mockAIModelNoGateway,
			mockAIModelTwoAgentConfigs,
		],
	},
};

export const AdminNoRetiredModels: Story = {
	args: {
		isAdminView: true,
		models: [],
		aiModels: [],
		filter: filterFor("state:retired"),
	},
};

export const AdminEmpty: Story = {
	args: {
		isAdminView: true,
		models: [],
		aiModels: [],
	},
};

export const AdminNoMatchingModels: Story = {
	args: {
		isAdminView: true,
		models: [],
		aiModels: [mockAIModelGPT5, mockAIModelNoGateway],
		filter: filterFor("no-such-model"),
	},
};

export const AdminStateFilterOptions: Story = {
	args: {
		isAdminView: true,
		models: [],
		aiModels: [mockAIModelGPT5],
	},
	play: async () => {
		await userEvent.click(screen.getByRole("button", { name: "Filters" }));
		await userEvent.click(await screen.findByRole("option", { name: "State" }));
		await screen.findByRole("option", { name: "Retired" });
	},
};
