import type { Meta, StoryObj } from "@storybook/react-vite";
import dayjs from "dayjs";
import { fn, screen, spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import { chatAutomationPermissionKey } from "#/api/queries/chatAutomations";
import { usersKey } from "#/api/queries/users";
import type {
	ChatAutomation,
	ChatAutomationRunResult,
} from "#/api/typesGenerated";
import { Toaster } from "#/components/Toaster/Toaster";
import {
	MockChatAutomation,
	MockEventChatAutomation,
	MockNewChatAutomation,
	MockSecondOrganizationAutomation,
	MockStoppedEventChatAutomation,
} from "#/testHelpers/chatEntities";
import {
	MockDefaultOrganization,
	MockOrganization2,
	MockUserMember,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { AgentAutomationsPageView } from "./AgentAutomationsPageView";

const MockCoderOrganization = {
	...MockDefaultOrganization,
	display_name: "Coder",
};

const MockWeekdayAutomation: ChatAutomation = {
	...MockChatAutomation,
	name: "Test",
	prompt: "This is a test job :)",
	owner: { ...MockChatAutomation.owner, name: "John Doe" },
	schedule_cron: "0 9 * * 1-5",
	schedule_next_run_at: "2026-12-18T09:00:00Z",
	last_run: {
		at: "2026-12-17T09:00:00Z",
		outcome: "accepted",
		reason: "",
		chat_id: MockChatAutomation.target_chat_id,
		unaccepted_count: 0,
	},
};

const MockNightlyAutomation: ChatAutomation = {
	...MockNewChatAutomation,
	id: "nightly-audit",
	name: "Nightly dependency audit",
	prompt: "Opens a PR when lockfiles drift",
	owner: { ...MockNewChatAutomation.owner, name: "Priya Raman" },
	enabled: true,
	schedule_cron: "30 2 * * *",
	schedule_next_run_at: "2026-12-18T02:30:00Z",
	last_run: {
		at: "2026-12-17T02:30:00Z",
		outcome: "refused",
		reason: "model_unavailable",
		chat_id: null,
		unaccepted_count: 1,
	},
};

const MockWeeklyAutomation: ChatAutomation = {
	...MockChatAutomation,
	id: "weekly-triage",
	name: "Weekly triage summary",
	prompt: "Posts open issues in #eng-triage",
	owner_id: "marcus",
	owner: { id: "marcus", username: "marcus", name: "Marcus Lee" },
	enabled: false,
	schedule_cron: "0 8 * * 1",
	updated_at: "2026-12-09T14:00:00Z",
	last_run: {
		at: "2026-12-07T08:00:00Z",
		outcome: "accepted",
		reason: "",
		chat_id: MockChatAutomation.target_chat_id,
		unaccepted_count: 0,
	},
};

const MockReleaseNotesAutomation: ChatAutomation = {
	...MockNewChatAutomation,
	name: "Release notes draft",
	prompt: "Summarizes merged PRs by label",
	owner_id: "ana",
	owner: { id: "ana", username: "ana", name: "Ana Souza" },
	enabled: true,
	schedule_cron: "0 16 * * 5",
	schedule_next_run_at: "2026-12-18T16:00:00Z",
	created_at: "2026-12-17T08:00:00Z",
	updated_at: "2026-12-17T08:00:00Z",
};

const MockSkippedEvent: ChatAutomation = {
	...MockEventChatAutomation,
	last_run: {
		at: "2026-12-17T10:00:00Z",
		outcome: "skipped",
		reason: "chat_busy",
		chat_id: null,
		unaccepted_count: 1,
	},
};

const MockDisabledAutomation: ChatAutomation = {
	...MockChatAutomation,
	enabled: false,
};

const MockUnavailableTargetAutomation: ChatAutomation = {
	...MockChatAutomation,
	id: "unavailable-target",
	name: "Weekly dependency review",
	prompt: "Review dependency updates and summarize security fixes.",
	organization_id: MockOrganization2.id,
	schedule_cron: "0 9 * * 1",
	schedule_time_zone: "America/New_York",
	schedule_next_run_at: "2026-12-21T14:00:00Z",
	target_chat: null,
};

const MockLongTextOrganization = {
	...MockDefaultOrganization,
	display_name: "InternationalEngineeringAndPlatformOperations",
};

const MockLongTextAutomation: ChatAutomation = {
	...MockChatAutomation,
	name: "DailyDependencyReviewForInternationalEngineeringAndPlatformOperations",
	owner: {
		...MockChatAutomation.owner,
		name: "Alexandria Catherine Montgomery-Wellington",
	},
	prompt: [
		"Review dependency changes across the workspace.",
		...Array.from(
			{ length: 16 },
			(_, index) =>
				`${index + 1}. Check the release notes, compatibility requirements, and security advisories. Summarize the impact and recommend the next action without modifying any files.`,
		),
	].join("\n\n"),
};

const meta = {
	title: "pages/AgentsPage/AgentAutomationsPageView",
	component: AgentAutomationsPageView,
	parameters: { user: MockUserOwner },
	args: {
		now: Date.parse("2026-12-17T12:00:00Z"),
		filter: { query: "", update: fn() },
		automations: [MockChatAutomation, MockNewChatAutomation, MockSkippedEvent],
		organizations: [MockDefaultOrganization],
		permissions: {
			[chatAutomationPermissionKey(MockChatAutomation, "run")]: true,
			[chatAutomationPermissionKey(MockChatAutomation, "update")]: true,
			[chatAutomationPermissionKey(MockChatAutomation, "delete")]: true,
			[chatAutomationPermissionKey(MockNewChatAutomation, "run")]: false,
			[chatAutomationPermissionKey(MockNewChatAutomation, "update")]: true,
			[chatAutomationPermissionKey(MockNewChatAutomation, "delete")]: true,
		},
		isCheckingPermissions: false,
		permissionsError: undefined,
		onRetryPermissions: fn(),
		onFocusLost: fn(),
		isLoading: false,
		loadErrors: [],
		onRetry: fn(),
		onMenuTrigger: fn(),
		onDeleteAutomation: fn(),
	},
	decorators: [
		withAuthProvider,
		withDashboardProvider,
		(Story) => (
			<div className="mx-auto w-full max-w-4xl pt-8">
				<Story />
				<Toaster />
			</div>
		),
	],
} satisfies Meta<typeof AgentAutomationsPageView>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const LongText: Story = {
	args: {
		automations: [MockLongTextAutomation],
		organizations: [MockLongTextOrganization],
	},
};

export const FullPrompt: Story = {
	...LongText,
	play: async ({ canvasElement }) => {
		within(canvasElement)
			.getByRole("button", { name: /^Review dependency changes/ })
			.focus();
		await screen.findByRole("dialog");
	},
};

export const FullPromptMobile: Story = {
	...FullPrompt,
	globals: { viewport: { value: "iphone12", isRotated: false } },
};

export const Schedules: Story = {
	args: {
		organizations: [MockCoderOrganization],
		automations: [
			MockWeekdayAutomation,
			MockNightlyAutomation,
			MockWeeklyAutomation,
			MockReleaseNotesAutomation,
		],
		permissions: {
			...meta.args.permissions,
			[chatAutomationPermissionKey(MockWeeklyAutomation, "run")]: false,
			[chatAutomationPermissionKey(MockWeeklyAutomation, "update")]: true,
			[chatAutomationPermissionKey(MockWeeklyAutomation, "delete")]: true,
			[chatAutomationPermissionKey(MockReleaseNotesAutomation, "run")]: false,
			[chatAutomationPermissionKey(MockReleaseNotesAutomation, "update")]: true,
			[chatAutomationPermissionKey(MockReleaseNotesAutomation, "delete")]: true,
		},
	},
};

export const RunFailureReason: Story = {
	...Schedules,
	play: async ({ canvasElement }) => {
		within(canvasElement).getByRole("button", { name: "Failed" }).focus();
		await screen.findByText("model unavailable");
	},
};

export const StoppedCoderEvent: Story = {
	args: {
		automations: [MockStoppedEventChatAutomation],
	},
	parameters: { experiments: ["mcp-server-producer-events"] },
	play: async ({ canvasElement }) => {
		within(canvasElement).getByRole("button", { name: "Failed" }).focus();
		await screen.findByRole("link", { name: "Open MCP events settings" });
	},
};

const MockStoppedMemberEventAutomation: ChatAutomation = {
	...MockStoppedEventChatAutomation,
	owner_id: MockUserMember.id,
	owner: {
		id: MockUserMember.id,
		username: MockUserMember.username,
		name: MockUserMember.name,
		avatar_url: "",
	},
};

export const StoppedCoderEventOfAnotherOwner: Story = {
	...StoppedCoderEvent,
	args: {
		automations: [MockStoppedMemberEventAutomation],
	},
	play: async ({ canvasElement }) => {
		within(canvasElement).getByRole("button", { name: "Failed" }).focus();
		await screen.findByText("This automation stopped");
	},
};

export const StoppedEventWithoutCoderEvents: Story = {
	args: {
		automations: [MockStoppedEventChatAutomation],
	},
	play: async ({ canvasElement }) => {
		within(canvasElement).getByRole("button", { name: "Failed" }).focus();
		await screen.findByText("This automation stopped");
	},
};

const MockMissingCoderEventAutomation: ChatAutomation = {
	...MockStoppedEventChatAutomation,
	last_run: {
		at: "2026-12-17T10:00:00Z",
		outcome: "refused",
		reason: "mcp_event_not_found",
		chat_id: null,
		unaccepted_count: 1,
	},
};

export const MissingCoderEvent: Story = {
	args: {
		automations: [MockMissingCoderEventAutomation],
	},
	parameters: { experiments: ["mcp-server-producer-events"] },
	play: async ({ canvasElement }) => {
		within(canvasElement).getByRole("button", { name: "Failed" }).focus();
		await screen.findByText("This automation stopped");
	},
};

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
	play: async (context) => {
		await ActionsMenuOpen.play?.(context);
		await userEvent.hover(screen.getByRole("menuitem", { name: "Run now" }));
		await screen.findByRole("tooltip", {
			name: "Enable this automation first.",
		});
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
	args: {
		permissions: Object.fromEntries(
			Object.keys(meta.args.permissions).map((key) => [key, false]),
		),
	},
};

export const CheckingPermissions: Story = {
	...ActionsMenuOpen,
	args: { permissions: undefined, isCheckingPermissions: true },
};

export const CheckingNewPermissions: Story = {
	args: {
		permissions: {
			[chatAutomationPermissionKey(MockChatAutomation, "run")]: true,
			[chatAutomationPermissionKey(MockChatAutomation, "update")]: true,
			[chatAutomationPermissionKey(MockChatAutomation, "delete")]: true,
		},
		isCheckingPermissions: true,
	},
	play: async ({ canvasElement }) => {
		within(canvasElement)
			.getByRole("button", {
				name: `More actions for ${MockNewChatAutomation.name}`,
			})
			.focus();
		await userEvent.keyboard("{ArrowDown}");
		await screen.findByRole("menuitem", { name: "Run now" });
	},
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

export const UpdatePending: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "updateChatAutomation").mockReturnValue(
			new Promise(() => {}),
		);
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("switch", {
				name: `Enabled for ${MockChatAutomation.name}`,
			}),
		);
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

export const FilterMenuOpen: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("combobox", {
				name: "Search and filter automations…",
			}),
		);
	},
};

export const OwnerFilterWithoutListPermission: Story = {
	parameters: { permissions: { viewAllUsers: false } },
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Filters" }),
		);
		await userEvent.click(await screen.findByRole("option", { name: "Owner" }));
		await screen.findByRole("button", {
			name: `${MockUserOwner.username} (you)`,
		});
	},
};

export const OwnerFilterWithListPermission: Story = {
	...OwnerFilterWithoutListPermission,
	parameters: {
		permissions: { viewAllUsers: true },
		queries: [
			{
				key: usersKey({ q: " include_system:true", limit: 25 }),
				data: { users: [MockUserOwner, MockUserMember], count: 2 },
			},
		],
	},
};

export const Filtered: Story = {
	args: {
		filter: { query: "release", update: fn() },
		automations: [MockNewChatAutomation],
	},
};

export const NoMatchingAutomations: Story = {
	args: {
		filter: { query: "no matching automation", update: fn() },
		automations: [],
	},
};

export const FiltersApplied: Story = {
	args: {
		filter: { query: "status:disabled", update: fn() },
		automations: [MockNewChatAutomation],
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

export const MultipleErrors: Story = {
	args: {
		organizations: [MockDefaultOrganization, MockOrganization2],
		permissions: undefined,
		permissionsError: mockApiError({ message: "Network error." }),
		loadErrors: [MockDefaultOrganization, MockOrganization2].map(
			(organization) => ({
				organization,
				error: mockApiError({ message: "Network error." }),
				isRetrying: false,
			}),
		),
	},
};

export const PartialLoadErrorNoMatches: Story = {
	args: { ...PartialLoadError.args, ...NoMatchingAutomations.args },
};

export const LoadingAnotherOrganization: Story = {
	args: {
		organizations: [MockDefaultOrganization, MockOrganization2],
		isLoading: true,
	},
};

export const RefetchError: Story = {
	args: {
		...FiltersApplied.args,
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
		permissions: {
			...meta.args.permissions,
			[chatAutomationPermissionKey(MockSecondOrganizationAutomation, "run")]:
				false,
			[chatAutomationPermissionKey(MockSecondOrganizationAutomation, "update")]:
				true,
			[chatAutomationPermissionKey(MockSecondOrganizationAutomation, "delete")]:
				true,
			[chatAutomationPermissionKey(MockUnavailableTargetAutomation, "run")]:
				true,
			[chatAutomationPermissionKey(MockUnavailableTargetAutomation, "update")]:
				true,
			[chatAutomationPermissionKey(MockUnavailableTargetAutomation, "delete")]:
				true,
		},
	},
};

export const OrganizationFilter: Story = {
	...MultipleOrganizations,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Filters" }),
		);
		await userEvent.click(
			await screen.findByRole("option", { name: "Organization" }),
		);
		await screen.findByRole("button", { name: MockOrganization2.display_name });
	},
};

export const OrganizationsApplied: Story = {
	args: {
		...MultipleOrganizations.args,
		filter: {
			query: `organization:${MockDefaultOrganization.name} organization:${MockOrganization2.name} status:enabled`,
			update: fn(),
		},
		automations: [MockChatAutomation, MockUnavailableTargetAutomation],
	},
};

const MockLocalEventAutomation: ChatAutomation = {
	...MockSkippedEvent,
	last_run: {
		at: "2026-12-17T01:00:00Z",
		outcome: "accepted",
		reason: "",
		chat_id: null,
		unaccepted_count: 0,
	},
};
const MockNewEventAutomation: ChatAutomation = {
	...MockEventChatAutomation,
	id: "new-event",
	name: "New event automation",
	created_at: "2026-12-16T23:30:00Z",
};
const MockZonedScheduleAutomation: ChatAutomation = {
	...MockChatAutomation,
	schedule_time_zone: "Asia/Tokyo",
	last_run: MockLocalEventAutomation.last_run,
};

export const LocalEventTimes: Story = {
	beforeEach: () => {
		spyOn(dayjs.tz, "guess").mockReturnValue("America/Los_Angeles");
	},
	args: {
		now: Date.parse("2026-12-17T02:00:00Z"),
		automations: [
			MockLocalEventAutomation,
			MockNewEventAutomation,
			MockZonedScheduleAutomation,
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
