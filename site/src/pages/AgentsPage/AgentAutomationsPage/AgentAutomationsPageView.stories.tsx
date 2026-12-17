import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen, spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import type {
	ChatAutomation,
	ChatAutomationRunResult,
} from "#/api/typesGenerated";
import { Toaster } from "#/components/Toaster/Toaster";
import {
	MockChatAutomation,
	MockEventChatAutomation,
	MockNewChatAutomation,
} from "#/testHelpers/chatEntities";
import {
	MockDefaultOrganization,
	MockOrganization2,
	mockApiError,
} from "#/testHelpers/entities";
import { AgentAutomationsPageView } from "./AgentAutomationsPageView";

const MockScheduledAutomation: ChatAutomation = {
	...MockChatAutomation,
	schedule_next_run_at: "2026-12-17T09:05:00Z",
	next_run_times: ["2026-12-17T09:05:00Z", "2026-12-17T09:10:00Z"],
	last_run: {
		at: "2026-12-17T09:00:00Z",
		outcome: "accepted",
		reason: "",
		chat_id: MockChatAutomation.target_chat_id,
		unaccepted_count: 0,
	},
};

const MockDisabledAutomation: ChatAutomation = {
	...MockChatAutomation,
	enabled: false,
};

const MockSkippedAutomation: ChatAutomation = {
	...MockNewChatAutomation,
	last_run: {
		at: "2026-12-17T08:00:00Z",
		outcome: "skipped",
		reason: "overlap",
		chat_id: null,
		unaccepted_count: 2,
	},
};

const MockRefusedAutomation: ChatAutomation = {
	...MockEventChatAutomation,
	last_run: {
		at: "2026-12-17T08:30:00Z",
		outcome: "refused",
		reason: "target_archived",
		chat_id: null,
		unaccepted_count: 1,
	},
};

const MockSecondOrganizationAutomation: ChatAutomation = {
	...MockNewChatAutomation,
	organization_id: MockOrganization2.id,
};

const MockUnavailableTargetAutomation: ChatAutomation = {
	...MockChatAutomation,
	id: "unavailable-target",
	name: "Weekly dependency review",
	prompt: "Review dependency updates and summarize security fixes.",
	organization_id: MockOrganization2.id,
	schedule_cron: "0 9 * * 1",
	schedule_time_zone: "America/New_York",
	target_chat: null,
};

const meta = {
	title: "pages/AgentsPage/AgentAutomationsPageView",
	component: AgentAutomationsPageView,
	args: {
		automations: [
			MockScheduledAutomation,
			MockNewChatAutomation,
			MockEventChatAutomation,
		],
		organizations: [MockDefaultOrganization],
		permissions: {
			[`${MockChatAutomation.id}:run`]: true,
			[`${MockChatAutomation.id}:update`]: true,
			[`${MockChatAutomation.id}:delete`]: true,
			[`${MockNewChatAutomation.id}:run`]: false,
			[`${MockNewChatAutomation.id}:update`]: true,
			[`${MockNewChatAutomation.id}:delete`]: true,
			[`${MockEventChatAutomation.id}:run`]: true,
			[`${MockEventChatAutomation.id}:update`]: true,
			[`${MockEventChatAutomation.id}:delete`]: true,
		},
		isCheckingPermissions: false,
		permissionsError: undefined,
		onRetryPermissions: fn(),
		onUpdateSettled: fn(),
		isLoading: false,
		loadErrors: [],
		onRetry: fn(),
		onMenuTrigger: fn(),
		onDeleteAutomation: fn(),
	},
	decorators: [
		(Story) => (
			<div className="mx-auto w-full max-w-3xl p-4 pt-8">
				<Story />
				<Toaster />
			</div>
		),
	],
} satisfies Meta<typeof AgentAutomationsPageView>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const ActionsMenuOpen: Story = {
	play: async ({ canvasElement }) => {
		within(canvasElement)
			.getByRole("button", { name: "More actions for Daily PR review" })
			.focus();
		await userEvent.keyboard("{ArrowDown}");
		await screen.findByRole("menuitem", { name: "Run now" });
	},
};

export const DisabledActionsMenuOpen: Story = {
	...ActionsMenuOpen,
	args: {
		automations: [MockDisabledAutomation],
	},
};

export const EventActionsMenuOpen: Story = {
	play: async ({ canvasElement }) => {
		within(canvasElement)
			.getByRole("button", {
				name: `More actions for ${MockEventChatAutomation.name}`,
			})
			.focus();
		await userEvent.keyboard("{ArrowDown}");
		await screen.findByRole("menuitem", { name: "Run now" });
	},
};

export const ReadOnlyActionsMenuOpen: Story = {
	...ActionsMenuOpen,
	args: { permissions: {} },
};

export const CheckingPermissions: Story = {
	...ActionsMenuOpen,
	args: { permissions: undefined, isCheckingPermissions: true },
};

export const PermissionsError: Story = {
	...ActionsMenuOpen,
	args: {
		permissions: undefined,
		permissionsError: mockApiError({
			message: "Could not load automation permissions.",
		}),
	},
};

export const RunPending: Story = {
	beforeEach: () => {
		let finishRun: (result: ChatAutomationRunResult) => void = () => {};
		spyOn(API.experimental, "runChatAutomation").mockReturnValue(
			new Promise<ChatAutomationRunResult>((resolve) => {
				finishRun = resolve;
			}),
		);
		return () => finishRun({ outcome: "accepted", reason: "", chat_id: null });
	},
	play: async ({ canvasElement }) => {
		const trigger = within(canvasElement).getByRole("button", {
			name: `More actions for ${MockChatAutomation.name}`,
		});
		await userEvent.click(trigger);
		await userEvent.click(screen.getByRole("menuitem", { name: "Run now" }));
		await userEvent.keyboard("{Escape}");
		trigger.focus();
		await userEvent.keyboard("{ArrowDown}");
		await screen.findByRole("menuitem", { name: "Run now" });
	},
};

export const RunRefused: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "runChatAutomation").mockResolvedValue({
			outcome: "refused",
			reason: "model_unavailable",
			chat_id: null,
		});
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: `More actions for ${MockChatAutomation.name}`,
			}),
		);
		await userEvent.click(screen.getByRole("menuitem", { name: "Run now" }));
		await screen.findByText("Automation run refused.");
	},
};

export const RunOutcomes: Story = {
	args: {
		automations: [
			MockScheduledAutomation,
			MockSkippedAutomation,
			MockRefusedAutomation,
		],
	},
};

export const FilterMenuOpen: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("combobox", {
				name: "Search and filter automations…",
			}),
		);
	},
};

export const Filtered: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.type(
			within(canvasElement).getByRole("combobox", {
				name: "Search and filter automations…",
			}),
			"release{Enter}",
		);
	},
};

export const NoMatchingAutomations: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.type(
			within(canvasElement).getByRole("combobox", {
				name: "Search and filter automations…",
			}),
			"no matching automation{Enter}",
		);
	},
};

export const FiltersApplied: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("combobox", {
				name: "Search and filter automations…",
			}),
		);
		await userEvent.click(
			await screen.findByRole("option", { name: "Disabled" }),
		);
	},
};

export const Empty: Story = {
	args: { automations: [] },
};

export const Loading: Story = {
	args: { automations: [], isLoading: true },
};

export const LoadError: Story = {
	args: {
		automations: [],
		loadErrors: [
			{
				organization: MockDefaultOrganization,
				error: mockApiError({ message: "Could not load automations." }),
				isRetrying: false,
			},
		],
	},
};

export const PartialLoadError: Story = {
	args: {
		organizations: [MockDefaultOrganization, MockOrganization2],
		loadErrors: [
			{
				organization: MockOrganization2,
				error: mockApiError({ message: "Could not load automations." }),
				isRetrying: false,
			},
		],
	},
};

export const PartialLoadErrorNoMatches: Story = {
	...PartialLoadError,
	play: NoMatchingAutomations.play,
};

export const LoadingAnotherOrganization: Story = {
	args: {
		organizations: [MockDefaultOrganization, MockOrganization2],
		isLoading: true,
	},
};

export const RefetchError: Story = {
	...FiltersApplied,
	args: {
		loadErrors: [
			{
				organization: MockDefaultOrganization,
				error: mockApiError({ message: "Could not refresh automations." }),
				isRetrying: true,
			},
		],
	},
};

export const MultipleOrganizations: Story = {
	args: {
		organizations: [MockDefaultOrganization, MockOrganization2],
		automations: [
			MockChatAutomation,
			MockSecondOrganizationAutomation,
			MockUnavailableTargetAutomation,
		],
	},
};

export const Mobile: Story = {
	globals: { viewport: { value: "iphone12", isRotated: false } },
};

export const EmptyMobile: Story = {
	...Empty,
	globals: { viewport: { value: "iphone12", isRotated: false } },
};
