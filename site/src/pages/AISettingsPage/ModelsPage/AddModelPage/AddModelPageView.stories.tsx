import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, screen, userEvent, within } from "storybook/test";
import { aiModelLookupKey } from "#/api/queries/aiModels";
import { getKnownModelsForProvider } from "#/modules/aiModels/knownModels/catalog";
import { deriveProviderStates } from "#/modules/aiModels/providerStates";
import {
	MockAIModel,
	MockChatModel,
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

export const Default: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await expect(
			canvas.getByRole("heading", { name: /add an? OpenAI model/i }),
		).toBeInTheDocument();
	},
};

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
		await expect(
			await screen.findByRole("option", {
				name: MockOrganization3.display_name,
			}),
		).toBeInTheDocument();
		expect(
			screen.queryByRole("option", {
				name: MockOrganization2.display_name,
			}),
		).not.toBeInTheDocument();
	},
};

export const WebSearchDependentFields: Story = {
	args: { selectedProviderState: MockAnthropicProviderState },
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: /provider configuration/i }),
		);
		expect(canvas.queryByLabelText(/allowed domains/i)).not.toBeInTheDocument();
		const webSearchField = canvas.getByRole("radiogroup", {
			name: /web search enabled/i,
		});
		await userEvent.click(
			within(webSearchField).getByRole("radio", { name: /on/i }),
		);
		const allowed = await canvas.findByLabelText(/allowed domains/i);
		const blocked = await canvas.findByLabelText(/blocked domains/i);
		await userEvent.type(allowed, "example.com");
		expect(blocked).toBeDisabled();
	},
};

export const NoProviderConfigurationFields: Story = {
	args: {
		providerStates: [MockCopilotProviderState],
		selectedProviderState: MockCopilotProviderState,
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		expect(
			canvas.queryByRole("button", { name: /provider configuration/i }),
		).not.toBeInTheDocument();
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
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await expect(canvas.getByText("Provider not found")).toBeInTheDocument();
		await expect(
			canvas.getByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		).toBeVisible();
	},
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
	canAddConfigurations: true,
	onCreate: fn(async () => undefined),
};

const knownOpenAIModel = getKnownModelsForProvider("openai")[0];

const mockKnownOpenAIChatModel = {
	...MockChatModel,
	ai_provider_id: MockOpenAIProviderState.providerDescriptor.id,
	model: knownOpenAIModel.modelIdentifier,
};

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

export const CreateModelWithoutConfigurationPermission: Story = {
	args: {
		aiModelCreation: { ...aiModelCreation, canAddConfigurations: false },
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
		await userEvent.click(
			canvas.getByRole("button", { name: /create model/i }),
		);
		await canvas.findByText(/context limit is required/i);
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

export const CreateModelUsedByCoderAgents: Story = {
	args: {
		aiModelCreation: {
			...aiModelCreation,
			chatModels: [mockKnownOpenAIChatModel],
		},
	},
	parameters: {
		queries: [
			{
				key: aiModelLookupKey(
					MockDefaultOrganization.id,
					MockOpenAIProviderState.providerDescriptor.id,
					knownOpenAIModel.modelIdentifier,
				),
				data: [],
			},
		],
	},
	play: async ({ canvasElement }) => {
		await selectKnownOpenAIModel(canvasElement);
		await within(canvasElement).findByRole("alert");
	},
};
