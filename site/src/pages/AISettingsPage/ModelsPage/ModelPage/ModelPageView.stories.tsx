import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen, userEvent } from "storybook/test";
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
} from "../testFixtures";
import type { ModelPriceEditing } from "./components/ModelPricingSection";
import ModelPageView from "./ModelPageView";

const mockPriceEditing: ModelPriceEditing = {
	onSave: fn(),
	onRemove: fn(),
	isSaving: false,
	isRemoving: false,
	error: undefined,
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
