import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import type { Group, GroupMemberAISpend } from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockEntitlementsWithAIBridge,
	MockEveryoneGroup,
	MockGroup2,
	MockGroupAIBudget,
	MockGroupWithoutMembers,
	MockUserAIBudgetOverride,
	MockUserAISpendStatus,
	MockUserMember,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import GroupMembersPage from "./GroupMembersPage";
import GroupPage from "./GroupPage";

function renderMemberWithSpend(
	effectiveGroupId: GroupMemberAISpend["effective_group_id"],
	budget: GroupMemberAISpend["effective_budget"],
) {
	vi.spyOn(API, "getEntitlements").mockResolvedValue(
		MockEntitlementsWithAIBridge,
	);
	vi.spyOn(API, "checkAuthorization").mockResolvedValue({
		canUpdateGroup: true,
		updateUsers: true,
	});
	vi.spyOn(API, "getGroup").mockResolvedValue(MockGroupWithoutMembers);
	vi.spyOn(API, "getGroupMembers").mockResolvedValue({
		users: [MockUserMember],
		count: 1,
	});
	vi.spyOn(API, "getUserAISpend").mockResolvedValue(MockUserAISpendStatus);
	vi.spyOn(API, "getGroupAIBudget").mockResolvedValue(MockGroupAIBudget);
	vi.spyOn(API, "getGroupMembersAISpend").mockResolvedValue({
		period_start: MockUserAISpendStatus.period_start,
		period_end: MockUserAISpendStatus.period_end,
		members: [
			{
				user_id: MockUserMember.id,
				effective_group_id: effectiveGroupId,
				effective_budget: budget,
				group_budget: budget,
				group_spend_micros: 0,
			},
		],
	});
	vi.spyOn(API, "getGroups").mockResolvedValue([MockGroup2, MockEveryoneGroup]);
	const getBudgetOverride = vi
		.spyOn(API, "getUserAIBudgetOverride")
		.mockResolvedValue(MockUserAIBudgetOverride);

	renderWithAuth(<GroupPage />, {
		path: "/organizations/:organization/groups/:groupName",
		route: `/organizations/${MockGroupWithoutMembers.organization_name}/groups/${MockGroupWithoutMembers.name}`,
		children: [{ index: true, element: <GroupMembersPage /> }],
	});

	return getBudgetOverride;
}

async function activateManageBudget(user: ReturnType<typeof userEvent.setup>) {
	const trigger = await screen.findByRole("button", {
		name: `Open menu for ${MockUserMember.username}`,
	});
	await user.click(trigger);
	await screen.findByRole("menuitem", { name: "Manage AI budget" });
	// Use the menu's typeahead so it can skip disabled items without relying on CSS.
	await user.keyboard("m{Enter}");
	return trigger;
}

describe("GroupPage AI budget action", () => {
	afterEach(() => vi.restoreAllMocks());

	it.each([
		{ group: MockGroup2, limit: 5_000_000_000 },
		{ group: MockEveryoneGroup, limit: 0 },
	])(
		"loads the member override when $group.name governs the budget",
		async ({ group, limit }) => {
			const user = userEvent.setup();
			vi.spyOn(API, "getGroupById").mockResolvedValue(group);
			const getBudgetOverride = renderMemberWithSpend(group.id, {
				spend_limit_micros: limit,
				limit_source: "group",
			});

			await screen.findByText(group.name);
			await activateManageBudget(user);

			await waitFor(() =>
				expect(getBudgetOverride).toHaveBeenCalledWith(MockUserMember.id),
			);
		},
	);

	it("loads the member override while the governing group's name is loading", async () => {
		const user = userEvent.setup();
		const groupResponse = createDeferred<Group>();
		const getGroupById = vi
			.spyOn(API, "getGroupById")
			.mockReturnValue(groupResponse.promise);
		const getBudgetOverride = renderMemberWithSpend(MockGroup2.id, {
			spend_limit_micros: 5_000_000_000,
			limit_source: "group",
		});

		await waitFor(() => expect(getGroupById).toHaveBeenCalled());
		await activateManageBudget(user);

		await waitFor(() =>
			expect(getBudgetOverride).toHaveBeenCalledWith(MockUserMember.id),
		);
	});

	it("does not request an override for a budget governed by another organization", async () => {
		const user = userEvent.setup();
		const getBudgetOverride = renderMemberWithSpend(null, null);

		const row = await screen.findByRole("row", {
			name: new RegExp(MockUserMember.username),
		});
		await within(row).findAllByRole("button", { name: "More info" });
		const trigger = await activateManageBudget(user);
		await user.keyboard("{Escape}");
		await waitFor(() =>
			expect(trigger).toHaveAttribute("aria-expanded", "false"),
		);

		expect(getBudgetOverride).not.toHaveBeenCalled();
	});
});
