import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import {
	MockDefaultOrganization,
	MockGroup,
	MockMCPServerConfigACL,
	MockMCPServerConfigACLAvailable,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { MockCoderMCPServer } from "../testFixtures";
import * as stories from "./MCPServerSharingDialog.stories";

const {
	EmptyACL,
	HydratedPrincipalsRenderWithoutIDs,
	CandidateDiscoveryFailureKeepsACLUsable,
	InitialACLFailureIsBlocking,
	SaveErrorKeepsEditorOpen,
} = composeStories(stories);

const mockDialogApi = () => {
	const getMembers = vi
		.spyOn(API, "getOrganizationPaginatedMembers")
		.mockRejectedValue(new Error("Legacy member discovery must not be called"));
	const getGroups = vi
		.spyOn(API, "getGroupsByOrganization")
		.mockRejectedValue(new Error("Legacy group discovery must not be called"));
	const getACL = vi
		.spyOn(API.experimental, "getMCPServerConfigACL")
		.mockResolvedValue(MockMCPServerConfigACL);
	const available = vi
		.spyOn(API.experimental, "getMCPServerConfigACLAvailable")
		.mockResolvedValue(MockMCPServerConfigACLAvailable);
	const updateACL = vi
		.spyOn(API.experimental, "updateMCPServerConfigACL")
		.mockResolvedValue();
	return { getMembers, getGroups, getACL, available, updateACL };
};

const SharingDialogWithOpenToggle: React.FC = () => {
	const [open, setOpen] = useState(true);
	return (
		<>
			<button type="button" onClick={() => setOpen(true)}>
				Open sharing
			</button>
			<HydratedPrincipalsRenderWithoutIDs open={open} onOpenChange={setOpen} />
		</>
	);
};

describe("MCPServerSharingDialog", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("saves the first group on an empty ACL without legacy discovery", async () => {
		const { getMembers, getGroups, getACL, updateACL } = mockDialogApi();
		getACL.mockResolvedValue({ users: [], groups: [] });
		const user = userEvent.setup();
		const onOpenChange = vi.fn();
		render(<EmptyACL onOpenChange={onOpenChange} />);

		const search = await screen.findByRole("button", {
			name: "Search for user or group",
		});
		const save = screen.getByRole("button", { name: "Save permissions" });
		await user.click(save);
		expect(updateACL).not.toHaveBeenCalled();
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
		expect(updateACL).toHaveBeenCalledExactlyOnceWith(
			MockDefaultOrganization.id,
			MockCoderMCPServer.id,
			{ group_roles: { [MockGroup.id]: "read" } },
		);
		expect(getMembers).not.toHaveBeenCalled();
		expect(getGroups).not.toHaveBeenCalled();
	});

	it("cannot save when the initial server ACL fails to load", async () => {
		const { getACL, updateACL } = mockDialogApi();
		getACL.mockRejectedValue(new Error("Unable to load ACL"));
		const user = userEvent.setup();
		const onOpenChange = vi.fn();
		render(<InitialACLFailureIsBlocking onOpenChange={onOpenChange} />);

		await screen.findByRole("alert");
		await user.click(screen.getByRole("button", { name: "Save permissions" }));
		expect(updateACL).not.toHaveBeenCalled();
		expect(onOpenChange).not.toHaveBeenCalled();
	});

	it("keeps existing ACL editable and saves removals when candidate discovery fails", async () => {
		const { available, updateACL } = mockDialogApi();
		available.mockRejectedValue(new Error("Unable to discover principals"));
		const onOpenChange = vi.fn();
		const user = userEvent.setup();
		render(
			<CandidateDiscoveryFailureKeepsACLUsable onOpenChange={onOpenChange} />,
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
		expect(updateACL).toHaveBeenCalledExactlyOnceWith(
			MockDefaultOrganization.id,
			MockCoderMCPServer.id,
			{ group_roles: { [MockGroup.id]: "" } },
		);
	});

	it("discards canceled edits and saves against the refreshed ACL without legacy discovery", async () => {
		const { getACL, getMembers, getGroups, updateACL } = mockDialogApi();
		const user = userEvent.setup();
		render(<SharingDialogWithOpenToggle />);

		await user.click(
			await screen.findByRole("button", {
				name: `Remove ${MockUserMember.username}`,
			}),
		);
		await user.click(screen.getByRole("button", { name: "Cancel" }));
		getACL.mockResolvedValue({
			users: [{ ...MockUserOwner, role: "read" }],
			groups: [],
		});
		await user.click(screen.getByRole("button", { name: "Open sharing" }));
		await user.click(
			await screen.findByRole("button", {
				name: `Remove ${MockUserOwner.username}`,
			}),
		);
		expect(getACL).toHaveBeenCalledTimes(2);
		await user.click(screen.getByRole("button", { name: "Save permissions" }));
		await waitFor(() =>
			expect(updateACL).toHaveBeenCalledExactlyOnceWith(
				MockDefaultOrganization.id,
				MockCoderMCPServer.id,
				{ user_roles: { [MockUserOwner.id]: "" } },
			),
		);
		expect(getMembers).not.toHaveBeenCalled();
		expect(getGroups).not.toHaveBeenCalled();
	});

	it("retries the same draft and closes only after a successful save", async () => {
		const { updateACL } = mockDialogApi();
		updateACL.mockRejectedValueOnce(new Error("Unable to save ACL"));
		const onOpenChange = vi.fn();
		const user = userEvent.setup();
		render(<SaveErrorKeepsEditorOpen onOpenChange={onOpenChange} />);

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
		const removal = [
			MockDefaultOrganization.id,
			MockCoderMCPServer.id,
			{ group_roles: { [MockGroup.id]: "" } },
		];
		expect(updateACL.mock.calls).toStrictEqual([removal, removal]);
	});
});
