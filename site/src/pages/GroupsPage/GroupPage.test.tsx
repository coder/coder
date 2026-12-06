import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { organizationMembersKey } from "#/api/queries/organizations";
import type { PatchGroupRequest } from "#/api/typesGenerated";
import { DashboardLayout } from "#/modules/dashboard/DashboardLayout";
import {
	MockDefaultOrganization,
	MockGroupWithoutMembers,
	MockOrganizationMember,
	MockUserMember,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import GroupMembersPage from "./GroupMembersPage";
import GroupPage from "./GroupPage";

it("requests eligible group members and refreshes the picker after membership changes", async () => {
	const user = userEvent.setup();
	const pickerRequests: URLSearchParams[] = [];
	const patchRequests: PatchGroupRequest[] = [];
	server.use(
		http.get("/api/v2/organizations/:organization/groups/:group", () =>
			HttpResponse.json(MockGroupWithoutMembers),
		),
		http.get("/api/v2/organizations/:organization/groups/:group/members", () =>
			HttpResponse.json({ users: [MockUserMember], count: 1 }),
		),
		http.post("/api/v2/authcheck", () =>
			HttpResponse.json({ canUpdateGroup: true }),
		),
		http.get(
			"/api/v2/organizations/:organization/paginated-members",
			({ request }) => {
				pickerRequests.push(new URL(request.url).searchParams);
				return HttpResponse.json({
					members: [MockOrganizationMember],
					count: 1,
				});
			},
		),
		http.patch<{ groupId: string }, PatchGroupRequest>(
			"/api/v2/groups/:groupId",
			async ({ request }) => {
				patchRequests.push(await request.json());
				return HttpResponse.json(MockGroupWithoutMembers);
			},
		),
	);

	const { queryClient } = renderWithAuth(<DashboardLayout />, {
		path: "/organizations/:organization",
		route: `/organizations/${MockDefaultOrganization.name}/groups/${MockGroupWithoutMembers.name}`,
		children: [
			{
				path: "groups/:groupName",
				element: <GroupPage />,
				children: [{ index: true, element: <GroupMembersPage /> }],
			},
		],
	});
	const otherPickerKey = organizationMembersKey(MockDefaultOrganization.id, {
		q: "another-search",
		exclude_group: MockGroupWithoutMembers.id,
	});
	const unfilteredMembersKey = organizationMembersKey(
		MockDefaultOrganization.id,
		{
			q: "",
		},
	);
	for (const key of [otherPickerKey, unfilteredMembersKey]) {
		queryClient.setQueryDefaults(key, {
			gcTime: Number.POSITIVE_INFINITY,
		});
		queryClient.setQueryData(key, { members: [], count: 0 });
	}

	await user.click(await screen.findByRole("button", { name: "Add users" }));
	const dialog = await screen.findByRole("dialog");
	await user.click(
		await within(dialog).findByRole("checkbox", {
			name: `Select user ${MockOrganizationMember.username}`,
		}),
	);
	await user.click(within(dialog).getByRole("button", { name: "Add users" }));

	await waitFor(() => expect(patchRequests).toHaveLength(1));
	expect(patchRequests[0].add_users).toEqual([MockOrganizationMember.user_id]);
	await waitFor(() =>
		expect(queryClient.getQueryState(otherPickerKey)?.isInvalidated).toBe(true),
	);
	expect(queryClient.getQueryState(unfilteredMembersKey)?.isInvalidated).toBe(
		false,
	);
	expect(pickerRequests[0].get("exclude_group")).toBe(
		MockGroupWithoutMembers.id,
	);
	expect(pickerRequests[0].get("limit")).toBe("25");
	queryClient.setQueryData(otherPickerKey, { members: [], count: 0 });

	await user.click(
		screen.getByRole("button", {
			name: `Open menu for ${MockUserMember.username}`,
		}),
	);
	await user.click(await screen.findByRole("menuitem", { name: "Remove" }));
	await waitFor(() => expect(patchRequests).toHaveLength(2));
	expect(patchRequests[1].remove_users).toEqual([MockUserMember.id]);
	await waitFor(() =>
		expect(queryClient.getQueryState(otherPickerKey)?.isInvalidated).toBe(true),
	);
	expect(queryClient.getQueryState(unfilteredMembersKey)?.isInvalidated).toBe(
		false,
	);
});
