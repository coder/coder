import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockGroup,
	MockGroup2,
	MockMCPServerConfigACLAvailable,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { MockCoderMCPServer } from "../testFixtures";
import { MCPServerSharingDialog } from "./MCPServerSharingDialog";

const emptyACL: TypesGen.MCPServerConfigACL = { users: [], groups: [] };
const populatedACL: TypesGen.MCPServerConfigACL = {
	users: [{ ...MockUserMember, role: "read" }],
	groups: [{ ...MockGroup, role: "read" }],
};
const refreshedACL: TypesGen.MCPServerConfigACL = {
	users: [{ ...MockUserOwner, role: "read" }],
	groups: [{ ...MockGroup2, role: "read" }],
};

const mockDialogApi = ({
	acl = emptyACL,
	availableError,
	updateError,
}: {
	acl?: TypesGen.MCPServerConfigACL;
	availableError?: Error;
	updateError?: Error;
} = {}) => {
	const getMembers = vi
		.spyOn(API, "getOrganizationPaginatedMembers")
		.mockRejectedValue(
			new Error("Legacy organization member discovery must not be called"),
		);
	const getGroups = vi
		.spyOn(API, "getGroupsByOrganization")
		.mockRejectedValue(
			new Error("Legacy organization group discovery must not be called"),
		);
	const getACL = vi
		.spyOn(API.experimental, "getMCPServerConfigACL")
		.mockResolvedValue(acl);
	if (availableError) {
		vi.spyOn(
			API.experimental,
			"getMCPServerConfigACLAvailable",
		).mockRejectedValue(availableError);
	} else {
		vi.spyOn(
			API.experimental,
			"getMCPServerConfigACLAvailable",
		).mockResolvedValue(MockMCPServerConfigACLAvailable);
	}
	const updateACL = updateError
		? vi
				.spyOn(API.experimental, "updateMCPServerConfigACL")
				.mockRejectedValue(updateError)
		: vi
				.spyOn(API.experimental, "updateMCPServerConfigACL")
				.mockResolvedValue();
	return { getMembers, getGroups, getACL, updateACL };
};

const renderDialog = (onOpenChange = vi.fn()) =>
	renderComponent(
		<QueryClientProvider client={createTestQueryClient()}>
			<MCPServerSharingDialog
				open
				onOpenChange={onOpenChange}
				organizationId={MockDefaultOrganization.id}
				serverId={MockCoderMCPServer.id}
				serverName={MockCoderMCPServer.display_name}
			/>
		</QueryClientProvider>,
	);

const ReopenableSharingDialog: React.FC = () => {
	const [open, setOpen] = useState(true);
	return (
		<>
			<button type="button" onClick={() => setOpen(true)}>
				Open sharing
			</button>
			<MCPServerSharingDialog
				open={open}
				onOpenChange={setOpen}
				organizationId={MockDefaultOrganization.id}
				serverId={MockCoderMCPServer.id}
				serverName={MockCoderMCPServer.display_name}
			/>
		</>
	);
};

describe("MCPServerSharingDialog", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("disables save and avoids legacy discovery endpoints for an empty ACL", async () => {
		const { getMembers, getGroups } = mockDialogApi({ acl: emptyACL });
		renderDialog();

		await screen.findByText("No members or groups have permission yet");

		expect(
			screen.getByRole("button", { name: "Save permissions" }),
		).toBeDisabled();
		expect(getMembers).not.toHaveBeenCalled();
		expect(getGroups).not.toHaveBeenCalled();
	});

	it("hydrates principals without calling legacy discovery endpoints or rendering raw IDs", async () => {
		const { getMembers, getGroups } = mockDialogApi({ acl: populatedACL });
		renderDialog();

		await screen.findByRole("row", {
			name: new RegExp(MockUserMember.username, "i"),
		});
		expect(
			screen.getByRole("row", {
				name: new RegExp(MockGroup.display_name || MockGroup.name, "i"),
			}),
		).toBeDefined();
		expect(screen.queryByText(MockUserMember.id)).toBeNull();
		expect(screen.queryByText(MockGroup.id)).toBeNull();
		expect(getMembers).not.toHaveBeenCalled();
		expect(getGroups).not.toHaveBeenCalled();
	});

	it("keeps existing ACL editable and saves removals when candidate discovery fails", async () => {
		const { updateACL } = mockDialogApi({
			acl: populatedACL,
			availableError: new Error("Unable to discover principals"),
		});
		const onOpenChange = vi.fn();
		const user = userEvent.setup();
		renderDialog(onOpenChange);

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
			screen.getByRole("button", { name: `Remove ${MockGroup.display_name}` }),
		);
		await user.click(screen.getByRole("button", { name: "Save permissions" }));

		await waitFor(() =>
			expect(updateACL).toHaveBeenCalledWith(
				MockDefaultOrganization.id,
				MockCoderMCPServer.id,
				{ group_roles: { [MockGroup.id]: "" } },
			),
		);
		expect(onOpenChange).toHaveBeenCalledWith(false);
	});

	it("refetches fresh ACL data when reopened", async () => {
		const { getACL } = mockDialogApi({ acl: populatedACL });
		let currentACL = populatedACL;
		getACL.mockImplementation(async () => currentACL);
		const user = userEvent.setup();
		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<ReopenableSharingDialog />
			</QueryClientProvider>,
		);

		await screen.findByRole("row", {
			name: new RegExp(MockUserMember.username, "i"),
		});
		await user.click(screen.getByRole("button", { name: "Cancel" }));
		await waitFor(() =>
			expect(
				screen.queryByRole("dialog", { name: "Server permissions" }),
			).toBeNull(),
		);

		currentACL = refreshedACL;
		await user.click(screen.getByRole("button", { name: "Open sharing" }));

		await screen.findByRole("row", {
			name: new RegExp(MockUserOwner.username, "i"),
		});
		expect(
			screen.queryByRole("row", {
				name: new RegExp(MockUserMember.username, "i"),
			}),
		).toBeNull();
		expect(getACL).toHaveBeenCalledTimes(2);
	});

	it("keeps the dialog open and save enabled when saving fails", async () => {
		mockDialogApi({
			acl: populatedACL,
			updateError: new Error("Unable to save ACL"),
		});
		const onOpenChange = vi.fn();
		const user = userEvent.setup();
		renderDialog(onOpenChange);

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
			screen.getByRole("dialog", { name: "Server permissions" }),
		).toHaveAttribute("data-state", "open");
		expect(
			screen.getByRole("button", { name: "Save permissions" }),
		).toBeEnabled();
		expect(
			screen.queryByRole("row", {
				name: new RegExp(MockGroup.display_name || MockGroup.name, "i"),
			}),
		).toBeNull();
		expect(onOpenChange).not.toHaveBeenCalledWith(false);
	});
});
