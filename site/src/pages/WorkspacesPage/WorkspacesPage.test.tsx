import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { restoreAllMocks as restoreStoryMocks } from "storybook/test";
import { API } from "#/api/api";
import type {
	Workspace,
	WorkspaceAgent,
	WorkspaceBuild,
} from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockDefaultOrganization,
	MockOutdatedWorkspace,
	MockRunningOutdatedWorkspace,
	MockTemplate,
	MockTemplateVersion,
	MockUserOwner,
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceApp,
	MockWorkspaceBuild,
	MockWorkspaceResource,
	MockWorkspacesResponse,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import * as stories from "./WorkspacesPage.stories";
import * as viewStories from "./WorkspacesPageView.stories";

const {
	RendersWorkspaces,
	BatchUpdateRunningWorkspace,
	FiltersWorkspaceAppsByHealthAndVisibility,
} = composeStories(stories);
const { MultipleAppsFromDifferentAgents, InvalidAppUrl } =
	composeStories(viewStories);

describe("workspace app shortcuts", () => {
	afterEach(() => {
		restoreStoryMocks();
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it.each([
		[
			"apps from every agent",
			MultipleAppsFromDifferentAgents,
			/^Open (VS Code Web|pgAdmin|Claude Code)$/,
			["code-server", "pgadmin", "claude-code"],
		],
		[
			"visible apps with healthy or disabled checks",
			FiltersWorkspaceAppsByHealthAndVisibility,
			/^Open .* App$/i,
			["healthy-app", "disabled-app"],
		],
	] as const)("opens shortcuts for %s", async (_, Story, name, slugs) => {
		const user = userEvent.setup();
		const popups: { location: { href: string } }[] = [];
		vi.stubGlobal("open", () => {
			const popup = { location: { href: "" } };
			popups.push(popup);
			return popup;
		});
		await Story.load();
		renderWithAuth(<Story />, { route: "/workspaces", path: "/workspaces" });

		for (const shortcut of await screen.findAllByRole("link", { name })) {
			await user.click(shortcut);
		}
		expect(popups.map((popup) => popup.location.href)).toEqual(
			slugs.map((slug) => expect.stringContaining(`/apps/${slug}/`)),
		);
	});

	it("targets a new tab without a referrer only for tab shortcuts", async () => {
		const agent = {
			...MockWorkspaceAgent,
			display_apps: [],
			apps: [
				{ ...MockWorkspaceApp, open_in: "tab" },
				{
					...MockWorkspaceApp,
					id: "popup",
					slug: "popup",
					display_name: "Popup",
					open_in: "slim-window",
				},
			],
		} satisfies WorkspaceAgent;
		const workspace = {
			...MockWorkspace,
			latest_build: {
				...MockWorkspace.latest_build,
				resources: [{ ...MockWorkspaceResource, agents: [agent] }],
			},
		};
		renderWithAuth(
			<MultipleAppsFromDifferentAgents workspaces={[workspace]} />,
			{
				route: "/workspaces",
				path: "/workspaces",
			},
		);

		const tab = await screen.findByRole<HTMLAnchorElement>("link", {
			name: "Open Test App",
		});
		expect(tab.href).toContain("/apps/test-app/");
		expect(tab.target).toBe("_blank");
		expect(tab.rel).toBe("noreferrer");
		const popup = screen.getByRole<HTMLAnchorElement>("link", {
			name: "Open Popup",
		});
		expect(popup.target).toBe("");
		expect(popup.rel).toBe("");
	});

	it("stays on the workspace list when clicking an invalid app shortcut", async () => {
		const user = userEvent.setup();
		const { router } = renderWithAuth(<InvalidAppUrl />, {
			route: "/workspaces",
			path: "/workspaces",
		});
		await user.click(
			await screen.findByRole("button", {
				name: /Broken App has an invalid URL/i,
			}),
		);
		expect(router.state.location.pathname).toBe("/workspaces");
	});
});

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
		const getWorkspacesSpy = vi
			.spyOn(API, "getWorkspaces")
			.mockResolvedValue(MockWorkspacesResponse);

		const { router } = renderWithAuth(<RendersWorkspaces />, {
			route: "/workspaces",
			path: "/workspaces",
		});

		const next = await screen.findByRole("button", { name: /next page/i });
		expect(getWorkspacesSpy).toHaveBeenCalledWith(
			expect.objectContaining({ q: "owner:me", limit: 25, offset: 0 }),
		);

		await user.click(next);
		await waitFor(() =>
			expect(getWorkspacesSpy).toHaveBeenCalledWith(
				expect.objectContaining({ q: "owner:me", limit: 25, offset: 25 }),
			),
		);
		expect(new URLSearchParams(router.state.location.search).get("page")).toBe(
			"2",
		);
	});

	it("blocks duplicate batch updates and clears the selection on completion", async () => {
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

		const selectAll = await screen.findByRole("checkbox", {
			name: "Select all workspaces",
		});
		await waitFor(() => expect(selectAll).toBeEnabled());
		await user.click(selectAll);
		expect(selectAll).toBeChecked();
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
		await user.click(updateButton);
		expect(updateWorkspaceSpy).toHaveBeenCalledTimes(workspacesToUpdate.length);
		for (const { id } of workspacesToUpdate) {
			expect(updateWorkspaceSpy).toHaveBeenCalledWith(
				expect.objectContaining({ id }),
			);
		}

		pendingUpdate.resolve(MockWorkspaceBuild);
		await waitFor(() =>
			expect(
				screen.getByRole("checkbox", { name: "Select all workspaces" }),
			).not.toBeChecked(),
		);
	});
});
