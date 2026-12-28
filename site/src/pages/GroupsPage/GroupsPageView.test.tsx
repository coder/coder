import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { mockSuccessResult } from "#/components/PaginationWidget/PaginationContainer.mocks";
import { MockGroup, MockPermissions } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { GroupsPageView } from "./GroupsPageView";

const filter: UseFilterResult = {
	query: "",
	values: {},
	used: false,
	update: vi.fn(),
	debounceUpdate: vi.fn(),
	cancelDebounce: vi.fn(),
};

describe("GroupsPageView", () => {
	it("opens a group from its name link, not the row, with the keyboard", async () => {
		const user = userEvent.setup();
		const group = { ...MockGroup, total_member_count: 0, spend: undefined };
		const { router } = render(
			<GroupsPageView
				groups={[group]}
				spendError={false}
				canCreateGroup={false}
				groupsEnabled
				showOrganizations
				showAIBudget={false}
				filterProps={{ filter }}
				groupsQuery={{ ...mockSuccessResult, totalRecords: 1 }}
				permissions={MockPermissions}
			/>,
		);

		// Locating the row by role fails if the row is exposed as a button.
		const row = screen.getByRole("row", {
			name: new RegExp(group.display_name),
		});
		within(row).getByRole("link", { name: group.display_name }).focus();
		await user.keyboard("{Enter}");
		expect(router.state.location.pathname).toBe(`/${group.name}`);
	});
});
