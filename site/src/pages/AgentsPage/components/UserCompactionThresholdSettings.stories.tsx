import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Link } from "react-router";
import { fn, screen, userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import type * as TypesGen from "#/api/typesGenerated";
import {
	MockChatModel,
	MockCompactionChatModel,
} from "#/testHelpers/chatModels";
import {
	MockDefaultOrganization,
	MockOrganization2,
	MockUserOwner,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
	withToaster,
} from "#/testHelpers/storybook";
import {
	compactionOverrideWindowPercent,
	type OrganizationCompactionTrigger,
} from "../utils/compactionTriggers";
import { UserCompactionThresholdSettings } from "./UserCompactionThresholdSettings";

const mockModelsOrganization = {
	...MockDefaultOrganization,
	id: MockChatModel.organization_id,
	name: "coder",
	display_name: "Coder",
	icon: "",
};
const mockPlatformOrganization = {
	...MockOrganization2,
	name: "platform-eng",
	display_name: "Platform Engineering",
	icon: "",
};
const organizationTriggerFor = (
	model: TypesGen.ChatModel,
): OrganizationCompactionTrigger => ({
	model,
	trigger: {
		thresholdPercent: compactionOverrideWindowPercent,
		contextLimit: model.context_limit,
	},
	pointTokens: (model.context_limit * compactionOverrideWindowPercent) / 100,
});
const mockCompactionTriggersByOrganizationID = new Map([
	[
		MockChatModel.organization_id,
		organizationTriggerFor(MockCompactionChatModel),
	],
]);
const mockLargeCompactionModel = {
	...MockCompactionChatModel,
	context_limit: 160_000,
};
const mockGPT = {
	...MockChatModel,
	model: "gpt-4o",
	display_name: "GPT-4o",
	context_limit: 128000,
	compression_threshold: 80,
};
const mockSonnet = {
	...MockChatModel,
	id: "model-2",
	ai_provider_id: "provider-anthropic",
	model: "claude-sonnet",
	display_name: "Claude Sonnet 4.5",
	context_limit: 1_000_000,
};
const mockModels: TypesGen.ChatModel[] = [
	mockGPT,
	mockSonnet,
	{
		...MockChatModel,
		id: "model-3",
		model: "gpt-3.5",
		display_name: "GPT-3.5 (Disabled)",
		enabled: false,
	},
];
const mockCatalog = [
	...mockModels,
	{
		...mockSonnet,
		id: "opus",
		model: "claude-opus",
		display_name: "Claude Opus 4.6",
		context_limit: 200_000,
	},
	{
		...mockSonnet,
		id: "haiku",
		model: "claude-haiku",
		display_name: "Claude Haiku 4.5",
		context_limit: 200_000,
	},
	{
		...MockChatModel,
		id: "gpt-mini",
		model: "gpt-5-mini",
		display_name: "GPT-5 mini",
		context_limit: 400_000,
	},
	{
		...MockChatModel,
		id: "gpt",
		model: "gpt-5.1",
		display_name: "GPT-5.1",
		context_limit: 400_000,
	},
];
const mockOverrides = [
	{ model_config_id: "model-1", threshold_percent: 90 },
	{ model_config_id: "model-2", threshold_percent: 55 },
	{ model_config_id: "gpt-mini", threshold_percent: 100 },
	{ model_config_id: "opus", threshold_percent: 62 },
];

const meta = {
	title: "pages/AgentsPage/UserCompactionThresholdSettings",
	component: UserCompactionThresholdSettings,
	decorators: [withToaster, withAuthProvider, withDashboardProvider],
	args: {
		models: mockModels,
		providerInfoByID: new Map([
			["provider-1", { provider: "openai", displayName: "OpenAI", icon: "" }],
			[
				"provider-anthropic",
				{ provider: "anthropic", displayName: "Anthropic", icon: "" },
			],
		]),
		organizations: [mockModelsOrganization],
		compactionTriggersByOrganizationID: new Map(),
		compactionTriggerLoadErrors: [],
		isLoadingModels: false,
		thresholds: [],
		isThresholdsLoading: false,
		thresholdsError: undefined,
		onSaveThreshold: fn(async () => undefined),
		onResetThreshold: fn(async () => undefined),
	},
	parameters: { user: MockUserOwner },
	render: function Settings(args) {
		const [thresholds, setThresholds] = useState(args.thresholds);
		return (
			<div className="mx-auto max-w-3xl">
				<UserCompactionThresholdSettings
					{...args}
					thresholds={thresholds}
					onSaveThreshold={async (id, value) => {
						await args.onSaveThreshold(id, value);
						setThresholds((current) => [
							...(current ?? []).filter((item) => item.model_config_id !== id),
							{ model_config_id: id, threshold_percent: value },
						]);
					}}
					onResetThreshold={async (id) => {
						await args.onResetThreshold(id);
						setThresholds((current) =>
							current?.filter((item) => item.model_config_id !== id),
						);
					}}
				/>
			</div>
		);
	},
} satisfies Meta<typeof UserCompactionThresholdSettings>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
	args: { models: mockCatalog, thresholds: mockOverrides },
};

export const SliderKeyboardFocus: Story = {
	play: async () => {
		await userEvent.tab();
	},
};

export const UnknownContextWindow: Story = {
	args: { models: [{ ...mockGPT, context_limit: 0 }] },
};

export const DuplicateModelNames: Story = {
	args: {
		models: [
			{ ...mockSonnet, display_name: "Assistant" },
			{ ...mockGPT, display_name: "Assistant" },
			{
				...mockGPT,
				id: "mini",
				model: "gpt-4o-mini",
				display_name: "Assistant",
			},
		],
	},
};

export const ConfiguredProviderIcon: Story = {
	args: {
		models: [mockGPT],
		providerInfoByID: new Map([
			[
				"provider-1",
				{
					provider: "openai",
					displayName: "DeepSeek",
					icon: "/icon/widgets.svg",
				},
			],
		]),
	},
};

export const OrganizationCompactionTriggerWarning: Story = {
	args: {
		models: [...mockModels, MockCompactionChatModel],
		compactionTriggersByOrganizationID: mockCompactionTriggersByOrganizationID,
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: /Organization override for GPT-4o/i,
			}),
		);
	},
};

export const OrganizationTriggerWarningAtDisabledThreshold: Story = {
	args: {
		models: [...mockModels, mockLargeCompactionModel],
		thresholds: [{ model_config_id: "model-1", threshold_percent: 100 }],
		compactionTriggersByOrganizationID: new Map([
			[
				MockChatModel.organization_id,
				organizationTriggerFor(mockLargeCompactionModel),
			],
		]),
	},
};

export const OrganizationTriggerBeyondModelWindow: Story = {
	args: {
		models: [{ ...mockGPT, context_limit: 10_000 }, MockCompactionChatModel],
		thresholds: [{ model_config_id: "model-1", threshold_percent: 100 }],
		compactionTriggersByOrganizationID: mockCompactionTriggersByOrganizationID,
	},
	play: OrganizationCompactionTriggerWarning.play,
};

export const CompactionTriggersLoadError: Story = {
	args: {
		thresholds: [{ model_config_id: "model-1", threshold_percent: 100 }],
		compactionTriggerLoadErrors: [
			{
				organizationID: mockModelsOrganization.id,
				error: new Error("Network error"),
			},
		],
	},
};

export const Loading: Story = {
	args: { thresholds: undefined, isThresholdsLoading: true },
};

const changeThreshold = async (canvasElement: HTMLElement) => {
	const input = within(canvasElement).getByRole("textbox", {
		name: /GPT-4o compaction threshold/i,
	});
	await userEvent.clear(input);
	await userEvent.type(input, "50");
};

export const RowSaveFailure: Story = {
	args: {
		onSaveThreshold: fn(async () => {
			throw new Error("Network error");
		}),
	},
	play: async ({ canvasElement }) => {
		await changeThreshold(canvasElement);
		await within(canvasElement).findByRole(
			"button",
			{ name: /Retry saving GPT-4o/ },
			{ timeout: 4000 },
		);
	},
};

export const PendingRowSave: Story = {
	args: { onSaveThreshold: fn(() => new Promise<void>(() => {})) },
	play: async ({ canvasElement }) => {
		await changeThreshold(canvasElement);
		await within(canvasElement).findByRole(
			"status",
			{ name: /Saving GPT-4o/ },
			{ timeout: 4000 },
		);
	},
};

export const SavedRow: Story = {
	play: async ({ canvasElement }) => {
		await changeThreshold(canvasElement);
		await screen.findByText("Compaction settings saved", {}, { timeout: 4000 });
	},
};

export const UnsavedLeaveDialog: Story = {
	decorators: [
		(Story) => (
			<>
				<Link to="/general">General settings</Link>
				<Story />
			</>
		),
	],
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/compaction" },
			routing: [
				{ path: "/compaction", useStoryElement: true },
				{ path: "/general", element: <h1>General settings</h1> },
			],
		}),
	},
	args: RowSaveFailure.args,
	play: async ({ canvasElement }) => {
		await changeThreshold(canvasElement);
		const canvas = within(canvasElement);
		await canvas.findByRole(
			"button",
			{ name: /Retry saving GPT-4o/ },
			{ timeout: 4000 },
		);
		await userEvent.click(
			canvas.getByRole("link", { name: "General settings" }),
		);
	},
};

export const OrganizationFilter: Story = {
	args: {
		models: [
			...mockCatalog,
			...mockCatalog.map((model) => ({
				...model,
				organization_id: mockPlatformOrganization.id,
				id: `platform-${model.id}`,
				compression_threshold: 60,
			})),
		],
		organizations: [mockModelsOrganization, mockPlatformOrganization],
		thresholds: mockOverrides,
	},
};

export const AllOrganizations: Story = {
	args: OrganizationFilter.args,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: "Remove organization:coder",
			}),
		);
	},
};

export const ProviderFilter: Story = {
	args: OrganizationFilter.args,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.type(
			canvas.getByRole("combobox", { name: "Search and filter models…" }),
			"provider:",
		);
		await userEvent.click(
			await screen.findByRole("option", { name: "Anthropic" }),
		);
		await userEvent.keyboard("{Escape}");
	},
};

export const NoMatches: Story = {
	args: OrganizationFilter.args,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.type(
			canvas.getByRole("combobox", { name: "Search and filter models…" }),
			"no matches",
		);
		await canvas.findByRole("button", { name: "Clear filters" });
	},
};

export const LongListNarrowViewport: Story = {
	args: {
		models: Array.from({ length: 12 }, (_, index) => ({
			...mockGPT,
			id: `model-long-list-${index}`,
			display_name: `GPT-4o model ${index + 1}`,
		})),
	},
	parameters: { pixel: { matrix: { viewports: ["tablet"] } } },
	globals: { viewport: { value: "ipad" } },
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Next page" }),
		);
	},
};

export const Mobile: Story = {
	args: OrganizationFilter.args,
	parameters: { pixel: { matrix: { viewports: ["phone"] } } },
	globals: { viewport: { value: "iphone12" } },
};

export const NoEnabledModels: Story = { args: { models: [] } };

export const ErrorState: Story = {
	name: "Error",
	args: {
		thresholds: undefined,
		thresholdsError: new Error("Failed to load thresholds"),
	},
};

export const ThresholdRefreshError: Story = {
	args: {
		thresholds: mockOverrides,
		thresholdsError: new Error("Failed to refresh thresholds"),
	},
};

export const ModelLoadErrorWhileLoading: Story = {
	args: {
		models: [],
		isLoadingModels: true,
		modelsError: new Error("Failed to load models from one organization"),
	},
};

export const ModelLoadError: Story = {
	args: { models: [], modelsError: new Error("Failed to load models") },
};

export const PartialModelLoadError: Story = {
	args: {
		modelsError: new Error("Failed to load models from one organization"),
	},
};
