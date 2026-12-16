import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import type { Workspace, WorkspaceBuild } from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockDefaultOrganization,
	MockOutdatedWorkspace,
	MockRunningOutdatedWorkspace,
	MockTemplate,
	MockTemplateVersion,
	MockUserOwner,
	MockWorkspace,
	MockWorkspaceBuild,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import * as stories from "./WorkspacesPage.stories";

const { RendersWorkspaces, BatchUpdateRunningWorkspace } =
	composeStories(stories);

const makePage = (prefix: string): Workspace[] =>
	Array.from({ length: 25 }, (_, i) => ({
		...MockWorkspace,
		id: `${prefix}-workspace-${i}`,
		name: `${prefix}-workspace-${i}`,
	}));

describe("WorkspacesPage", () => {
	beforeEach(() => {
		vi.spyOn(API, "getTemplates").mockResolvedValue([MockTemplate]);
		vi.spyOn(API, "checkAuthorization").mockImplementation(async ({ checks }) =>
			Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
		);
		vi.spyOn(API, "getUsers").mockResolvedValue({
			users: [MockUserOwner],
			count: 1,
		});
		vi.spyOn(API, "getOrganizations").mockResolvedValue([
			MockDefaultOrganization,
		]);
		vi.spyOn(API, "getWorkspaceBuildParameters").mockResolvedValue([]);
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("updates the workspaces query offset and URL when navigating to the next page", async () => {
		const user = userEvent.setup();
		const page1 = makePage("page1");
		const page2 = makePage("page2");
		const getWorkspacesSpy = vi
			.spyOn(API, "getWorkspaces")
			.mockImplementation(async (req) => {
				if (req.offset === 25) {
					return { workspaces: page2, count: 50 };
				}
				return { workspaces: page1, count: 50 };
			});

		const { router } = renderWithAuth(<RendersWorkspaces />, {
			route: "/workspaces",
			path: "/workspaces",
		});

		await screen.findByText("page1-workspace-0");
		expect(getWorkspacesSpy).toHaveBeenCalledWith(
			expect.objectContaining({ q: "user:me", limit: 25, offset: 0 }),
		);

		await user.click(screen.getByRole("button", { name: /next page/i }));

		await screen.findByText("page2-workspace-0");
		await waitFor(() => {
			expect(screen.queryByText("page1-workspace-0")).toBeNull();
		});
		expect(getWorkspacesSpy).toHaveBeenCalledWith(
			expect.objectContaining({ q: "user:me", limit: 25, offset: 25 }),
		);
		expect(router.state.location.search).toContain("page=2");
	});

	it("disables the batch update submit button while processing and closes the dialog on completion", async () => {
		const user = userEvent.setup();
		const workspacesToUpdate: Workspace[] = [
			{ ...MockRunningOutdatedWorkspace, id: "1", name: "ws-1" },
			{ ...MockOutdatedWorkspace, id: "2", name: "ws-2" },
			{ ...MockOutdatedWorkspace, id: "3", name: "ws-3" },
		];
		const pendingUpdate = createDeferred<WorkspaceBuild>();

		vi.spyOn(API, "getWorkspaces").mockResolvedValue({
			workspaces: workspacesToUpdate,
			count: workspacesToUpdate.length,
		});
		vi.spyOn(API, "getTemplateVersion").mockResolvedValue(MockTemplateVersion);
		const updateWorkspaceSpy = vi
			.spyOn(API, "updateWorkspace")
			.mockReturnValue(pendingUpdate.promise);

		renderWithAuth(<BatchUpdateRunningWorkspace />, {
			route: "/workspaces",
			path: "/workspaces",
		});

		await screen.findByText("ws-1");
		await user.click(
			screen.getByRole("checkbox", { name: "Select all workspaces" }),
		);
		await user.click(screen.getByRole("button", { name: /bulk actions/i }));
		await user.click(await screen.findByRole("menuitem", { name: /update/i }));

		const dialog = await screen.findByRole("dialog", {
			name: /review updates/i,
		});
		await user.click(
			within(dialog).getByRole("checkbox", {
				name: /i acknowledge these risks\./i,
			}),
		);
		const updateButton = within(dialog).getByRole("button", {
			name: /update/i,
		});
		await user.click(updateButton);

		await waitFor(() => expect(updateButton).toBeDisabled());
		await within(dialog).findByText(
			"Waiting for workspaces to finish processing",
		);
		expect(updateWorkspaceSpy).toHaveBeenCalledTimes(3);

		pendingUpdate.resolve(MockWorkspaceBuild);

		await waitFor(() =>
			expect(
				screen.queryByRole("dialog", { name: /review updates/i }),
			).toBeNull(),
		);
	});
});
