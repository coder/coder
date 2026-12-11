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
	MockChatModelACLAvailable,
	MockGroup,
	MockGroup2,
	MockOrganization,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { ChatModelSharingDialog } from "./ChatModelSharingDialog";

const aclPath = "/api/v2/organizations/:organization/chats/models/:model/acl";

const populatedACL: ChatModelACL = {
	users: [{ ...MockUserMember, role: "read" }],
	groups: [{ ...MockGroup, role: "read" }],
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

	it("does not call legacy org member or group APIs when loading an empty ACL", async () => {
		const legacyMembers = vi.spyOn(API, "getOrganizationPaginatedMembers");
		const legacyGroups = vi.spyOn(API, "getGroupsByOrganization");
		server.use(
			http.get(aclPath, () => HttpResponse.json({ users: [], groups: [] })),
			http.get(`${aclPath}/available`, () =>
				HttpResponse.json(MockChatModelACLAvailable),
			),
		);

		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<ChatModelSharingDialog
					open
					onOpenChange={vi.fn()}
					organizationId={MockOrganization.id}
					modelId="model-1"
					modelName="GPT-5"
				/>
			</QueryClientProvider>,
		);

		await screen.findByText("No members or groups have permission yet");
		expect(
			screen.getByRole("button", { name: "Save permissions" }),
		).toBeDisabled();
		expect(legacyMembers).not.toHaveBeenCalled();
		expect(legacyGroups).not.toHaveBeenCalled();
	});

	it("hydrates populated ACL principals without calling legacy discovery APIs", async () => {
		const legacyMembers = vi.spyOn(API, "getOrganizationPaginatedMembers");
		const legacyGroups = vi.spyOn(API, "getGroupsByOrganization");
		server.use(
			http.get(aclPath, () => HttpResponse.json(populatedACL)),
			http.get(`${aclPath}/available`, () =>
				HttpResponse.json(MockChatModelACLAvailable),
			),
		);

		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<ChatModelSharingDialog
					open
					onOpenChange={vi.fn()}
					organizationId={MockOrganization.id}
					modelId="model-1"
					modelName="GPT-5"
				/>
			</QueryClientProvider>,
		);

		await screen.findByRole("row", {
			name: new RegExp(MockUserMember.username, "i"),
		});
		expect(screen.queryByText(MockUserMember.id)).toBeNull();
		expect(screen.queryByText(MockGroup.id)).toBeNull();
		expect(legacyMembers).not.toHaveBeenCalled();
		expect(legacyGroups).not.toHaveBeenCalled();
	});

	it("allows removing and saving existing ACL entries when candidate discovery fails", async () => {
		const updates: unknown[] = [];
		server.use(
			http.get(aclPath, () => HttpResponse.json(populatedACL)),
			http.get(`${aclPath}/available`, () =>
				HttpResponse.json(
					{ message: "Unable to discover principals" },
					{ status: 500 },
				),
			),
			http.patch<PathParams, UpdateChatModelACLRequest>(
				aclPath,
				async ({ params, request }) => {
					updates.push({ ...params, body: await request.json() });
					return new HttpResponse(null, { status: 204 });
				},
			),
		);
		const user = userEvent.setup();

		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<ChatModelSharingDialog
					open
					onOpenChange={vi.fn()}
					organizationId={MockOrganization.id}
					modelId="model-1"
					modelName="GPT-5"
				/>
			</QueryClientProvider>,
		);

		await screen.findByRole("row", {
			name: new RegExp(MockUserMember.username, "i"),
		});
		await user.click(
			screen.getByRole("button", { name: "Search for user or group" }),
		);
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Unable to discover principals",
		);

		await user.click(
			screen.getByRole("button", {
				name: `Remove ${MockGroup.display_name}`,
			}),
		);
		await user.click(screen.getByRole("button", { name: "Save permissions" }));

		await waitFor(() =>
			expect(updates).toStrictEqual([
				{
					organization: MockOrganization.id,
					model: "model-1",
					body: { group_roles: { [MockGroup.id]: "" } },
				},
			]),
		);
	});

	it("refetches fresh ACL data when reopened after closing", async () => {
		let currentACL: ChatModelACL = populatedACL;
		const refreshedACL: ChatModelACL = {
			users: [{ ...MockUserOwner, role: "read" }],
			groups: [{ ...MockGroup2, role: "read" }],
		};
		let aclRequests = 0;
		server.use(
			http.get(aclPath, () => {
				aclRequests += 1;
				return HttpResponse.json(currentACL);
			}),
			http.get(`${aclPath}/available`, () =>
				HttpResponse.json(MockChatModelACLAvailable),
			),
		);

		const ReopenableDialog = () => {
			const [open, setOpen] = useState(true);
			return (
				<>
					<button type="button" onClick={() => setOpen(true)}>
						Open permissions
					</button>
					<ChatModelSharingDialog
						open={open}
						onOpenChange={setOpen}
						organizationId={MockOrganization.id}
						modelId="model-1"
						modelName="GPT-5"
					/>
				</>
			);
		};

		const user = userEvent.setup();
		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<ReopenableDialog />
			</QueryClientProvider>,
		);

		await screen.findByRole("row", {
			name: new RegExp(MockUserMember.username, "i"),
		});
		await user.click(screen.getByRole("button", { name: "Cancel" }));
		await waitFor(() =>
			expect(
				screen.queryByRole("dialog", { name: "Model permissions" }),
			).toBeNull(),
		);

		currentACL = refreshedACL;
		await user.click(screen.getByRole("button", { name: "Open permissions" }));

		await screen.findByRole("row", {
			name: new RegExp(MockUserOwner.username, "i"),
		});
		expect(
			screen.queryByRole("row", {
				name: new RegExp(MockUserMember.username, "i"),
			}),
		).toBeNull();
		expect(aclRequests).toBe(2);
	});

	it("preserves unsaved draft edits and stays open when saving fails", async () => {
		server.use(
			http.get(aclPath, () => HttpResponse.json(populatedACL)),
			http.get(`${aclPath}/available`, () =>
				HttpResponse.json(MockChatModelACLAvailable),
			),
			http.patch(aclPath, () =>
				HttpResponse.json({ message: "Unable to save ACL" }, { status: 500 }),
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
		await user.click(screen.getByRole("button", { name: "Save permissions" }));

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"Unable to save ACL",
		);
		expect(
			screen.getByRole("dialog", { name: "Model permissions" }),
		).toHaveAttribute("data-state", "open");
		expect(
			screen.queryByRole("row", {
				name: new RegExp(MockGroup.display_name || MockGroup.name, "i"),
			}),
		).toBeNull();
		expect(
			screen.getByRole("button", { name: "Save permissions" }),
		).toBeEnabled();
		expect(onOpenChange).not.toHaveBeenCalledWith(false);
	});
});
