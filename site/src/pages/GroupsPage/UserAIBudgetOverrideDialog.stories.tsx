import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import { groupAIBudget, groupsForUser } from "#/api/queries/groups";
import { getUserAIBudgetOverrideQueryKey } from "#/api/queries/users";
import type { GroupAIBudget, UserAIBudgetOverride } from "#/api/typesGenerated";
import { maxAIBudgetDollars } from "#/modules/groups";
import { MockGroup, MockGroup2, MockUserMember } from "#/testHelpers/entities";
import { UserAIBudgetOverrideDialog } from "./UserAIBudgetOverrideDialog";

const mockOverride: UserAIBudgetOverride = {
	user_id: MockUserMember.id,
	group_id: MockGroup2.id,
	spend_limit_micros: 12_000_000_000,
	created_at: "2026-01-01T00:00:00Z",
	updated_at: "2026-01-01T00:00:00Z",
};

const mockGroupBudget: GroupAIBudget = {
	group_id: MockGroup.id,
	spend_limit_micros: 5_000_000_000,
	created_at: "2026-01-01T00:00:00Z",
	updated_at: "2026-01-01T00:00:00Z",
};

const groupQueries = [
	{
		key: groupsForUser(MockUserMember.id, MockGroup.organization_id).queryKey,
		data: [MockGroup, MockGroup2],
	},
	{ key: groupAIBudget(MockGroup.id).queryKey, data: mockGroupBudget },
];

const meta: Meta<typeof UserAIBudgetOverrideDialog> = {
	title: "pages/OrganizationGroupsPage/UserAIBudgetOverrideDialog",
	component: UserAIBudgetOverrideDialog,
	args: {
		open: true,
		onOpenChange: () => undefined,
		user: MockUserMember,
		currentGroup: MockGroup,
		canUpdate: true,
	},
};

export default meta;
type Story = StoryObj<typeof UserAIBudgetOverrideDialog>;

export const WithOverride: Story = {
	parameters: {
		queries: [
			{
				key: getUserAIBudgetOverrideQueryKey(MockUserMember.id),
				data: mockOverride,
			},
			...groupQueries,
		],
	},
	play: async () => {
		const body = within(document.body);
		await body.findByText("AI budget");
		await expect(body.getByRole("checkbox")).toBeChecked();
		await expect(body.getByLabelText("Custom monthly budget")).toHaveValue(
			12000,
		);
	},
};

export const WithoutOverride: Story = {
	parameters: {
		queries: [
			{ key: getUserAIBudgetOverrideQueryKey(MockUserMember.id), data: null },
			...groupQueries,
		],
	},
	play: async () => {
		const body = within(document.body);
		await body.findByText("$5,000 USD");
		await expect(body.getByRole("checkbox")).not.toBeChecked();
	},
};

/** Without permission, an existing override can be read but not removed. */
export const ReadOnlyWithOverride: Story = {
	args: { canUpdate: false },
	parameters: {
		queries: [
			{
				key: getUserAIBudgetOverrideQueryKey(MockUserMember.id),
				data: mockOverride,
			},
			...groupQueries,
		],
	},
};

/** Without permission or an override, the group's budget is shown as-is. */
export const ReadOnlyWithoutOverride: Story = {
	args: { canUpdate: false },
	parameters: {
		queries: [
			{ key: getUserAIBudgetOverrideQueryKey(MockUserMember.id), data: null },
			...groupQueries,
		],
	},
};

/** The assigned group is in another organization, so it can't be named. */
export const OverrideWithUnresolvableGroup: Story = {
	parameters: {
		queries: [
			{
				key: getUserAIBudgetOverrideQueryKey(MockUserMember.id),
				data: { ...mockOverride, group_id: "another-org-group" },
			},
			...groupQueries,
		],
	},
	play: async () => {
		const body = within(document.body);
		const summary = await body.findByText(/charged to/);
		await expect(summary).toHaveTextContent("charged to their group.");
		await expect(summary).not.toHaveTextContent("group group");
	},
};

export const Uncapped: Story = {
	parameters: {
		queries: [
			{ key: getUserAIBudgetOverrideQueryKey(MockUserMember.id), data: null },
			{
				key: groupsForUser(MockUserMember.id, MockGroup.organization_id)
					.queryKey,
				data: [MockGroup, MockGroup2],
			},
			{ key: groupAIBudget(MockGroup.id).queryKey, data: null },
		],
	},
	play: async () => {
		const body = within(document.body);
		await userEvent.click(await body.findByRole("checkbox"));
		const budgetInput = body.getByLabelText("Custom monthly budget");
		await userEvent.click(budgetInput);
		await userEvent.tab();
		await body.findByText("Enter an amount between 0 and $1,000,000.");
	},
};

export const ZeroBudgetDisablesAI: Story = {
	parameters: {
		queries: [
			{
				key: getUserAIBudgetOverrideQueryKey(MockUserMember.id),
				data: { ...mockOverride, spend_limit_micros: 0 },
			},
			...groupQueries,
		],
	},
	play: async () => {
		const body = within(document.body);
		await expect(body.getByLabelText("Custom monthly budget")).toHaveValue(0);
		await body.findByText("A $0 limit disables AI access for this member.");
	},
};

export const SubmitRequiresValueOrUncheck: Story = {
	parameters: {
		queries: [
			{
				key: getUserAIBudgetOverrideQueryKey(MockUserMember.id),
				data: mockOverride,
			},
			...groupQueries,
		],
	},
	play: async () => {
		const body = within(document.body);
		await userEvent.click(await body.findByRole("checkbox"));
	},
};

export const SubmitBlockedAboveMaximum: Story = {
	parameters: {
		queries: [
			{
				key: getUserAIBudgetOverrideQueryKey(MockUserMember.id),
				data: mockOverride,
			},
			...groupQueries,
		],
	},
	play: async () => {
		const body = within(document.body);
		const budgetInput = await body.findByLabelText("Custom monthly budget");
		await userEvent.clear(budgetInput);
		await userEvent.type(budgetInput, String(maxAIBudgetDollars + 1));
		await userEvent.tab();
		await body.findByText("Enter an amount between 0 and $1,000,000.");
	},
};

export const Loading: Story = {
	beforeEach: () => {
		spyOn(API, "getUserAIBudgetOverride").mockReturnValue(
			// Stay pending so the loading state renders.
			new Promise<UserAIBudgetOverride>(() => {}),
		);
	},
	parameters: { queries: groupQueries },
};

export const LoadError: Story = {
	beforeEach: () => {
		spyOn(API, "getUserAIBudgetOverride").mockRejectedValue(
			new Error("test budget error"),
		);
	},
	parameters: { queries: groupQueries },
	play: async () => {
		const body = within(document.body);
		await body.findByText("test budget error");
	},
};
