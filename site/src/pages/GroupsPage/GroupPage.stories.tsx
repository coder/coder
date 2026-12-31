import type { Meta, StoryObj } from "@storybook/react-vite";
import {
	expect,
	screen,
	spyOn,
	userEvent,
	waitFor,
	within,
} from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import {
	getGroupByIdQueryKey,
	getGroupMembersAISpendQueryKey,
	getGroupMembersQueryKey,
	getGroupQueryKey,
	getGroupsForUserQueryKey,
	groupAIBudget,
	groupPermissionsKey,
} from "#/api/queries/groups";
import { organizationMembersKey } from "#/api/queries/organizations";
import { rolesQueryKey } from "#/api/queries/roles";
import {
	getUserAIBudgetOverrideQueryKey,
	meAISpendKey,
} from "#/api/queries/users";
import type {
	GroupAIBudget,
	GroupMemberAISpend,
	GroupMembersAISpend,
	ReducedUser,
	UserAIBudgetOverride,
	UserAISpendStatus,
} from "#/api/typesGenerated";
import {
	MockAuditorRole,
	MockDefaultOrganization,
	MockGroup,
	MockGroup2,
	MockGroupWithoutMembers,
	MockOrganizationMember,
	MockOrganizationMember2,
	MockOwnerRole,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import { pixelWithTablet } from "#/testHelpers/pixel";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import GroupMembersPage from "./GroupMembersPage";
import GroupPage from "./GroupPage";
import GroupSettingsPage from "./GroupSettingsPage";

const meta: Meta<typeof GroupPage> = {
	title: "pages/OrganizationGroupsPage/GroupPage",
	component: GroupPage,
	decorators: [withDashboardProvider, withAuthProvider],
	parameters: {
		user: MockUserOwner,
		permissions: { updateUsers: true },
		reactRouter: reactRouterParameters({
			location: {
				pathParams: {
					organization: MockDefaultOrganization.name,
					groupName: MockGroupWithoutMembers.name,
				},
			},
			routing: reactRouterOutlet(
				{ path: "/organizations/:organization/groups/:groupName" },
				<GroupMembersPage />,
			),
		}),
	},
};

const groupQuery = (data: unknown) => ({
	key: getGroupQueryKey(
		MockDefaultOrganization.name,
		MockGroupWithoutMembers.name,
		{
			exclude_members: true,
		},
	),
	data,
});

const groupMembersQuery = (data: unknown) => ({
	key: getGroupMembersQueryKey(
		MockDefaultOrganization.name,
		MockGroupWithoutMembers.name,
		{
			limit: 25,
			offset: 0,
			q: "",
		},
	),
	data,
});

const permissionsQuery = (data: unknown, id?: string) => ({
	key: groupPermissionsKey(id ?? MockGroupWithoutMembers.id),
	data,
});

const membersQuery = (data: unknown) => ({
	key: organizationMembersKey(MockDefaultOrganization.id, {
		limit: 25,
		q: "",
	}),
	data,
});

/** period_end is exclusive. */
const mockUserAISpend: UserAISpendStatus = {
	user_id: MockUserOwner.id,
	effective_group_id: MockGroupWithoutMembers.id,
	effective_budget: {
		spend_limit_micros: 9_000_000_000,
		limit_source: "group",
	},
	current_spend_micros: 1_345_000_000,
	period_start: "2026-06-01T00:00:00Z",
	period_end: "2026-07-01T00:00:00Z",
};

export default meta;
type Story = StoryObj<typeof GroupPage>;

export const LoadingGroup: Story = {
	beforeEach: () => {
		spyOn(API, "getGroup").mockReturnValue(new Promise(() => {}));
	},
	parameters: {
		queries: [groupMembersQuery({ users: [], count: 0 })],
	},
};

export const LoadingGroupMembers: Story = {
	beforeEach: () => {
		spyOn(API, "getGroupMembers").mockReturnValue(new Promise(() => {}));
	},
	parameters: {
		queries: [groupQuery(MockGroupWithoutMembers), permissionsQuery({})],
	},
};

export const GroupError: Story = {
	beforeEach: () => {
		spyOn(API, "getGroup").mockRejectedValue(new Error("test group error"));
		spyOn(API, "getGroupMembers").mockResolvedValue({
			users: [],
			count: 0,
		});
		spyOn(API, "checkAuthorization").mockResolvedValue({});
	},
};

export const GroupMembersError: Story = {
	beforeEach: () => {
		spyOn(API, "getGroup").mockResolvedValue(MockGroupWithoutMembers);
		spyOn(API, "getGroupMembers").mockRejectedValue(
			new Error("test group members error"),
		);
		spyOn(API, "checkAuthorization").mockResolvedValue({});
	},
};

/** The members list loads but the spend fetch fails: budget cells fall back to an em dash. */
export const MembersSpendError: Story = {
	beforeEach: () => {
		spyOn(API, "getGroupMembersAISpend").mockRejectedValue(
			new Error("test members spend error"),
		);
	},
	parameters: {
		features: ["aibridge"],
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({ users: [MockUserMember], count: 1 }),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{ key: groupAIBudget(MockGroupWithoutMembers.id).queryKey, data: null },
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByRole("table", { name: "Group members" });
		await expect(
			await canvas.findByTestId(`member-ai-budget-${MockUserMember.id}`),
		).toHaveTextContent("\u2014");
	},
};

export const LoadingPermissions: Story = {
	parameters: {
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: MockGroup.members,
				count: MockGroup.members.length,
			}),
			permissionsQuery(null),
		],
	},
};

export const NoUpdatePermission: Story = {
	parameters: {
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: MockGroup.members,
				count: MockGroup.members.length,
			}),
			permissionsQuery({ canUpdateGroup: false }),
		],
	},
};

/**
 * The settings page is reachable by direct URL even when the settings tab is
 * hidden. Without group:update, it must render the permission dialog instead
 * of the editable form.
 */
export const SettingsWithoutUpdatePermission: Story = {
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				pathParams: {
					organization: MockDefaultOrganization.name,
					groupName: MockGroupWithoutMembers.name,
				},
			},
			routing: reactRouterOutlet(
				{ path: "/organizations/:organization/groups/:groupName/settings" },
				<GroupSettingsPage />,
			),
		}),
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: MockGroup.members,
				count: MockGroup.members.length,
			}),
			permissionsQuery({ canUpdateGroup: false }),
		],
	},
	play: async () => {
		await screen.findByRole("dialog", {
			name: "You don't have permission to view this page",
		});
	},
};

export const EveryoneGroup: Story = {
	parameters: {
		queries: [
			groupQuery({
				...MockGroupWithoutMembers,
				// The everyone group has the same ID as the organization.
				id: MockDefaultOrganization.id,
			}),
			groupMembersQuery({
				users: MockGroup.members,
				count: MockGroup.members.length,
			}),
			permissionsQuery({ canUpdateGroup: true }, MockDefaultOrganization.id),
		],
	},
};

export const MembersError: Story = {
	beforeEach() {
		spyOn(API, "getGroup").mockResolvedValue(MockGroupWithoutMembers);
		spyOn(API, "checkAuthorization").mockResolvedValue({
			canUpdateGroup: true,
		});
		spyOn(API, "getOrganizationPaginatedMembers").mockRejectedValue(
			new Error("test members error"),
		);
	},
	parameters: {
		queries: [
			groupMembersQuery({
				users: MockGroup.members,
				count: MockGroup.members.length,
			}),
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Add users" }),
		);
	},
};

export const NoMembers: Story = {
	parameters: {
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({ users: [], count: 0 }),
			permissionsQuery({ canUpdateGroup: true }),
			membersQuery({ members: [] }),
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Add users" }),
		);
	},
};

export const FiltersByMembers: Story = {
	parameters: {
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: MockGroup.members,
				count: MockGroup.members.length,
			}),
			permissionsQuery({ canUpdateGroup: true }),
			membersQuery({
				members: [MockOrganizationMember, MockOrganizationMember2],
			}),
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Add users" }),
		);
	},
};

const mockSpend: GroupMemberAISpend = {
	user_id: "",
	effective_group_id: MockGroupWithoutMembers.id,
	effective_budget: {
		spend_limit_micros: 9_000_000_000,
		limit_source: "group",
	},
	group_budget: { spend_limit_micros: 9_000_000_000, limit_source: "group" },
	group_spend_micros: 1_345_000_000,
};

const membersSpendQuery = (spends: readonly GroupMemberAISpend[]) => ({
	key: getGroupMembersAISpendQueryKey(
		MockGroupWithoutMembers.id,
		spends.map((spend) => spend.user_id),
	),
	data: {
		period_start: "2026-06-01T00:00:00Z",
		period_end: "2026-07-01T00:00:00Z",
		members: spends,
	} satisfies GroupMembersAISpend,
});

const mockGroupBudget: GroupAIBudget = {
	group_id: MockGroupWithoutMembers.id,
	spend_limit_micros: 7_000_000_000,
	created_at: "2026-06-01T00:00:00Z",
	updated_at: "2026-06-01T00:00:00Z",
};

export const WithMemberAIBudget: Story = {
	parameters: {
		features: ["aibridge"],
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: [MockUserMember],
				count: 1,
			}),
			membersSpendQuery([
				{
					...mockSpend,
					user_id: MockUserMember.id,
					group_spend_micros: 3_235_000_000,
					group_budget: {
						spend_limit_micros: 7_000_000_000,
						limit_source: "group",
					},
				},
			]),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{
				key: groupAIBudget(MockGroupWithoutMembers.id).queryKey,
				data: mockGroupBudget,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		await userEvent.hover(
			within(await canvas.findByText("Budget group")).getByRole("button", {
				name: "More info",
			}),
		);
		await body.findByText(
			/The group or individual budget currently responsible for this user's AI spend\./,
		);
	},
};

export const AISpendTooltipWithGroupDefault: Story = {
	parameters: {
		features: ["aibridge"],
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({ users: [MockUserMember], count: 1 }),
			membersSpendQuery([
				{
					...mockSpend,
					user_id: MockUserMember.id,
					group_spend_micros: 3_235_000_000,
					group_budget: {
						spend_limit_micros: 7_000_000_000,
						limit_source: "group",
					},
				},
			]),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{
				key: groupAIBudget(MockGroupWithoutMembers.id).queryKey,
				data: mockGroupBudget,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const header = await within(canvasElement).findByRole("columnheader", {
			name: /AI spend/,
		});
		await userEvent.hover(
			within(header).getByRole("button", { name: "More info" }),
		);
		await screen.findByRole("dialog");
	},
};

export const WithoutMemberAIBudgetColumn: Story = {
	parameters: {
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({ users: [MockUserOwner], count: 1 }),
			permissionsQuery({ canUpdateGroup: true }),
		],
	},
};

export const AIBudgetActionEnabledForOtherGroup: Story = {
	parameters: {
		features: ["aibridge"],
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: [MockUserOwner],
				count: 1,
			}),
			membersSpendQuery([
				{
					...mockSpend,
					user_id: MockUserOwner.id,
					effective_group_id: MockGroup2.id,
				},
			]),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{ key: groupAIBudget(MockGroupWithoutMembers.id).queryKey, data: null },
			{
				key: getGroupByIdQueryKey(MockGroup2.id, { exclude_members: true }),
				data: MockGroup2,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await canvas.findByText(MockGroup2.name);
		await userEvent.click(
			canvas.getByRole("button", {
				name: `Open menu for ${MockUserOwner.username}`,
			}),
		);
		await screen.findByRole("menuitem", { name: "Manage AI budget" });
	},
};

/** The action is disabled when the spend response withholds the governing group. */
export const WithMemberAIBudgetInAnotherOrg: Story = {
	parameters: {
		features: ["aibridge"],
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: [MockUserOwner],
				count: 1,
			}),
			membersSpendQuery([
				{
					...mockSpend,
					user_id: MockUserOwner.id,
					effective_group_id: null,
					effective_budget: null,
					group_budget: null,
				},
			]),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{ key: getUserAIBudgetOverrideQueryKey(MockUserOwner.id), data: null },
			{
				key: getGroupsForUserQueryKey(
					MockUserOwner.id,
					MockGroupWithoutMembers.organization_id,
				),
				data: [MockGroup2],
			},
			{ key: groupAIBudget(MockGroupWithoutMembers.id).queryKey, data: null },
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", {
				name: `Open menu for ${MockUserOwner.username}`,
			}),
		);
		await screen.findByRole("menuitem", { name: "Manage AI budget" });
	},
};

const mockUserBudgetOverride: UserAIBudgetOverride = {
	user_id: MockUserOwner.id,
	group_id: MockGroupWithoutMembers.id,
	spend_limit_micros: 12_000_000_000,
	created_at: "2026-06-01T00:00:00Z",
	updated_at: "2026-06-01T00:00:00Z",
};

const mockOwnerSpend: GroupMemberAISpend = {
	...mockSpend,
	user_id: MockUserOwner.id,
};

const mockOwnerOverrideSpend: GroupMemberAISpend = {
	...mockOwnerSpend,
	effective_budget: {
		spend_limit_micros: mockUserBudgetOverride.spend_limit_micros,
		limit_source: "user_override",
	},
	group_budget: {
		spend_limit_micros: mockUserBudgetOverride.spend_limit_micros,
		limit_source: "user_override",
	},
};

export const SaveMemberAIBudgetRefreshesRow: Story = {
	beforeEach: () => {
		spyOn(API, "upsertUserAIBudgetOverride").mockResolvedValue(
			mockUserBudgetOverride,
		);
		spyOn(API, "getUserAIBudgetOverride").mockResolvedValue(
			mockUserBudgetOverride,
		);
		spyOn(API, "getGroupMembersAISpend").mockResolvedValue(
			membersSpendQuery([mockOwnerOverrideSpend]).data,
		);
	},
	parameters: {
		features: ["aibridge"],
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({ users: [MockUserOwner], count: 1 }),
			membersSpendQuery([mockOwnerSpend]),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{ key: getUserAIBudgetOverrideQueryKey(MockUserOwner.id), data: null },
			{
				key: getGroupsForUserQueryKey(
					MockUserOwner.id,
					MockGroupWithoutMembers.organization_id,
				),
				data: [MockGroup2],
			},
			{
				key: groupAIBudget(MockGroupWithoutMembers.id).queryKey,
				data: mockGroupBudget,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const budgetCell = await canvas.findByTestId(
			`member-ai-budget-${MockUserOwner.id}`,
		);
		await expect(budgetCell).toHaveTextContent("Group limit $9,000");

		await userEvent.click(
			canvas.getByRole("button", {
				name: `Open menu for ${MockUserOwner.username}`,
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Manage AI budget" }),
		);
		await userEvent.click(await body.findByText("Override group budget"));
		const input = body.getByLabelText("Custom monthly budget");
		await userEvent.clear(input);
		await userEvent.type(input, "12000");
		await userEvent.click(body.getByRole("button", { name: "Update" }));

		await waitFor(() =>
			expect(budgetCell).toHaveTextContent("Custom limit $12,000"),
		);
	},
};

export const DeleteMemberAIBudgetRefreshesRow: Story = {
	beforeEach: () => {
		spyOn(API, "deleteUserAIBudgetOverride").mockResolvedValue();
		spyOn(API, "getGroupMembersAISpend").mockResolvedValue(
			membersSpendQuery([mockOwnerSpend]).data,
		);
	},
	parameters: {
		features: ["aibridge"],
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({ users: [MockUserOwner], count: 1 }),
			membersSpendQuery([mockOwnerOverrideSpend]),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{
				key: getUserAIBudgetOverrideQueryKey(MockUserOwner.id),
				data: mockUserBudgetOverride,
			},
			{
				key: getGroupsForUserQueryKey(
					MockUserOwner.id,
					MockGroupWithoutMembers.organization_id,
				),
				data: [MockGroup2],
			},
			{
				key: groupAIBudget(MockGroupWithoutMembers.id).queryKey,
				data: mockGroupBudget,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const budgetCell = await canvas.findByTestId(
			`member-ai-budget-${MockUserOwner.id}`,
		);
		await expect(budgetCell).toHaveTextContent("Custom limit $12,000");

		await userEvent.click(
			canvas.getByRole("button", {
				name: `Open menu for ${MockUserOwner.username}`,
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Manage AI budget" }),
		);
		await userEvent.click(body.getByRole("checkbox"));
		await userEvent.click(body.getByRole("button", { name: "Update" }));

		await waitFor(() =>
			expect(budgetCell).toHaveTextContent("Group limit $9,000"),
		);
	},
};

export const OpenAIBudgetForCurrentGroupMember: Story = {
	parameters: {
		features: ["aibridge"],
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: [MockUserOwner],
				count: 1,
			}),
			membersSpendQuery([{ ...mockSpend, user_id: MockUserOwner.id }]),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{ key: getUserAIBudgetOverrideQueryKey(MockUserOwner.id), data: null },
			{
				key: getGroupsForUserQueryKey(
					MockUserOwner.id,
					MockGroupWithoutMembers.organization_id,
				),
				data: [MockGroup2],
			},
			{ key: groupAIBudget(MockGroupWithoutMembers.id).queryKey, data: null },
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: `Open menu for ${MockUserOwner.username}`,
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Manage AI budget" }),
		);
		await userEvent.click(await body.findByText("Override group budget"));
		await body.findByText("Front-End (default)");
	},
};

/** Group admins can read a member's budget without the site user permission. */
export const AIBudgetReadOnlyWithoutUserPermission: Story = {
	parameters: {
		features: ["aibridge"],
		permissions: { updateUsers: false },
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: [MockUserOwner],
				count: 1,
			}),
			membersSpendQuery([{ ...mockSpend, user_id: MockUserOwner.id }]),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{ key: getUserAIBudgetOverrideQueryKey(MockUserOwner.id), data: null },
			{
				key: getGroupsForUserQueryKey(
					MockUserOwner.id,
					MockGroupWithoutMembers.organization_id,
				),
				data: [MockGroup2],
			},
			{ key: groupAIBudget(MockGroupWithoutMembers.id).queryKey, data: null },
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: `Open menu for ${MockUserOwner.username}`,
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Manage AI budget" }),
		);
		await body.findByText(
			/To update this limit, contact a Coder administrator\./,
		);
	},
};

/** Unresolvable via getGroupById, standing in for another org's group. */
const unresolvedGroupId = "external-org-group";

/** Per-state details are covered by GroupMemberBudgetCells.stories. */

const showcaseMembers: ReducedUser[] = [
	{
		...MockUserMember,
		id: "member-none",
		username: "alice",
		name: "Alice Chen",
	},
	{
		...MockUserMember,
		id: "member-unlimited",
		username: "bob",
		name: "Bob Diaz",
	},
	{
		...MockUserMember,
		id: "member-elsewhere",
		username: "priya",
		name: "Priya Nair",
	},
	{
		...MockUserMember,
		id: "member-regular",
		username: "jordan",
		name: "Jordan Lee",
	},
	{
		...MockUserMember,
		id: "member-custom",
		username: "sam",
		name: "Sam Okafor",
		status: "dormant",
	},
	{
		...MockUserMember,
		id: "member-near",
		username: "morgan",
		name: "Morgan Ito",
	},
	{
		...MockUserMember,
		id: "member-over",
		username: "casey",
		name: "Casey Novak",
	},
	{
		...MockUserMember,
		id: "member-other-group",
		username: "riley",
		name: "Riley Park",
		status: "suspended",
	},
];

const showcaseSpends: GroupMemberAISpend[] = [
	{
		...mockSpend,
		user_id: "member-none",
		effective_budget: { spend_limit_micros: 0, limit_source: "group" },
		group_budget: { spend_limit_micros: 0, limit_source: "group" },
		group_spend_micros: 0,
		effective_group_id: MockGroupWithoutMembers.organization_id,
	},
	{
		...mockSpend,
		user_id: "member-unlimited",
		effective_budget: null,
		group_budget: null,
		group_spend_micros: 0,
		effective_group_id: MockGroupWithoutMembers.organization_id,
	},
	{
		...mockSpend,
		user_id: "member-elsewhere",
		group_spend_micros: 456_000_000,
		effective_group_id: unresolvedGroupId,
	},
	{
		...mockSpend,
		user_id: "member-regular",
		effective_budget: {
			spend_limit_micros: 7_000_000_000,
			limit_source: "group",
		},
		group_budget: { spend_limit_micros: 7_000_000_000, limit_source: "group" },
		group_spend_micros: 3_235_000_000,
	},
	{
		...mockSpend,
		user_id: "member-custom",
		effective_budget: {
			spend_limit_micros: 9_000_000_000,
			limit_source: "user_override",
		},
		group_budget: {
			spend_limit_micros: 9_000_000_000,
			limit_source: "user_override",
		},
		group_spend_micros: 7_175_000_000,
	},
	{
		...mockSpend,
		user_id: "member-near",
		effective_budget: {
			spend_limit_micros: 7_000_000_000,
			limit_source: "group",
		},
		group_budget: { spend_limit_micros: 7_000_000_000, limit_source: "group" },
		group_spend_micros: 6_735_000_000,
	},
	{
		...mockSpend,
		user_id: "member-over",
		effective_budget: {
			spend_limit_micros: 7_000_000_000,
			limit_source: "group",
		},
		group_budget: { spend_limit_micros: 7_000_000_000, limit_source: "group" },
		group_spend_micros: 7_200_000_000,
	},
	{
		...mockSpend,
		user_id: "member-other-group",
		group_spend_micros: 456_000_000,
		effective_group_id: MockGroup2.id,
	},
];

export const AIBudgetShowcase: Story = {
	parameters: {
		features: ["aibridge"],
		queries: [
			groupQuery(MockGroupWithoutMembers),
			groupMembersQuery({
				users: showcaseMembers,
				count: 8,
			}),
			membersSpendQuery(showcaseSpends),
			permissionsQuery({ canUpdateGroup: true }),
			{ key: meAISpendKey, data: mockUserAISpend },
			{
				key: groupAIBudget(MockGroupWithoutMembers.id).queryKey,
				data: mockGroupBudget,
			},
			{
				key: getGroupByIdQueryKey(unresolvedGroupId, { exclude_members: true }),
				data: null,
			},
			{
				key: getGroupByIdQueryKey(MockGroup2.id, { exclude_members: true }),
				data: MockGroup2,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Open menu for riley" }),
		);
		await screen.findByRole("menuitem", { name: "Manage AI budget" });
	},
};

export const MemberFiltersOpen: Story = {
	parameters: {
		queries: [
			{
				key: getGroupQueryKey(
					MockDefaultOrganization.name,
					MockGroupWithoutMembers.name,
					{ exclude_members: true },
				),
				data: MockGroupWithoutMembers,
			},
			{
				key: getGroupMembersQueryKey(
					MockDefaultOrganization.name,
					MockGroupWithoutMembers.name,
					{ limit: 25, offset: 0, q: "" },
				),
				data: { users: MockGroup.members, count: MockGroup.members.length },
			},
			{
				key: groupPermissionsKey(MockGroupWithoutMembers.id),
				data: { canUpdateGroup: true },
			},
		],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("button", { name: "Filters" }),
		);
	},
};

export const MemberRolesFilterOpen: Story = {
	parameters: {
		pixel: { matrix: pixelWithTablet },
		queries: [
			{
				key: getGroupQueryKey(
					MockDefaultOrganization.name,
					MockGroupWithoutMembers.name,
					{ exclude_members: true },
				),
				data: MockGroupWithoutMembers,
			},
			{
				key: getGroupMembersQueryKey(
					MockDefaultOrganization.name,
					MockGroupWithoutMembers.name,
					{ limit: 25, offset: 0, q: "" },
				),
				data: { users: MockGroup.members, count: MockGroup.members.length },
			},
			{
				key: groupPermissionsKey(MockGroupWithoutMembers.id),
				data: { canUpdateGroup: true },
			},
			{ key: rolesQueryKey, data: [MockOwnerRole, MockAuditorRole] },
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Filters" }),
		);
		await userEvent.click(await canvas.findByRole("option", { name: "Roles" }));
		await canvas.findByRole("group", { name: "Site-wide" });
	},
};

export const SelectedMemberFilters: Story = {
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				pathParams: {
					organization: MockDefaultOrganization.name,
					groupName: MockGroupWithoutMembers.name,
				},
				searchParams: { filter: "status:active service_account:true" },
			},
			routing: reactRouterOutlet(
				{ path: "/organizations/:organization/groups/:groupName" },
				<GroupMembersPage />,
			),
		}),
		queries: [
			{
				key: getGroupQueryKey(
					MockDefaultOrganization.name,
					MockGroupWithoutMembers.name,
					{ exclude_members: true },
				),
				data: MockGroupWithoutMembers,
			},
			{
				key: getGroupMembersQueryKey(
					MockDefaultOrganization.name,
					MockGroupWithoutMembers.name,
					{
						limit: 25,
						offset: 0,
						q: "status:active service_account:true",
					},
				),
				data: { users: [], count: 0 },
			},
			{
				key: groupPermissionsKey(MockGroupWithoutMembers.id),
				data: { canUpdateGroup: true },
			},
		],
	},
};
