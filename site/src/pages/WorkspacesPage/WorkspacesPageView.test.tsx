import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { useState } from "react";
import { API, ParameterValidationError } from "#/api/api";
import type { Workspace } from "#/api/typesGenerated";
import type { UseFilterResult } from "#/components/Filter/Filter";
import type { WorkspacePermissions } from "#/modules/workspaces/permissions";
import {
	MockDeletingWorkspace,
	MockPendingWorkspace,
	MockRunningOutdatedWorkspace,
	MockStartingWorkspace,
	MockStoppedWorkspace,
	MockTemplate,
	MockTemplateVersion2,
	MockWorkspace,
	mockApiError,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { WorkspacesPageView } from "./WorkspacesPageView";

const createFilter = (used = false): UseFilterResult => ({
	query: "",
	values: {},
	used,
	update: vi.fn(),
	debounceUpdate: vi.fn(),
	cancelDebounce: vi.fn(),
});

const defaultProps = {
	error: undefined,
	workspaces: [],
	checkedWorkspaces: [],
	count: 0,
	filter: createFilter(),
	page: 1,
	limit: 25,
	onPageChange: vi.fn(),
	onCheckChange: vi.fn(),
	isRunningBatchAction: false,
	onBatchDeleteTransition: vi.fn(),
	onBatchUpdateTransition: vi.fn(),
	onBatchStartTransition: vi.fn(),
	onBatchStopTransition: vi.fn(),
	templatesFetchStatus: "success" as const,
	templates: [MockTemplate],
	canCreateTemplate: false,
	canCreateWorkspace: true,
	canChangeVersions: false,
	onActionSuccess: vi.fn().mockResolvedValue(undefined),
	onActionError: vi.fn(),
};

const stoppedWorkspace = { ...MockStoppedWorkspace, name: "stopped" };
const pendingWorkspace = { ...MockPendingWorkspace, name: "pending" };
const runningWorkspace = { ...MockWorkspace, name: "running" };
const deletingWorkspace = { ...MockDeletingWorkspace, name: "deleting" };
const templateInaccessibleWorkspace = {
	...MockStoppedWorkspace,
	id: "ws-template-inaccessible",
	name: "template-inaccessible",
	template_loaded: false,
};
const mockCancelableWorkspace = {
	...MockStartingWorkspace,
	template_allow_user_cancel_workspace_jobs: true,
};

function renderSelection(
	initialWorkspaces: readonly Workspace[],
	refreshedWorkspaces?: readonly Workspace[],
) {
	const onCheckChange = vi.fn();
	const View = () => {
		const [workspaces, setWorkspaces] = useState(initialWorkspaces);
		const [checkedWorkspaces, setCheckedWorkspaces] = useState<
			readonly Workspace[]
		>([]);

		return (
			<>
				{refreshedWorkspaces && (
					<button
						type="button"
						onClick={() => setWorkspaces(refreshedWorkspaces)}
					>
						Refresh workspaces
					</button>
				)}
				<WorkspacesPageView
					{...defaultProps}
					workspaces={workspaces}
					count={workspaces.length}
					checkedWorkspaces={workspaces.filter((workspace) =>
						checkedWorkspaces.some((selected) => selected.id === workspace.id),
					)}
					onCheckChange={(selected) => {
						onCheckChange(selected);
						setCheckedWorkspaces(selected);
					}}
				/>
			</>
		);
	};

	renderWithAuth(<View />);
	return onCheckChange;
}

describe("WorkspacesPageView", () => {
	it.each([
		[
			"mixed eligibility",
			[
				stoppedWorkspace,
				pendingWorkspace,
				runningWorkspace,
				deletingWorkspace,
				templateInaccessibleWorkspace,
			],
		],
		["all eligible", [stoppedWorkspace, runningWorkspace]],
	])(
		"selects and deselects eligible workspaces with %s",
		async (_name, workspaces) => {
			const user = userEvent.setup();
			const onCheckChange = renderSelection(workspaces);
			const selectAll = await screen.findByRole("checkbox", {
				name: "Select all workspaces",
			});

			await user.click(
				screen.getByRole("checkbox", { name: "Select workspace stopped" }),
			);
			expect(onCheckChange).toHaveBeenLastCalledWith([stoppedWorkspace]);

			await user.click(selectAll);
			expect(onCheckChange).toHaveBeenLastCalledWith([
				stoppedWorkspace,
				runningWorkspace,
			]);

			await user.click(
				screen.getByRole("checkbox", { name: "Select workspace running" }),
			);
			expect(onCheckChange).toHaveBeenLastCalledWith([stoppedWorkspace]);

			await user.click(selectAll);
			expect(onCheckChange).toHaveBeenLastCalledWith([
				stoppedWorkspace,
				runningWorkspace,
			]);

			await user.click(selectAll);
			expect(onCheckChange).toHaveBeenLastCalledWith([]);
		},
	);

	it.each([pendingWorkspace, deletingWorkspace])(
		"clears a selected workspace after it becomes $name on refresh",
		async (disabledWorkspace) => {
			const user = userEvent.setup();
			const onCheckChange = renderSelection(
				[runningWorkspace],
				[
					{
						...disabledWorkspace,
						id: runningWorkspace.id,
						name: runningWorkspace.name,
					},
				],
			);
			const selectAll = await screen.findByRole("checkbox", {
				name: "Select all workspaces",
			});

			await user.click(selectAll);
			expect(onCheckChange).toHaveBeenLastCalledWith([runningWorkspace]);
			await user.click(
				screen.getByRole("button", { name: "Refresh workspaces" }),
			);
			await user.click(selectAll);
			expect(onCheckChange).toHaveBeenLastCalledWith([]);
			expect(onCheckChange).toHaveBeenCalledTimes(2);

			await user.click(selectAll);
			expect(onCheckChange).toHaveBeenCalledTimes(2);
		},
	);

	it("does not select workspaces when no rows are eligible", async () => {
		const user = userEvent.setup();
		const onCheckChange = renderSelection([
			pendingWorkspace,
			deletingWorkspace,
		]);

		await user.click(
			await screen.findByRole("checkbox", { name: "Select all workspaces" }),
		);
		await user.click(
			screen.getByRole("checkbox", { name: "Select workspace pending" }),
		);
		await user.click(
			screen.getByRole("checkbox", { name: "Select workspace deleting" }),
		);

		expect(onCheckChange).not.toHaveBeenCalled();
	});

	it("keeps selection checkboxes out of header cells", async () => {
		renderSelection([stoppedWorkspace]);

		const nameHeader = await screen.findByRole("columnheader", {
			name: "Name",
		});
		const rowHeader = screen.getByRole("rowheader", { name: /stopped/ });

		expect(within(nameHeader).queryByRole("checkbox")).toBeNull();
		expect(within(rowHeader).queryByRole("checkbox")).toBeNull();
	});

	it("hides the New workspace button and explains the missing permission", async () => {
		renderWithAuth(
			<WorkspacesPageView {...defaultProps} canCreateWorkspace={false} />,
		);

		await screen.findByText(/don't have permission to create workspaces/i);
		expect(
			screen.queryByRole("button", { name: /new workspace/i }),
		).not.toBeInTheDocument();
	});

	it("shows the New workspace button when the user can create workspaces", async () => {
		renderWithAuth(<WorkspacesPageView {...defaultProps} />);

		expect(
			await screen.findByRole("button", { name: /new workspace/i }),
		).toBeInTheDocument();
	});

	it("shows the filter empty state instead of the no-permission empty state when a filter is active", async () => {
		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				canCreateWorkspace={false}
				filter={createFilter(true)}
			/>,
		);

		await screen.findByRole("heading", {
			name: /no workspaces match your search\./i,
		});
		expect(
			screen.queryByText(/don't have permission to create workspaces/i),
		).not.toBeInTheDocument();
		expect(
			screen.queryByRole("button", { name: /new workspace/i }),
		).not.toBeInTheDocument();
	});

	it("shows the filter empty state when the user can create workspaces but the filter matches nothing", async () => {
		renderWithAuth(
			<WorkspacesPageView {...defaultProps} filter={createFilter(true)} />,
		);

		await screen.findByRole("heading", {
			name: /no workspaces match your search\./i,
		});
		expect(
			screen.queryByText(/don't have permission to create workspaces/i),
		).not.toBeInTheDocument();
	});

	it("opens a workspace from its name link, not the row, with the keyboard", async () => {
		const user = userEvent.setup();
		const { router } = renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[MockWorkspace]}
				count={1}
			/>,
		);

		const checkbox = await screen.findByRole("checkbox", {
			name: `Select workspace ${MockWorkspace.name}`,
		});
		screen.getByRole("checkbox", { name: "Select all workspaces" }).focus();
		await user.tab();
		expect(checkbox).toHaveFocus();
		await user.tab();
		expect(
			screen.getByRole("link", { name: MockWorkspace.name }),
		).toHaveFocus();

		await user.keyboard("{Enter}");
		expect(router.state.location.pathname).toBe(
			`/@${MockWorkspace.owner_name}/${MockWorkspace.name}`,
		);
	});

	it("does not open a workspace whose template is inaccessible", async () => {
		const user = userEvent.setup();
		const { router } = renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[templateInaccessibleWorkspace]}
				count={1}
			/>,
			{
				path: "/workspaces",
				route: "/workspaces",
				extraRoutes: [{ path: "/@:owner/:workspace", element: null }],
			},
		);

		await user.click(
			await screen.findByText(templateInaccessibleWorkspace.name),
		);
		expect(router.state.location.pathname).toBe("/workspaces");
	});

	it("restarts a running workspace from the overflow menu", async () => {
		const user = userEvent.setup();
		const restartSpy = vi
			.spyOn(API, "restartWorkspace")
			.mockResolvedValue(undefined);

		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[MockWorkspace]}
				count={1}
			/>,
		);

		await screen.findByText(MockWorkspace.name);
		await user.click(screen.getByTestId("workspace-options-button"));

		const restartItem = await screen.findByRole("menuitem", {
			name: /restart/i,
		});
		await user.click(restartItem);

		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: /restart/i }));

		await waitFor(() =>
			expect(restartSpy).toHaveBeenCalledWith(
				expect.objectContaining({ workspace: MockWorkspace }),
			),
		);
	});

	it.each(["Stop…", "Delete…"])(
		"returns focus to the overflow menu trigger when the %s dialog is canceled",
		async (itemName) => {
			const user = userEvent.setup();
			renderWithAuth(
				<WorkspacesPageView
					{...defaultProps}
					workspaces={[MockWorkspace]}
					count={1}
				/>,
			);

			const trigger = await screen.findByRole("button", {
				name: "Workspace actions",
			});
			await user.click(trigger);
			await user.click(await screen.findByRole("menuitem", { name: itemName }));
			const dialog = await screen.findByRole("dialog");
			await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

			await waitFor(() => expect(trigger).toHaveFocus());
		},
	);

	it("returns focus to the overflow menu trigger when the delete error dialog closes", async () => {
		const user = userEvent.setup();
		vi.spyOn(API, "deleteWorkspace").mockRejectedValueOnce({
			...mockApiError({ message: "Workspace is locked." }),
			code: "ERR_BAD_REQUEST",
		});
		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[MockWorkspace]}
				count={1}
			/>,
		);

		const trigger = await screen.findByRole("button", {
			name: "Workspace actions",
		});
		await user.click(trigger);
		await user.click(await screen.findByRole("menuitem", { name: "Delete…" }));
		const deleteDialog = await screen.findByRole("dialog");
		await user.type(
			within(deleteDialog).getByLabelText("Workspace name"),
			MockWorkspace.name,
		);
		await user.click(
			within(deleteDialog).getByRole("button", { name: "Delete" }),
		);
		await screen.findByRole("dialog", { name: "Error deleting workspace" });
		await user.keyboard("{Escape}");

		await waitFor(() => expect(trigger).toHaveFocus());
	});

	it("does not fetch template versions while the change version dialog is closed", async () => {
		const getTemplateVersions = vi.spyOn(API, "getTemplateVersions");
		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[MockWorkspace]}
				count={1}
			/>,
		);

		await screen.findByRole("button", { name: "Workspace actions" });
		expect(getTemplateVersions).not.toHaveBeenCalled();
	});

	it("returns focus to the overflow menu trigger when the update parameters dialog closes", async () => {
		const user = userEvent.setup();
		server.use(
			http.post("/api/v2/authcheck", () => {
				const permissions: WorkspacePermissions = {
					readWorkspace: true,
					shareWorkspace: true,
					updateWorkspace: true,
					updateWorkspaceVersion: true,
					deleteFailedWorkspace: false,
				};
				return HttpResponse.json(permissions);
			}),
		);
		vi.spyOn(API, "changeWorkspaceVersion").mockRejectedValueOnce(
			new ParameterValidationError(MockTemplateVersion2.id, [
				{ field: "region", detail: "Region is required." },
			]),
		);
		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[MockWorkspace]}
				count={1}
			/>,
		);

		const trigger = await screen.findByRole("button", {
			name: "Workspace actions",
		});
		await user.click(trigger);
		await user.click(
			await screen.findByRole("menuitem", { name: "Change version…" }),
		);
		const versionDialog = await screen.findByRole("dialog");
		await user.click(
			await within(versionDialog).findByRole("button", {
				name: "Template version",
			}),
		);
		await user.click(
			await screen.findByRole("option", {
				name: new RegExp(MockTemplateVersion2.name),
			}),
		);
		await user.click(
			within(versionDialog).getByRole("button", { name: "Change" }),
		);
		const parametersDialog = await screen.findByRole("dialog", {
			name: "Update workspace parameters",
		});
		await user.click(
			within(parametersDialog).getByRole("button", { name: "Cancel" }),
		);

		await waitFor(() => expect(trigger).toHaveFocus());
	});

	it("returns focus to the Cancel build button when its dialog is canceled", async () => {
		const user = userEvent.setup();
		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[mockCancelableWorkspace]}
				count={1}
			/>,
		);

		const cancelBuildButton = await screen.findByRole("button", {
			name: "Cancel build",
		});
		await user.click(cancelBuildButton);
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

		await waitFor(() => expect(cancelBuildButton).toHaveFocus());
	});

	it("moves focus to the workspace name link once Cancel build is confirmed", async () => {
		const user = userEvent.setup();
		vi.spyOn(API, "cancelWorkspaceBuild").mockReturnValueOnce(
			new Promise(() => {}),
		);
		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[mockCancelableWorkspace]}
				count={1}
			/>,
		);

		await user.click(
			await screen.findByRole("button", { name: "Cancel build" }),
		);
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Confirm" }));

		await waitFor(() =>
			expect(
				screen.getByRole("link", { name: mockCancelableWorkspace.name }),
			).toHaveFocus(),
		);
	});

	it("returns focus to the update button when its dialog is canceled", async () => {
		const user = userEvent.setup();
		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[MockRunningOutdatedWorkspace]}
				count={1}
			/>,
		);

		const updateButton = await screen.findByRole("button", {
			name: "Update and restart workspace",
		});
		await user.click(updateButton);
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

		await waitFor(() => expect(updateButton).toHaveFocus());
	});

	it("moves focus to the workspace name link once an update is confirmed", async () => {
		const user = userEvent.setup();
		vi.spyOn(API, "updateWorkspace").mockReturnValueOnce(new Promise(() => {}));
		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[MockRunningOutdatedWorkspace]}
				count={1}
			/>,
		);

		await user.click(
			await screen.findByRole("button", {
				name: "Update and restart workspace",
			}),
		);
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Update" }));

		await waitFor(() =>
			expect(
				screen.getByRole("link", { name: MockRunningOutdatedWorkspace.name }),
			).toHaveFocus(),
		);
	});

	it("does not offer restart for a stopped workspace", async () => {
		const user = userEvent.setup();

		renderWithAuth(
			<WorkspacesPageView
				{...defaultProps}
				workspaces={[MockStoppedWorkspace]}
				count={1}
			/>,
		);

		await screen.findByText(MockStoppedWorkspace.name);
		await user.click(screen.getByTestId("workspace-options-button"));

		await screen.findByRole("menuitem", { name: /settings/i });
		expect(
			screen.queryByRole("menuitem", { name: /restart/i }),
		).not.toBeInTheDocument();
	});

	describe("row keyboard navigation", () => {
		const renderRows = () =>
			renderWithAuth(
				<WorkspacesPageView
					{...defaultProps}
					workspaces={[runningWorkspace, pendingWorkspace, stoppedWorkspace]}
					count={3}
				/>,
			);

		it("moves to the same column in adjacent rows and stops at the edges", async () => {
			const user = userEvent.setup();
			renderRows();
			const linkFor = (name: string) => screen.getByRole("link", { name });
			(
				await screen.findByRole("link", { name: runningWorkspace.name })
			).focus();

			await user.keyboard("{ArrowUp}");
			expect(linkFor(runningWorkspace.name)).toHaveFocus();
			await user.keyboard("{ArrowDown}");
			expect(linkFor(pendingWorkspace.name)).toHaveFocus();
			await user.keyboard("{ArrowDown}{ArrowDown}");
			expect(linkFor(stoppedWorkspace.name)).toHaveFocus();
			await user.keyboard("{ArrowUp}");
			expect(linkFor(pendingWorkspace.name)).toHaveFocus();
		});

		it("falls back to the nearest control and keeps the column for later moves", async () => {
			const user = userEvent.setup();
			renderRows();
			(
				await screen.findByRole("checkbox", {
					name: `Select workspace ${runningWorkspace.name}`,
				})
			).focus();

			await user.keyboard("{ArrowDown}");
			expect(
				screen.getByRole("link", { name: pendingWorkspace.name }),
			).toHaveFocus();
			await user.keyboard("{ArrowDown}");
			expect(
				screen.getByRole("checkbox", {
					name: `Select workspace ${stoppedWorkspace.name}`,
				}),
			).toHaveFocus();
		});

		it("moves between the last controls of action cells without opening a menu", async () => {
			const user = userEvent.setup();
			renderRows();
			const [runningActions, , stoppedActions] = await screen.findAllByRole(
				"button",
				{ name: "Workspace actions" },
			);
			stoppedActions.focus();

			await user.keyboard("{ArrowUp}{ArrowUp}");
			expect(runningActions).toHaveFocus();
			await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}");
			expect(stoppedActions).toHaveFocus();

			await user.keyboard("{Enter}");
			await screen.findByRole("menu");
			await user.keyboard("{ArrowUp}");
			expect(screen.getAllByRole("menuitem")).toContain(document.activeElement);
		});
	});

	describe("range selection", () => {
		afterEach(() => {
			vi.restoreAllMocks();
		});

		const mockAlpha = { ...MockWorkspace, id: "ws-alpha", name: "alpha" };
		const mockBravo = {
			...MockPendingWorkspace,
			id: "ws-bravo",
			name: "bravo",
		};
		const mockCharlie = {
			...MockStoppedWorkspace,
			id: "ws-charlie",
			name: "charlie",
		};
		const mockDelta = { ...MockWorkspace, id: "ws-delta", name: "delta" };
		const mockEcho = { ...MockDeletingWorkspace, id: "ws-echo", name: "echo" };
		const mockFoxtrot = { ...MockWorkspace, id: "ws-foxtrot", name: "foxtrot" };
		const workspaces = [
			mockAlpha,
			mockBravo,
			mockCharlie,
			mockDelta,
			mockEcho,
			mockFoxtrot,
		];

		const renderWorkspaces = (
			checkedWorkspaces: readonly Workspace[] = [],
			refetchedWorkspaces?: readonly Workspace[],
		) => {
			const onCheckChange = vi.fn();
			const View = () => {
				const [checked, setChecked] = useState(checkedWorkspaces);
				const [items, setItems] = useState<readonly Workspace[]>(workspaces);
				return (
					<>
						{refetchedWorkspaces && (
							<button
								type="button"
								onClick={() => setItems(refetchedWorkspaces)}
							>
								Refetch workspaces
							</button>
						)}
						<WorkspacesPageView
							{...defaultProps}
							workspaces={items}
							count={items.length}
							checkedWorkspaces={checked}
							onCheckChange={(selection) => {
								setChecked(selection);
								onCheckChange(selection);
							}}
						/>
					</>
				);
			};
			return {
				...renderWithAuth(<View />, {
					path: "/workspaces",
					route: "/workspaces",
					extraRoutes: [{ path: "/@:owner/:workspace", element: null }],
				}),
				onCheckChange,
			};
		};

		const checkboxFor = (workspace: Workspace) =>
			screen.getByRole("checkbox", {
				name: `Select workspace ${workspace.name}`,
			});

		it("maps Shift-click selection to eligible workspaces without opening their pages", async () => {
			const user = userEvent.setup();
			const openWindow = vi.spyOn(window, "open").mockReturnValue(null);
			const { onCheckChange, router } = renderWorkspaces();
			await screen.findByText(mockAlpha.name);
			await user.click(checkboxFor(mockAlpha));
			await user.keyboard("{Shift>}");
			await user.click(checkboxFor(mockFoxtrot));
			expect(onCheckChange).toHaveBeenLastCalledWith([
				mockAlpha,
				mockCharlie,
				mockDelta,
				mockFoxtrot,
			]);
			expect(router.state.location.pathname).toBe("/workspaces");
			expect(openWindow).not.toHaveBeenCalled();
		});

		it("does not navigate when a drag ends on its starting row, but allows a subsequent click", async () => {
			const user = userEvent.setup();
			const { onCheckChange, router } = renderWorkspaces();
			const link = await screen.findByRole("link", { name: mockAlpha.name });

			await user.keyboard("{Shift>}");
			await user.pointer([
				{ keys: "[MouseLeft>]", target: checkboxFor(mockAlpha) },
				{ target: checkboxFor(mockDelta) },
				{ target: link },
				{ keys: "[/MouseLeft]" },
			]);
			expect(onCheckChange).toHaveBeenLastCalledWith([mockAlpha]);
			expect(router.state.location.pathname).toBe("/workspaces");

			await user.keyboard("{/Shift}");
			await user.click(link);
			expect(router.state.location.pathname).toBe(
				`/@${mockAlpha.owner_name}/${mockAlpha.name}`,
			);
		});

		it("maps the anchored range to refreshed workspace objects after reorder", async () => {
			const user = userEvent.setup();
			const mockRefreshedAlpha = { ...mockAlpha, name: "refreshed-alpha" };
			const mockRefreshedCharlie = {
				...mockCharlie,
				name: "refreshed-charlie",
			};
			const { onCheckChange } = renderWorkspaces(
				[],
				[mockDelta, mockRefreshedAlpha, mockBravo, mockRefreshedCharlie],
			);
			await screen.findByText(mockAlpha.name);
			await user.keyboard("{Shift>}");
			await user.pointer({
				keys: "[MouseLeft>]",
				target: checkboxFor(mockAlpha),
			});

			fireEvent.click(
				screen.getByRole("button", { name: "Refetch workspaces" }),
			);
			await user.pointer([
				{ target: checkboxFor(mockRefreshedCharlie) },
				{ keys: "[/MouseLeft]" },
			]);
			expect(onCheckChange).toHaveBeenLastCalledWith([
				mockRefreshedAlpha,
				mockRefreshedCharlie,
			]);
		});
	});
});
