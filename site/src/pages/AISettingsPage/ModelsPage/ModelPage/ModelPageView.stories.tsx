import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen, userEvent, within } from "storybook/test";
import {
	MockDefaultOrganization,
	MockOrganizationPermissions,
	mockApiError,
} from "#/testHelpers/entities";
import { OrganizationModelsContext } from "../organizationModels";
import {
	mockAIModel,
	mockAIModelConfigurationName,
	mockAIModelWithSiteWidePrice,
	mockClaude,
	mockGPT5,
} from "../testFixtures";
import type { ModelPriceEditing } from "./components/ModelPricingSection";
import type { ConfigurationEditing } from "./configurationRequests";
import ModelPageView from "./ModelPageView";

const mockPriceEditing: ModelPriceEditing = {
	onSave: fn(),
	onRemove: fn(),
	isSaving: false,
	isRemoving: false,
	error: undefined,
};

const mockConfigurationEditing: ConfigurationEditing = {
	canCreate: true,
	canUpdate: true,
	canDelete: true,
	canShare: true,
	organizationDefault: mockGPT5,
	organizationDefaultLoaded: true,
	onCreate: fn(),
	onUpdate: fn(),
	onDelete: fn(),
};

const meta: Meta<typeof ModelPageView> = {
	title: "pages/AISettingsPage/ModelsPage/ModelPageView",
	component: ModelPageView,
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
		state: "loaded",
		model: mockAIModel,
		organizationName: MockDefaultOrganization.display_name,
	},
};

export default meta;
type Story = StoryObj<typeof ModelPageView>;

export const OrganizationPrice: Story = {};

export const SiteWideCustomPrice: Story = {
	args: { model: mockAIModelWithSiteWidePrice },
};

export const SiteWideDefaultPrice: Story = {
	args: {
		model: { ...mockAIModelWithSiteWidePrice, price_source: "default" },
	},
};

export const NoPrice: Story = {
	args: {
		model: {
			...mockAIModelWithSiteWidePrice,
			price_source: "none",
			site_wide_price: null,
		},
	},
};

export const NoConfigurations: Story = {
	args: { model: { ...mockAIModel, coder_agents_configurations: [] } },
};

export const NoDisplayName: Story = {
	args: { model: { ...mockAIModel, display_name: "" } },
};

export const ConfigurationDisplayName: Story = {
	args: { model: mockAIModelConfigurationName },
};

export const ProviderDeleted: Story = {
	args: {
		model: {
			...mockAIModel,
			provider: { ...mockAIModel.provider, deleted: true },
		},
	},
};

// The alert leaves out the step for deleting the default.
export const ProviderDeletedWithoutDefault: Story = {
	args: {
		model: {
			...mockAIModel,
			provider: { ...mockAIModel.provider, deleted: true },
			coder_agents_configurations: [{ ...mockGPT5, is_default: false }],
		},
	},
};

export const Retired: Story = {
	args: { model: { ...mockAIModel, state: "retired" } },
};

export const RefetchError: Story = {
	args: {
		refetchError: mockApiError({ message: "Failed to refresh the model." }),
	},
};

export const LoadError: Story = {
	args: {
		state: "error",
		error: mockApiError({ message: "Failed to load the model." }),
	},
};

export const NotFound: Story = {
	args: { state: "notFound" },
};

export const EditableOrganizationPrice: Story = {
	args: { priceEditing: mockPriceEditing },
};

export const EditableSiteWidePrice: Story = {
	args: { model: mockAIModelWithSiteWidePrice, priceEditing: mockPriceEditing },
};

export const EditableNoPrice: Story = {
	args: {
		model: {
			...mockAIModelWithSiteWidePrice,
			price_source: "none",
			site_wide_price: null,
		},
		priceEditing: mockPriceEditing,
	},
};

export const EditedPrice: Story = {
	args: { priceEditing: mockPriceEditing },
	play: async () => {
		const input = screen.getByLabelText("Input");
		await userEvent.clear(input);
		await userEvent.type(input, "2");
	},
};

export const InvalidPrice: Story = {
	args: { priceEditing: mockPriceEditing },
	play: async () => {
		const input = screen.getByLabelText("Input");
		await userEvent.clear(input);
		await userEvent.type(input, "-1");
		await userEvent.tab();
	},
};

export const SavingPrice: Story = {
	args: { priceEditing: { ...mockPriceEditing, isSaving: true } },
};

export const RemovingPrice: Story = {
	args: { priceEditing: { ...mockPriceEditing, isRemoving: true } },
};

export const SavePriceError: Story = {
	args: {
		priceEditing: {
			...mockPriceEditing,
			error: mockApiError({ message: "Failed to save the price." }),
		},
	},
	// A failed save leaves the edits in place, so Save and Cancel stay visible.
	play: async () => {
		const input = screen.getByLabelText("Input");
		await userEvent.clear(input);
		await userEvent.type(input, "2");
	},
};

export const LeaveWithUnsavedChanges: Story = {
	args: { priceEditing: mockPriceEditing },
	play: async () => {
		await userEvent.type(screen.getByLabelText("Cache write"), "1");
		await userEvent.click(
			screen.getByRole("link", { name: /back to models/i }),
		);
		await screen.findByRole("dialog", { name: /unsaved changes/i });
	},
};

const openConfiguration = async (name: string) => {
	await userEvent.click(screen.getByRole("button", { name }));
};

const openConfigurationMenu = async (name: string) => {
	await userEvent.click(
		screen.getByRole("button", { name: `${name} actions` }),
	);
};

export const EditableConfigurations: Story = {
	args: { configurationEditing: mockConfigurationEditing },
};

export const ConfigurationExpanded: Story = {
	args: { configurationEditing: mockConfigurationEditing },
	play: async () => {
		await openConfiguration("GPT-5");
		await userEvent.click(
			screen.getByRole("button", { name: /Provider configuration/ }),
		);
	},
};

export const ConfigurationWithoutEditPermission: Story = {
	play: async () => {
		await openConfiguration("GPT-5");
	},
};

export const ConfigurationMenu: Story = {
	args: { configurationEditing: mockConfigurationEditing },
	play: async () => {
		await openConfigurationMenu("GPT-5 (low effort)");
	},
};

// The configurations list failed to load, so the current default is unknown.
export const ConfigurationMenuDefaultUnknown: Story = {
	args: {
		configurationEditing: {
			...mockConfigurationEditing,
			organizationDefault: undefined,
			organizationDefaultLoaded: false,
		},
	},
	play: async () => {
		await openConfigurationMenu("GPT-5 (low effort)");
	},
};

// Opened from a link to one configuration.
export const LinkedConfiguration: Story = {
	args: {
		configurationEditing: mockConfigurationEditing,
		openConfigurationId: mockGPT5.id,
	},
};

export const DefaultConfigurationMenu: Story = {
	args: { configurationEditing: mockConfigurationEditing },
	play: async () => {
		await openConfigurationMenu("GPT-5");
	},
};

export const ReplaceDefaultFromOtherModel: Story = {
	args: {
		model: {
			...mockAIModel,
			coder_agents_configurations: [{ ...mockGPT5, is_default: false }],
		},
		configurationEditing: {
			...mockConfigurationEditing,
			organizationDefault: mockClaude,
		},
	},
	play: async () => {
		await openConfigurationMenu("GPT-5");
		await userEvent.click(
			screen.getByRole("menuitem", { name: "Set as default" }),
		);
	},
};

export const AddingConfiguration: Story = {
	args: { configurationEditing: mockConfigurationEditing },
	play: async () => {
		await userEvent.click(
			screen.getByRole("button", { name: "Add configuration" }),
		);
	},
};

export const InvalidConfiguration: Story = {
	args: { configurationEditing: mockConfigurationEditing },
	play: async () => {
		await openConfiguration("GPT-5");
		const form = screen.getByRole("form", { name: "GPT-5" });
		const contextLimit = within(form).getByLabelText(/Context limit/);
		await userEvent.clear(contextLimit);
		await userEvent.type(contextLimit, "lots");
		await userEvent.tab();
	},
};

// The update API can't clear either value, so the panel asks to keep them.
export const ClearedSavedConfigurationValues: Story = {
	args: { configurationEditing: mockConfigurationEditing },
	play: async () => {
		await openConfiguration("GPT-5");
		const form = screen.getByRole("form", { name: "GPT-5" });
		await userEvent.clear(within(form).getByLabelText("Display name"));
		await userEvent.click(
			within(form).getByRole("button", { name: /Advanced/ }),
		);
		await userEvent.clear(within(form).getByLabelText(/Compression threshold/));
		await userEvent.tab();
	},
};

// Duplicate and Manage permissions wait for the save like the other actions.
export const ConfigurationMenuWhileSaving: Story = {
	args: {
		configurationEditing: {
			...mockConfigurationEditing,
			onUpdate: fn(() => new Promise<never>(() => {})),
		},
	},
	play: async () => {
		await openConfiguration("GPT-5");
		const form = screen.getByRole("form", { name: "GPT-5" });
		const contextLimit = within(form).getByLabelText(/Context limit/);
		await userEvent.clear(contextLimit);
		await userEvent.type(contextLimit, "64000");
		await userEvent.click(
			within(form).getByRole("button", { name: "Save configuration" }),
		);
		await openConfigurationMenu("GPT-5");
	},
};

export const SavingConfiguration: Story = {
	args: {
		configurationEditing: {
			...mockConfigurationEditing,
			onUpdate: fn(() => new Promise<never>(() => {})),
		},
	},
	play: async () => {
		await openConfiguration("GPT-5");
		const form = screen.getByRole("form", { name: "GPT-5" });
		const contextLimit = within(form).getByLabelText(/Context limit/);
		await userEvent.clear(contextLimit);
		await userEvent.type(contextLimit, "64000");
		await userEvent.click(
			within(form).getByRole("button", { name: "Save configuration" }),
		);
	},
};

export const SaveConfigurationError: Story = {
	args: {
		configurationEditing: {
			...mockConfigurationEditing,
			onUpdate: fn(() =>
				Promise.reject(
					mockApiError({ message: "Failed to save the configuration." }),
				),
			),
		},
	},
	play: async () => {
		await openConfiguration("GPT-5");
		const form = screen.getByRole("form", { name: "GPT-5" });
		const contextLimit = within(form).getByLabelText(/Context limit/);
		await userEvent.clear(contextLimit);
		await userEvent.type(contextLimit, "64000");
		await userEvent.click(
			within(form).getByRole("button", { name: "Save configuration" }),
		);
	},
};

export const ProviderDeletedConfigurationMenu: Story = {
	args: {
		model: {
			...mockAIModel,
			provider: { ...mockAIModel.provider, deleted: true },
		},
		configurationEditing: mockConfigurationEditing,
	},
	play: async () => {
		await openConfigurationMenu("GPT-5");
	},
};
