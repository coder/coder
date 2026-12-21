import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { fn, screen, userEvent, within } from "storybook/test";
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
	withToaster,
} from "#/testHelpers/storybook";
import { catalogFor } from "./compactionFixtures";
import { UserCompactionThresholdSettings } from "./UserCompactionThresholdSettings";

const mockPlatformOrganization = {
	...MockOrganization2,
	name: "platform-eng",
	display_name: "Platform Engineering",
	icon: "",
};
const mockOverride = {
	data: MockCompactionOverrides,
	error: null,
	isPending: false,
};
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
	...MockPersonalClaudeChatModel,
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
const mockThresholds = new Map([
	[mockGPT.id, 90],
	[mockSonnet.id, 55],
	["gpt-mini", 100],
	["opus", 62],
]);

const meta = {
	title: "pages/AgentsPage/UserCompactionThresholdSettings",
	component: UserCompactionThresholdSettings,
	decorators: [withToaster, withAuthProvider, withDashboardProvider],
	args: {
		catalog: catalogFor(mockModels),
		isLoading: false,
		thresholds: new Map<string, number>(),
		onSaveThreshold: fn(async () => undefined),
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
						setThresholds((current) => {
							const next = new Map(current);
							if (value === null) {
								next.delete(id);
							} else {
								next.set(id, value);
							}
							return next;
						});
					}}
				/>
			</div>
		);
	},
} satisfies Meta<typeof UserCompactionThresholdSettings>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
	args: { catalog: catalogFor(mockCatalog), thresholds: mockThresholds },
};

export const SingleModel: Story = {
	args: {
		catalog: catalogFor([MockPersonalDefaultChatModel]),
		thresholds: new Map([[MockPersonalDefaultChatModel.id, 60]]),
	},
};

export const InvalidThreshold: Story = {
	args: SingleModel.args,
	play: async ({ canvasElement }) => {
		const input = within(canvasElement).getByRole("textbox", {
			name: /GPT 4.1 Mini compaction threshold/,
		});
		await userEvent.clear(input);
		await userEvent.type(input, "150");
	},
};

export const SliderKeyboardFocus: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		canvas.getByRole("textbox", { name: /GPT-4o/ }).focus();
		await userEvent.tab({ shift: true });
	},
};

export const UnknownContextWindow: Story = {
	args: { catalog: catalogFor([{ ...mockGPT, context_limit: 0 }]) },
};

export const DuplicateModelNames: Story = {
	args: {
		catalog: catalogFor([
			{ ...mockSonnet, display_name: "Assistant" },
			{ ...mockGPT, display_name: "Assistant" },
			{ ...mockGPT, id: "east", ai_provider_id: "missing-east" },
			{ ...mockGPT, id: "west", ai_provider_id: "missing-west" },
			{
				...mockGPT,
				id: "mini",
				model: "gpt-4o-mini",
				display_name: "Assistant",
			},
		]),
	},
};

export const ConfiguredProviderIcon: Story = {
	args: {
		catalog: catalogFor([mockGPT], {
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

export const OrganizationCompactionTriggerWarning: Story = {
	args: {
		catalog: catalogFor([...mockModels, MockCompactionChatModel], {
			overrides: [mockOverride],
		}),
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
		catalog: catalogFor([...mockModels, mockLargeCompactionModel], {
			overrides: [mockOverride],
		}),
		thresholds: new Map([[mockGPT.id, 100]]),
	},
};

export const OrganizationTriggerBeyondModelWindow: Story = {
	args: {
		catalog: catalogFor(
			[{ ...mockGPT, context_limit: 10_000 }, MockCompactionChatModel],
			{ overrides: [mockOverride] },
		),
		thresholds: new Map([[mockGPT.id, 100]]),
	},
	play: OrganizationCompactionTriggerWarning.play,
};

export const CompactionTriggersLoadError: Story = {
	args: {
		thresholds: new Map([[mockGPT.id, 100]]),
		catalog: catalogFor(mockModels, {
			overrides: [
				{ ...mockOverride, data: undefined, error: new Error("Network error") },
			],
		}),
	},
};

export const Loading: Story = {
	args: { thresholds: undefined, isLoading: true },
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
		const canvas = within(canvasElement);
		canvas.getByRole("slider", { name: /GPT-4o/ }).focus();
		await userEvent.keyboard("{ArrowRight}");
	},
};

export const SavedRow: Story = {
	play: async ({ canvasElement }) => {
		await changeThreshold(canvasElement);
		await screen.findByText("Compaction settings saved", {}, { timeout: 4000 });
	},
};

export const OrganizationFilter: Story = {
	args: {
		catalog: catalogFor(
			[
				...mockCatalog,
				...mockCatalog.map((model) => ({
					...model,
					organization_id: mockPlatformOrganization.id,
					id: `platform-${model.id}`,
					compression_threshold: 60,
				})),
			],
			{ organizations: [MockCompactionOrganization, mockPlatformOrganization] },
		),
		thresholds: mockThresholds,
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

export const ProviderFilterOpen: Story = {
	args: OrganizationFilter.args,
	parameters: { pixel: { matrix: { viewports: ["phone", "desktop"] } } },
	play: async ({ canvasElement }) => {
		const search = within(canvasElement).getByRole("combobox", {
			name: "Search and filter models…",
		});
		await userEvent.type(search, "provider:");
	},
};

export const ProviderFilter: Story = {
	args: OrganizationFilter.args,
	play: async ({ canvasElement }) => {
		const search = within(canvasElement).getByRole("combobox", {
			name: "Search and filter models…",
		});
		for (const name of ["Anthropic", "OpenAI"]) {
			await userEvent.type(search, "provider:");
			await userEvent.click(await screen.findByRole("option", { name }));
		}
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
		await userEvent.keyboard("{Escape}");
		await canvas.findByRole("button", { name: "Clear filters" });
	},
};

export const LongListNarrowViewport: Story = {
	args: {
		catalog: catalogFor(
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

export const NoEnabledModels: Story = { args: { catalog: catalogFor([]) } };

export const ErrorState: Story = {
	name: "Error",
	args: {
		thresholds: undefined,
		thresholdsError: new Error("Failed to load thresholds"),
	},
};

export const ThresholdRefreshError: Story = {
	args: {
		thresholds: mockThresholds,
		thresholdsError: new Error("Failed to refresh thresholds"),
	},
};

export const ModelLoadErrorWhileLoading: Story = {
	args: {
		catalog: catalogFor([mockGPT], {
			overrides: [{ data: undefined, error: null, isPending: true }],
		}),
		isLoading: true,
		modelsError: new Error("Failed to load models from one organization"),
	},
};

export const ModelLoadError: Story = {
	args: {
		catalog: catalogFor([]),
		modelsError: new Error("Failed to load models"),
	},
};

export const PartialModelLoadError: Story = {
	args: {
		modelsError: new Error("Failed to load models from one organization"),
	},
};
