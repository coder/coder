import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http, type PathParams } from "msw";
import { useState } from "react";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type {
	ChatModelACL,
	UpdateChatModelACLRequest,
} from "#/api/typesGenerated";
import {
	MockChatModelACL,
	MockChatModelACLAvailable,
	MockGroup,
	MockOrganization,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import {
	createTestQueryClient,
	render,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { ChatModelSharingDialog } from "./ChatModelSharingDialog";
import * as stories from "./ChatModelSharingDialog.stories";

const {
	EmptyACL,
	HydratedPrincipalsRenderWithoutIDs,
	CandidateDiscoveryFailureKeepsACLUsable,
	SaveErrorPreservesDraft,
} = composeStories(stories);

const mockModelProps = {
	organizationId: MockOrganization.id,
	modelId: "model-1",
	modelName: "GPT-5",
};

const aclPath = "/api/v2/organizations/:organization/chats/models/:model/acl";

const mockDialogApi = ({ failFirstSave = false } = {}) => {
	const updates: unknown[] = [];
	const getMembers = vi.spyOn(API, "getOrganizationPaginatedMembers");
	const getGroups = vi.spyOn(API, "getGroupsByOrganization");
	server.use(
		http.get(aclPath, () => HttpResponse.json(MockChatModelACL)),
		http.patch<PathParams, UpdateChatModelACLRequest>(
			aclPath,
			async ({ params, request }) => {
				updates.push({ ...params, body: await request.json() });
				if (failFirstSave && updates.length === 1) {
					return HttpResponse.json(
						{ message: "Unable to save ACL" },
						{ status: 500 },
					);
				}
				return new HttpResponse(null, { status: 204 });
			},
		),
	);
	return { updates, getMembers, getGroups };
};

const ReopenableDialog: React.FC = () => {
	const [open, setOpen] = useState(true);
	return (
		<>
			<button type="button" onClick={() => setOpen(true)}>
				Open permissions
			</button>
			<HydratedPrincipalsRenderWithoutIDs
				{...mockModelProps}
				open={open}
				onOpenChange={setOpen}
			/>
		</>
	);
};

afterEach(() => {
	vi.restoreAllMocks();
});

describe("ChatModelSharingDialog", () => {
	it("saves only the changed entries", async () => {
		const acl: ChatModelACL = {
			users: [],
			groups: [{ ...MockGroup, role: "read" }],
		};
		const updates: unknown[] = [];
		server.use(
			http.get(aclPath, () => HttpResponse.json(acl)),
			http.get(`${aclPath}/available`, () =>
				HttpResponse.json(MockChatModelACLAvailable),
			),
			http.patch<PathParams, UpdateChatModelACLRequest>(
				aclPath,
				async ({ params, request }) => {
					updates.push({ ...params, body: await request.json() });
					return new HttpResponse(null, { status: 204 });
				},
			),
		);
		const onOpenChange = vi.fn();
		const user = userEvent.setup();
		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<ChatModelSharingDialog
					open
					onOpenChange={onOpenChange}
					organizationId={MockOrganization.id}
					modelId="model-1"
					modelName="GPT-5"
				/>
			</QueryClientProvider>,
		);

		await user.click(
			await screen.findByRole("button", {
				name: `Remove ${MockGroup.display_name}`,
			}),
		);
		await user.click(
			screen.getByRole("button", { name: "Search for user or group" }),
		);
		await user.type(
			screen.getByPlaceholderText("Search for user or group"),
			MockUserOwner.email,
		);
		await user.click(
			await screen.findByRole("option", {
				name: new RegExp(MockUserOwner.email, "i"),
			}),
		);
		await user.click(screen.getByRole("button", { name: "Add member" }));
		// Wait for the added row so Save includes it.
		await screen.findByRole("button", {
			name: `Remove ${MockUserOwner.username}`,
		});
		await user.click(screen.getByRole("button", { name: "Save permissions" }));

		await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
		expect(updates).toStrictEqual([
			{
				organization: MockOrganization.id,
				model: "model-1",
				body: {
					user_roles: { [MockUserOwner.id]: "read" },
					group_roles: { [MockGroup.id]: "" },
				},
			},
		]);
	});

	it("saves the first group on an empty ACL without legacy discovery", async () => {
		const { getMembers, getGroups, updates } = mockDialogApi();
		server.use(
			http.get(aclPath, () => HttpResponse.json({ users: [], groups: [] })),
			http.get(`${aclPath}/available`, () =>
				HttpResponse.json(MockChatModelACLAvailable),
			),
		);
		const user = userEvent.setup();
		const onOpenChange = vi.fn();
		render(<EmptyACL {...mockModelProps} onOpenChange={onOpenChange} />);

		const search = await screen.findByRole("button", {
			name: "Search for user or group",
		});
		const save = screen.getByRole("button", { name: "Save permissions" });
		await user.click(save);
		expect(updates).toStrictEqual([]);
		await user.click(search);
		await user.click(
			await screen.findByRole("option", {
				name: new RegExp(MockGroup.display_name, "i"),
			}),
		);
		await user.click(screen.getByRole("button", { name: "Add member" }));
		await waitFor(() => expect(save).toBeEnabled());
		await user.click(save);
		await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
		expect(updates).toStrictEqual([
			{
				organization: MockOrganization.id,
				model: "model-1",
				body: { group_roles: { [MockGroup.id]: "read" } },
			},
		]);
		expect(getMembers).not.toHaveBeenCalled();
		expect(getGroups).not.toHaveBeenCalled();
	});

	it("allows removing and saving existing ACL entries when candidate discovery fails", async () => {
		const { updates } = mockDialogApi();
		server.use(
			http.get(`${aclPath}/available`, () =>
				HttpResponse.json(
					{ message: "Unable to discover principals" },
					{ status: 500 },
				),
			),
		);
		const user = userEvent.setup();
		const onOpenChange = vi.fn();
		render(
			<CandidateDiscoveryFailureKeepsACLUsable
				{...mockModelProps}
				onOpenChange={onOpenChange}
			/>,
		);
		await user.click(
			await screen.findByRole("button", { name: "Search for user or group" }),
		);
		await screen.findByRole("alert");
		await user.click(
			screen.getByRole("button", { name: `Remove ${MockGroup.display_name}` }),
		);
		await user.click(screen.getByRole("button", { name: "Save permissions" }));
		await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
		expect(updates).toStrictEqual([
			{
				organization: MockOrganization.id,
				model: "model-1",
				body: { group_roles: { [MockGroup.id]: "" } },
			},
		]);
	});

	it("discards canceled edits and saves against the refreshed ACL without legacy discovery", async () => {
		const { getMembers, getGroups, updates } = mockDialogApi();
		let currentACL: ChatModelACL = MockChatModelACL;
		let aclRequests = 0;
		server.use(
			http.get(aclPath, () => {
				aclRequests += 1;
				return HttpResponse.json(currentACL);
			}),
		);
		const user = userEvent.setup();
		render(<ReopenableDialog />);
		await user.click(
			await screen.findByRole("button", {
				name: `Remove ${MockUserMember.username}`,
			}),
		);
		await user.click(screen.getByRole("button", { name: "Cancel" }));
		currentACL = { users: [{ ...MockUserOwner, role: "read" }], groups: [] };
		await user.click(screen.getByRole("button", { name: "Open permissions" }));
		await user.click(
			await screen.findByRole("button", {
				name: `Remove ${MockUserOwner.username}`,
			}),
		);
		expect(aclRequests).toBe(2);
		await user.click(screen.getByRole("button", { name: "Save permissions" }));
		await waitFor(() =>
			expect(updates).toStrictEqual([
				{
					organization: MockOrganization.id,
					model: "model-1",
					body: { user_roles: { [MockUserOwner.id]: "" } },
				},
			]),
		);
		expect(getMembers).not.toHaveBeenCalled();
		expect(getGroups).not.toHaveBeenCalled();
	});

	it("retries the same draft and closes only after a successful save", async () => {
		const { updates } = mockDialogApi({ failFirstSave: true });
		const onOpenChange = vi.fn();
		const user = userEvent.setup();
		render(
			<SaveErrorPreservesDraft
				{...mockModelProps}
				onOpenChange={onOpenChange}
			/>,
		);
		await user.click(
			await screen.findByRole("button", {
				name: `Remove ${MockGroup.display_name}`,
			}),
		);
		await user.click(screen.getByRole("button", { name: "Save permissions" }));
		await screen.findByRole("alert");
		expect(onOpenChange).not.toHaveBeenCalled();
		await user.click(screen.getByRole("button", { name: "Save permissions" }));
		await waitFor(() =>
			expect(onOpenChange).toHaveBeenCalledExactlyOnceWith(false),
		);
		const removal = {
			organization: MockOrganization.id,
			model: "model-1",
			body: { group_roles: { [MockGroup.id]: "" } },
		};
		expect(updates).toStrictEqual([removal, removal]);
	});
});
