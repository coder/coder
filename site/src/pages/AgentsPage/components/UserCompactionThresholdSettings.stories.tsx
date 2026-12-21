import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Link } from "react-router";
import { fn, screen, userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import type * as TypesGen from "#/api/typesGenerated";
import {
	MockChatModel,
	MockChatModelProviderDescriptor,
	MockCompactionChatModel,
	MockCompactionOrganization,
	MockCompactionOverrides,
	MockPersonalClaudeChatModel,
	MockPersonalDefaultChatModel,
} from "#/testHelpers/chatModels";
import { MockOrganization2, MockUserOwner } from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { catalogFor } from "./compactionFixtures";
import { UserCompactionThresholdSettings } from "./UserCompactionThresholdSettings";

const mockOverride = {
	data: MockCompactionOverrides,
	error: null,
};
const mockLargeCompactionModel = {
	...MockCompactionChatModel,
	context_limit: 160_000,
};
const mockGPT = {
	...MockChatModel,
	model: "gpt-4o",
	display_name: "GPT-4o",
	context_limit: 128_000,
	compression_threshold: 80,
};
const mockSonnet = {
	...MockPersonalClaudeChatModel,
	model: "claude-sonnet",
	display_name: "Claude Sonnet 4.5",
	context_limit: 1_000_000,
};
const mockModels: TypesGen.ChatModel[] = [
	{ ...mockGPT, is_default: true },
	mockSonnet,
	{
		...MockChatModel,
		id: "model-3",
		model: "gpt-3.5",
		display_name: "GPT-3.5 (Disabled)",
		enabled: false,
	},
];

const meta = {
	title: "pages/AgentsPage/UserCompactionThresholdSettings",
	component: UserCompactionThresholdSettings,
	decorators: [withAuthProvider, withDashboardProvider],
	args: {
		...catalogFor(mockModels),
		isLoadingModels: false,
		thresholds: [],
		isThresholdsLoading: false,
		thresholdsError: undefined,
		onSaveThreshold: fn(async () => undefined),
		onResetThreshold: fn(async () => undefined),
	},
	parameters: {
		user: MockUserOwner,
	},
	render: function Settings(args) {
		const [thresholds, setThresholds] = useState(args.thresholds);
		return (
			<UserCompactionThresholdSettings
				{...args}
				thresholds={thresholds}
				onSaveThreshold={async (id, value) => {
					await args.onSaveThreshold(id, value);
					setThresholds((current) => [
						...(current ?? []).filter((entry) => entry.model_config_id !== id),
						{ model_config_id: id, threshold_percent: value },
					]);
				}}
				onResetThreshold={async (id) => {
					await args.onResetThreshold(id);
					setThresholds((current) =>
						current?.filter((entry) => entry.model_config_id !== id),
					);
				}}
			/>
		);
	},
} satisfies Meta<typeof UserCompactionThresholdSettings>;

export default meta;
type Story = StoryObj<typeof meta>;

// The click inside userEvent.type closes the Radix tooltip, and it reopens
// only on a fresh pointer enter.
const reopenTooltip = async (element: HTMLElement) => {
	await userEvent.unhover(element);
	await userEvent.hover(element);
};

export const Default: Story = {
	args: {
		...catalogFor([MockPersonalDefaultChatModel]),
		thresholds: [
			{
				model_config_id: MockPersonalDefaultChatModel.id,
				threshold_percent: 60,
			},
		],
	},
};

export const InvalidThreshold: Story = {
	args: Default.args,
	play: async ({ canvasElement }) => {
		const input = within(canvasElement).getByRole("textbox", {
			name: /^GPT 4\.1 Mini compaction threshold for /,
		});
		await userEvent.clear(input);
		await userEvent.type(input, "150");
	},
};

export const ContextWindowTracksDraft: Story = {
	name: "Context Window Tracks Draft",
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const gpt4oInput = await canvas.findByRole("textbox", {
			name: /^GPT-4o compaction threshold for /,
		});

		// 128K window: default 80% compacts at ~102K, the draft moves it to ~64K.
		await userEvent.type(gpt4oInput, "50");
	},
};

export const UnknownContextWindow: Story = {
	args: {
		...catalogFor([{ ...mockGPT, context_limit: 0 }]),
	},
};

export const DuplicateModelNames: Story = {
	args: {
		...catalogFor(
			[
				{ ...mockGPT, display_name: "Assistant", is_default: true },
				{
					...mockGPT,
					id: "backup",
					ai_provider_id: "backup",
					display_name: "Assistant",
				},
				{ ...mockGPT, id: "east", ai_provider_id: "missing-east" },
				{ ...mockGPT, id: "west", ai_provider_id: "missing-west" },
				{
					...mockGPT,
					id: "mini",
					model: "gpt-4o-mini",
					display_name: "Assistant",
				},
			],
			{
				providers: [
					MockChatModelProviderDescriptor,
					{ ...MockChatModelProviderDescriptor, id: "backup" },
				],
			},
		),
	},
};

export const ConfiguredProviderIcon: Story = {
	args: {
		...catalogFor([mockGPT], {
			providers: [
				{
					...MockChatModelProviderDescriptor,
					display_name: "DeepSeek",
					icon: "/icon/widgets.svg",
				},
			],
		}),
	},
};

export const EmptyOrganizationDisplayNameFallsBackToName: Story = {
	args: {
		...catalogFor(mockModels, {
			organizations: [{ ...MockCompactionOrganization, display_name: "" }],
		}),
		thresholds: [{ model_config_id: mockGPT.id, threshold_percent: 90 }],
	},
};

export const MultipleUnsavedRows: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.type(
			await canvas.findByRole("textbox", {
				name: /^GPT-4o compaction threshold for /,
			}),
			"95",
		);
		await userEvent.type(
			await canvas.findByRole("textbox", {
				name: /^Claude Sonnet 4\.5 compaction threshold for /,
			}),
			"50",
		);
	},
};

export const WithOverrides: Story = {
	args: {
		thresholds: [
			{ model_config_id: mockGPT.id, threshold_percent: 90 },
			{ model_config_id: mockSonnet.id, threshold_percent: 50 },
		],
	},
};

export const DisableCompactionWarning: Story = {
	name: "100% Disable Compaction Warning",
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const gpt4oInput = await canvas.findByRole("textbox", {
			name: /^GPT-4o compaction threshold for /,
		});

		await userEvent.type(gpt4oInput, "100");
		await reopenTooltip(gpt4oInput);
	},
};

export const DisableCompactionWithOverridesLoadError: Story = {
	name: "100% Disable Compaction Warning With Overrides Load Error",
	args: {
		...catalogFor(mockModels, {
			overrides: [
				{
					data: undefined,
					error: new Error("Network Error"),
				},
			],
		}),
	},
	play: DisableCompactionWarning.play,
};

export const OrganizationCompactionTriggerWarning: Story = {
	args: {
		...catalogFor([...mockModels, MockCompactionChatModel], {
			overrides: [mockOverride],
		}),
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: /^Organization override for GPT-4o/,
			}),
		);
	},
};

export const OrganizationTriggerWarningAtDisabledThreshold: Story = {
	args: {
		...catalogFor([...mockModels, mockLargeCompactionModel], {
			overrides: [mockOverride],
		}),
	},
	play: DisableCompactionWarning.play,
};

const mockSmallWindowCatalog = catalogFor(
	[{ ...mockGPT, context_limit: 10_000 }, MockCompactionChatModel],
	{ overrides: [mockOverride] },
);

export const OrganizationTriggerBeyondModelWindow: Story = {
	args: {
		...mockSmallWindowCatalog,
		thresholds: [{ model_config_id: mockGPT.id, threshold_percent: 100 }],
	},
	play: OrganizationCompactionTriggerWarning.play,
};

export const DisableCompactionBeyondOrganizationPoint: Story = {
	args: mockSmallWindowCatalog,
	play: DisableCompactionWarning.play,
};

export const CompactionTriggersLoadError: Story = {
	args: {
		...catalogFor(
			[
				...mockModels,
				{
					...mockGPT,
					id: "model-organization-2",
					organization_id: MockOrganization2.id,
				},
			],
			{
				organizations: [MockCompactionOrganization, MockOrganization2],
				overrides: [
					{ data: { overrides: [] }, error: null },
					{
						data: undefined,
						error: new Error("Network Error"),
					},
				],
			},
		),
	},
};

export const Loading: Story = {
	args: {
		isThresholdsLoading: true,
		thresholds: undefined,
	},
};

export const RowSaveFailure: Story = {
	name: "Row Save Failure",
	args: {
		onSaveThreshold: fn(async (modelId: string) => {
			if (modelId === mockSonnet.id) {
				throw new Error("Network error");
			}
		}),
	},
	play: async ({ canvasElement }) => {
		const claudeRow = within(
			within(canvasElement).getByRole("row", { name: /Claude Sonnet 4\.5/ }),
		);
		await userEvent.type(claudeRow.getByRole("textbox"), "55");
		await userEvent.click(claudeRow.getByRole("button", { name: /^Save / }));
		await claudeRow.findByText("Network error");
	},
};

const selectOrganization = async (
	canvasElement: HTMLElement,
	current: string,
	next: string,
) => {
	await userEvent.click(
		await within(canvasElement).findByRole("combobox", {
			name: `Organization ${current}`,
		}),
	);
	await userEvent.click(
		await screen.findByRole("option", { name: (name) => name.endsWith(next) }),
	);
};

export const OrganizationFilter: Story = {
	args: {
		...catalogFor(
			[mockGPT, { ...mockSonnet, organization_id: MockOrganization2.id }],
			{ organizations: [MockCompactionOrganization, MockOrganization2] },
		),
	},
	play: async ({ canvasElement }) => {
		await selectOrganization(
			canvasElement,
			MockCompactionOrganization.display_name,
			MockOrganization2.display_name,
		);
	},
};

export const OrganizationFilterPreservesDraft: Story = {
	args: OrganizationFilter.args,
	play: async ({ canvasElement }) => {
		await userEvent.type(
			await within(canvasElement).findByRole("textbox", {
				name: /^GPT-4o compaction threshold for /,
			}),
			"95",
		);
		await selectOrganization(
			canvasElement,
			MockCompactionOrganization.display_name,
			MockOrganization2.display_name,
		);
		await selectOrganization(
			canvasElement,
			MockOrganization2.display_name,
			MockCompactionOrganization.display_name,
		);
	},
};

export const SavedRow: Story = {
	play: async ({ canvasElement }) => {
		const row = within(
			within(canvasElement).getByRole("row", { name: /GPT-4o/i }),
		);
		await userEvent.type(row.getByRole("textbox"), "90");
		await userEvent.click(row.getByRole("button", { name: /^Save / }));
		await row.findByText("Saved");
	},
};

export const ClearedOverrideDraft: Story = {
	args: {
		thresholds: [{ model_config_id: mockGPT.id, threshold_percent: 90 }],
	},
	play: async ({ canvasElement }) => {
		const row = within(
			within(canvasElement).getByRole("row", { name: /GPT-4o/i }),
		);
		await userEvent.clear(row.getByRole("textbox"));
	},
};

export const PendingRowSave: Story = {
	args: {
		onSaveThreshold: fn(() => new Promise<void>(() => {})),
	},
	play: async ({ canvasElement }) => {
		const row = within(
			within(canvasElement).getByRole("row", { name: /GPT-4o/i }),
		);
		await userEvent.type(row.getByRole("textbox"), "90");
		await userEvent.click(row.getByRole("button", { name: /^Save / }));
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
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.type(
			await canvas.findByRole("textbox", {
				name: /^GPT-4o compaction threshold for /,
			}),
			"95",
		);
		await userEvent.click(
			canvas.getByRole("link", { name: "General settings" }),
		);
	},
};

export const LongListNarrowViewport: Story = {
	args: {
		...catalogFor(
			Array.from({ length: 12 }, (_, index) => ({
				...mockGPT,
				id: `model-long-list-${index}`,
				display_name: `GPT-4o model ${index + 1}`,
			})),
		),
	},
	parameters: { pixel: { matrix: { viewports: ["tablet"] } } },
	globals: { viewport: { value: "ipad" } },
	play: async ({ canvasElement }) => {
		await userEvent.type(
			await within(canvasElement).findByRole("textbox", {
				name: /^GPT-4o model 1 compaction threshold for /,
			}),
			"95",
		);
	},
};

export const MobileEditedRow: Story = {
	args: {
		...catalogFor([mockGPT]),
	},
	parameters: { pixel: { matrix: { viewports: ["phone"] } } },
	globals: { viewport: { value: "iphone12" } },
	play: async ({ canvasElement }) => {
		await userEvent.type(
			await within(canvasElement).findByRole("textbox", {
				name: /^GPT-4o compaction threshold for /,
			}),
			"95",
		);
	},
};

export const NoEnabledModels: Story = {
	args: {
		...catalogFor([]),
	},
};

export const ErrorState: Story = {
	name: "Error",
	args: {
		thresholds: undefined,
		thresholdsError: new Error("Failed to load thresholds"),
	},
};

export const ThresholdRefreshError: Story = {
	args: {
		...WithOverrides.args,
		thresholdsError: new Error("Failed to refresh thresholds"),
	},
};

export const ModelLoadErrorWhileLoading: Story = {
	args: {
		...catalogFor([]),
		isLoadingModels: true,
		modelsError: new Error("Failed to load models from one organization"),
	},
};

export const ModelLoadError: Story = {
	args: {
		...catalogFor([]),
		modelsError: new Error("Failed to load models"),
	},
};

export const PartialModelLoadError: Story = {
	args: {
		modelsError: new Error("Failed to load models from one organization"),
	},
};
