import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, screen, userEvent, within } from "storybook/test";
import { aiModelLookupKey } from "#/api/queries/aiProviders";
import { getKnownModelsForProvider } from "#/modules/aiModels/knownModels/catalog";
import { deriveProviderStates } from "#/modules/aiModels/providerStates";
import {
	MockAIModel,
	MockChatModelProviderDescriptor,
} from "#/testHelpers/chatModels";
import {
	MockDefaultOrganization,
	MockOrganization2,
	MockOrganization3,
	MockOrganizationPermissions,
} from "#/testHelpers/entities";
import { withToaster } from "#/testHelpers/storybook";
import { OrganizationModelsContext } from "../organizationModels";
import {
	MockAnthropicProviderState,
	MockCopilotProviderState,
	MockOpenAIProviderState,
} from "../testFixtures";
import AddModelPageView from "./AddModelPageView";

const meta: Meta<typeof AddModelPageView> = {
	title: "pages/AISettingsPage/ModelsPage/AddModelPageView",
	component: AddModelPageView,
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
		withToaster,
	],
	args: {
		isLoading: false,
		loadError: null,
		refetchError: null,
		providerStates: [MockOpenAIProviderState, MockAnthropicProviderState],
		selectedProviderState: MockOpenAIProviderState,
		isSaving: false,
		onProviderChange: fn(),
		onCreateModel: fn(async () => undefined),
	},
};

export default meta;
type Story = StoryObj<typeof AddModelPageView>;

export const Default: Story = {};

const multiOrgDecorator = (Story: React.FC) => (
	<OrganizationModelsContext.Provider
		value={{
			organization: MockDefaultOrganization,
			accessibleOrganizations: [
				MockDefaultOrganization,
				MockOrganization2,
				MockOrganization3,
			],
			permissions: MockOrganizationPermissions,
			permissionsByOrganization: {
				[MockDefaultOrganization.id]: MockOrganizationPermissions,
				[MockOrganization2.id]: {
					...MockOrganizationPermissions,
					createChatModelConfigs: false,
				},
				[MockOrganization3.id]: MockOrganizationPermissions,
			},
			requestedOrganizationDenied: false,
		}}
	>
		<Story />
	</OrganizationModelsContext.Provider>
);

export const WithOrganizationPicker: Story = {
	decorators: [multiOrgDecorator],
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		);
		await screen.findByRole("option", {
			name: MockOrganization3.display_name,
		});
	},
};

export const WebSearchDependentFields: Story = {
	args: { selectedProviderState: MockAnthropicProviderState },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: /provider configuration/i }),
		);
		const webSearchField = canvas.getByRole("radiogroup", {
			name: /web search enabled/i,
		});
		await userEvent.click(
			within(webSearchField).getByRole("radio", { name: /on/i }),
		);
		const allowed = await canvas.findByLabelText(/allowed domains/i);
		await userEvent.type(allowed, "example.com");
	},
};

export const NoProviderConfigurationFields: Story = {
	args: {
		providerStates: [MockCopilotProviderState],
		selectedProviderState: MockCopilotProviderState,
	},
};

export const ProviderWithoutConfiguredModels: Story = {
	args: {
		providerStates: deriveProviderStates([], [MockChatModelProviderDescriptor]),
		selectedProviderState:
			deriveProviderStates([], [MockChatModelProviderDescriptor])[0] ?? null,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		expect(
			await canvas.findByRole("heading", { name: /add an? OpenAI model/i }),
		).toBeVisible();
	},
};

export const ProviderNotFound: Story = {
	decorators: [multiOrgDecorator],
	args: { selectedProviderState: null },
};

export const LoadError: Story = {
	decorators: [multiOrgDecorator],
	args: { loadError: new Error("Failed to load models") },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await expect(canvas.getByText("Failed to load models")).toBeVisible();
		await expect(
			canvas.getByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		).toBeVisible();
	},
};

export const RefetchError: Story = {
	args: { refetchError: new Error("Failed to refresh models") },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		expect(canvas.getByText("Failed to refresh models")).toBeVisible();
		expect(
			canvas.getByRole("heading", { name: /add an? OpenAI model/i }),
		).toBeVisible();
	},
};

export const Loading: Story = {
	args: { isLoading: true },
};

const aiModelCreation = {
	chatModels: [],
	access: { canAddConfigurations: true, canSetPrice: true },
	onCreate: fn(async () => undefined),
};

const knownOpenAIModel = getKnownModelsForProvider("openai")[0];

const selectKnownOpenAIModel = async (canvasElement: HTMLElement) => {
	await userEvent.click(
		within(canvasElement).getByRole("combobox", { name: /model identifier/i }),
	);
	await userEvent.keyboard(knownOpenAIModel.modelIdentifier);
	await userEvent.click(
		await screen.findByRole("option", {
			name: (name) => name.includes(knownOpenAIModel.modelIdentifier),
		}),
	);
};

export const CreateModel: Story = {
	args: { aiModelCreation },
};

export const CreateModelWithoutCoderAgentsPermission: Story = {
	args: {
		aiModelCreation: {
			...aiModelCreation,
			access: { canAddConfigurations: false, canSetPrice: true },
		},
	},
};

const providerWithoutAPIKey = {
	...MockOpenAIProviderState,
	hasEffectiveAPIKey: false,
	allowUserAPIKey: false,
};

export const CreateModelProviderWithoutAPIKey: Story = {
	args: {
		aiModelCreation,
		providerStates: [providerWithoutAPIKey],
		selectedProviderState: providerWithoutAPIKey,
	},
	play: async ({ canvasElement }) => {
		await expect(
			within(canvasElement).getByText(/set an api key for this provider/i),
		).toBeVisible();
	},
};

export const CreateModelWithConfiguration: Story = {
	args: { aiModelCreation },
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: /add configuration/i,
			}),
		);
	},
};

export const CreateModelPartialPrice: Story = {
	args: { aiModelCreation },
	play: async ({ canvasElement }) => {
		await userEvent.type(
			within(canvasElement).getByLabelText(/^input/i),
			"1.25",
		);
	},
};

export const CreateModelValidationErrors: Story = {
	args: { aiModelCreation },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.type(canvas.getByLabelText(/^output/i), "-1");
		await userEvent.click(
			canvas.getByRole("button", { name: /add configuration/i }),
		);
		// A collapsed card opens again when it holds an error.
		await userEvent.click(
			canvas.getByRole("button", { name: "New configuration" }),
		);
		await userEvent.click(
			canvas.getByRole("button", { name: /create model/i }),
		);
		await expect(
			await canvas.findByText(/context limit is required/i),
		).toBeVisible();
	},
};

export const CreateModelProviderOptionError: Story = {
	args: { aiModelCreation },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("button", { name: /add configuration/i }),
		);
		const advanced = canvas.getByRole("button", { name: /advanced/i });
		await userEvent.click(advanced);
		const temperature = canvas.getByLabelText(/temperature/i);
		await userEvent.type(temperature, "abc");
		// Collapsing the section and the card keeps the invalid field in view.
		await userEvent.click(advanced);
		await userEvent.click(
			canvas.getByRole("button", { name: "New configuration" }),
		);
		await expect(temperature).toBeVisible();
		await expect(temperature).toHaveAttribute("aria-invalid", "true");
	},
};

export const CreateModelAlreadyExists: Story = {
	args: { aiModelCreation },
	parameters: {
		queries: [
			{
				key: aiModelLookupKey(
					MockDefaultOrganization.id,
					MockOpenAIProviderState.providerDescriptor.id,
					knownOpenAIModel.modelIdentifier,
				),
				data: [MockAIModel],
			},
		],
	},
	play: async ({ canvasElement }) => {
		await selectKnownOpenAIModel(canvasElement);
		await within(canvasElement).findByRole("alert");
	},
};
