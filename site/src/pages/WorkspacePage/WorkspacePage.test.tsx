import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { useSearchParams } from "react-router";
import type { MockInstance } from "vitest";
import * as apiModule from "#/api/api";
import { workspaceBuildsKey } from "#/api/queries/workspaceBuilds";
import { workspaceByOwnerAndNameKey } from "#/api/queries/workspaces";
import type { Workspace } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import {
	DashboardContext,
	type DashboardProvider,
} from "#/modules/dashboard/DashboardProvider";
import type { WorkspacePermissions } from "#/modules/workspaces/permissions";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockCancelingWorkspace,
	MockDeploymentConfig,
	MockEntitlements,
	MockFailedWorkspace,
	MockOrganization,
	MockOutdatedWorkspace,
	MockPendingWorkspace,
	MockPreviewParameter,
	MockStartingWorkspace,
	MockStoppedWorkspace,
	MockTemplate,
	MockTemplateVersion2,
	MockUserMember,
	MockWorkspace,
	MockWorkspaceBuild,
	MockWorkspaceBuildDelete,
	MockWorkspaceResource,
	MockWorkspaceVolumeResource,
	mockApiError,
} from "#/testHelpers/entities";
import {
	type RenderWithAuthOptions,
	renderWithAuth,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import WorkspacePage from "./WorkspacePage";

const { API } = apiModule;

// Same workspace IDs as their base fixtures, so the page updates in place
// instead of reloading.
const mockCancelingStartedWorkspace: Workspace = {
	...MockStartingWorkspace,
	latest_build: MockCancelingWorkspace.latest_build,
};
const mockStartingStoppedWorkspace: Workspace = {
	...MockStoppedWorkspace,
	latest_build: MockStartingWorkspace.latest_build,
};
const mockEphemeralParametersResponse = {
	id: 1,
	diagnostics: [],
	parameters: [{ ...MockPreviewParameter, ephemeral: true }],
};

type RenderWorkspacePageOptions = Omit<RenderWithAuthOptions, "route" | "path">;

// Renders the workspace page and waits for it be loaded
const renderWorkspacePage = async (
	workspace: Workspace,
	options: RenderWorkspacePageOptions = {},
) => {
	vi.spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValue(workspace);
	vi.spyOn(API, "getTemplate").mockResolvedValueOnce(MockTemplate);
	vi.spyOn(API, "getDeploymentConfig").mockResolvedValueOnce(
		MockDeploymentConfig,
	);

	const result = renderWithAuth(<WorkspacePage />, {
		...options,
		route: `/@${workspace.owner_name}/${workspace.name}`,
		path: "/:username/:workspace",
	});

	await screen.findByText(workspace.name);

	return result;
};

/**
 * Requests and responses related to workspace status are unrelated, so we can't
 * test in the usual way. Instead, test that button clicks produce the correct
 * requests and that responses produce the correct UI.
 *
 * We don't need to test the UI exhaustively because Storybook does that; just
 * enough to prove that the workspaceStatus was calculated correctly.
 */
const testButton = async (
	workspace: Workspace,
	name: string | RegExp,
	actionMock: MockInstance,
) => {
	await renderWorkspacePage(workspace);
	const workspaceActions = screen.getByTestId("workspace-actions");
	const button = within(workspaceActions).getByRole("button", { name });

	const user = userEvent.setup();
	await user.click(button);
	expect(actionMock).toHaveBeenCalled();
};

describe("WorkspacePage", () => {
	it("applies a watched snapshot over a pending refetch and reports a later outage", async ({
		onTestFinished,
	}) => {
		const streams = mockBrowserStreams();
		const { queryClient } = await renderWorkspacePage(MockWorkspace);
		// Hold timers so gcTime 0 cannot collect the unobserved builds query.
		vi.useFakeTimers();
		onTestFinished(() => {
			vi.useRealTimers();
		});
		const watch = streams.find(({ url }) => url.pathname.endsWith("/watch-ws"));
		assert.isDefined(watch);
		const key = workspaceByOwnerAndNameKey(
			MockWorkspace.owner_name,
			MockWorkspace.name,
		);
		const builds = workspaceBuildsKey(MockWorkspace.id);
		const pending = createDeferred<Workspace>();
		vi.mocked(API.getWorkspaceByOwnerAndName).mockReturnValueOnce(
			pending.promise,
		);
		const refetch = queryClient.refetchQueries({ queryKey: key });
		const mockUpdatedWorkspace = {
			...MockWorkspace,
			latest_build: { ...MockWorkspace.latest_build, id: "new-build" },
		};
		await act(async () => {
			queryClient.setQueryData(builds, [MockWorkspace.latest_build]);
			watch.publishJson({ type: "data", data: mockUpdatedWorkspace });
			pending.resolve(MockWorkspace);
			await refetch;
		});
		expect(queryClient.getQueryData(key)).toEqual(mockUpdatedWorkspace);
		expect(queryClient.getQueryState(builds)?.isInvalidated).toBe(true);

		const error = vi.spyOn(toast, "error");
		await act(async () => {
			watch.publishClose(new CloseEvent("close", { code: 1006 }));
			await vi.advanceTimersByTimeAsync(30_000);
		});
		expect(error).toHaveBeenCalledWith(
			"Live workspace updates are unavailable.",
			expect.anything(),
		);
	});

	it("looks the name up again when the watched workspace was renamed", async () => {
		const streams = mockBrowserStreams();
		const { queryClient } = await renderWorkspacePage(MockWorkspace);
		const watch = streams.find(({ url }) => url.pathname.endsWith("/watch-ws"));
		assert.isDefined(watch);
		const key = workspaceByOwnerAndNameKey(
			MockWorkspace.owner_name,
			MockWorkspace.name,
		);
		const replacement = { ...MockWorkspace, id: "replacement" };
		vi.mocked(API.getWorkspaceByOwnerAndName).mockResolvedValue(replacement);
		act(() =>
			watch.publishJson({
				type: "data",
				data: { ...MockWorkspace, name: `${MockWorkspace.name}-old` },
			}),
		);
		await waitFor(() =>
			expect(queryClient.getQueryData(key)).toEqual(replacement),
		);
	});

	it("requests a delete job when the user presses Delete and confirms", async () => {
		const user = userEvent.setup({ delay: 0 });
		const deleteWorkspaceMock = vi
			.spyOn(API, "deleteWorkspace")
			.mockResolvedValueOnce(MockWorkspaceBuild);
		await renderWorkspacePage(MockWorkspace);

		// open the workspace action popover so we have access to all available ctas
		const trigger = screen.getByTestId("workspace-options-button");
		await user.click(trigger);

		// Click on delete
		const button = await screen.findByTestId("delete-button");
		await user.click(button);

		// Get dialog and confirm
		const dialog = await screen.findByTestId("dialog");
		const labelText = "Workspace name";
		const textField = within(dialog).getByLabelText(labelText);
		await user.type(textField, MockWorkspace.name);
		const confirmButton = within(dialog).getByRole("button", {
			name: "Delete",
			hidden: false,
		});
		await user.click(confirmButton);
		expect(deleteWorkspaceMock).toBeCalled();
	});

	it("requires the owner-prefixed name to delete another user's workspace", async () => {
		const user = userEvent.setup({ delay: 0 });
		const deleteWorkspaceMock = vi
			.spyOn(API, "deleteWorkspace")
			.mockResolvedValueOnce(MockWorkspaceBuild);
		const mockOtherUsersWorkspace: Workspace = {
			...MockWorkspace,
			owner_id: MockUserMember.id,
			owner_name: MockUserMember.username,
		};
		await renderWorkspacePage(mockOtherUsersWorkspace);

		await user.click(screen.getByRole("button", { name: "Workspace actions" }));
		await user.click(await screen.findByRole("menuitem", { name: /^Delete/ }));

		const dialog = await screen.findByRole("dialog", {
			name: "Delete workspace",
		});
		const textField = within(dialog).getByLabelText("Workspace name");
		await user.type(textField, `${mockOtherUsersWorkspace.name}{Enter}`);
		expect(deleteWorkspaceMock).not.toHaveBeenCalled();

		await user.clear(textField);
		await user.type(
			textField,
			`${MockUserMember.username}/${mockOtherUsersWorkspace.name}{Enter}`,
		);
		await waitFor(() => expect(deleteWorkspaceMock).toHaveBeenCalled());
	});

	it("orphans the workspace on delete if option is selected", async () => {
		const user = userEvent.setup({ delay: 0 });

		// set permissions
		server.use(
			http.post("/api/v2/authcheck", async () => {
				const permissions: WorkspacePermissions = {
					readWorkspace: true,
					shareWorkspace: true,
					updateWorkspace: true,
					updateWorkspaceVersion: true,
					deleteFailedWorkspace: true,
				};
				return HttpResponse.json(permissions);
			}),
		);

		const deleteWorkspaceMock = vi
			.spyOn(API, "deleteWorkspace")
			.mockResolvedValueOnce(MockWorkspaceBuildDelete);
		await renderWorkspacePage(MockFailedWorkspace);

		// open the workspace action popover so we have access to all available ctas
		const trigger = screen.getByTestId("workspace-options-button");
		await user.click(trigger);

		// Click on delete
		const button = await screen.findByTestId("delete-button");
		await user.click(button);

		// Get dialog and enter confirmation text
		const dialog = await screen.findByTestId("dialog");
		const labelText = "Workspace name";
		const textField = within(dialog).getByLabelText(labelText);
		await user.type(textField, MockFailedWorkspace.name);

		// check orphan option
		const orphanCheckbox = screen.getByTestId("orphan-checkbox");

		await user.click(orphanCheckbox);

		// confirm
		const confirmButton = within(dialog).getByRole("button", {
			name: "Delete",
			hidden: false,
		});
		await user.click(confirmButton);
		// arguments are workspace.name, log level (undefined), and orphan
		expect(deleteWorkspaceMock).toBeCalledWith<
			[string, apiModule.DeleteWorkspaceOptions]
		>(MockFailedWorkspace.id, {
			log_level: undefined,
			orphan: true,
		});
	});

	it("requests a start job when the user presses Start", async () => {
		server.use(
			http.get("/api/v2/users/:userId/workspace/:workspaceName", () => {
				return HttpResponse.json(MockStoppedWorkspace);
			}),
		);

		const startWorkspaceMock = vi
			.spyOn(API, "startWorkspace")
			.mockImplementation(() => Promise.resolve(MockWorkspaceBuild));

		await testButton(MockStoppedWorkspace, "Start", startWorkspaceMock);
	});

	it("requests a stop job when the user presses Stop", async () => {
		const stopWorkspaceMock = vi
			.spyOn(API, "stopWorkspace")
			.mockResolvedValueOnce(MockWorkspaceBuild);

		await testButton(MockWorkspace, "Stop", stopWorkspaceMock);
	});

	it("requests a stop when the user presses Restart", async () => {
		const stopWorkspaceMock = vi
			.spyOn(API, "stopWorkspace")
			.mockResolvedValueOnce(MockWorkspaceBuild);

		// Render
		await renderWorkspacePage(MockWorkspace);

		// Actions
		const user = userEvent.setup();
		await user.click(screen.getByTestId("workspace-restart-button"));
		const confirmButton = await screen.findByTestId("confirm-button");
		await user.click(confirmButton);

		// Assertions
		await waitFor(() => {
			expect(stopWorkspaceMock).toBeCalled();
		});
	});

	it("moves focus to the workspace actions menu once Restart is confirmed", async () => {
		vi.spyOn(API, "stopWorkspace").mockReturnValueOnce(new Promise(() => {}));
		await renderWorkspacePage(MockWorkspace);

		const user = userEvent.setup();
		await user.click(screen.getByRole("button", { name: "Restart…" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Restart" }));

		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "Workspace actions" }),
			).toHaveFocus(),
		);
	});

	it("moves focus to the workspace actions menu once Cancel is confirmed", async () => {
		vi.spyOn(API, "cancelWorkspaceBuild").mockResolvedValue({ message: "ok" });
		const { queryClient } = await renderWorkspacePage(MockStartingWorkspace);

		const user = userEvent.setup();
		await user.click(screen.getByRole("button", { name: "Cancel" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Confirm" }));
		act(() => {
			queryClient.setQueryData(
				workspaceByOwnerAndNameKey(
					MockStartingWorkspace.owner_name,
					MockStartingWorkspace.name,
				),
				mockCancelingStartedWorkspace,
			);
		});

		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "Workspace actions" }),
			).toHaveFocus(),
		);
	});

	it("moves focus to the workspace actions menu once a start with ephemeral parameters is confirmed", async () => {
		vi.spyOn(API, "getTemplateVersionDynamicParameters").mockResolvedValueOnce(
			mockEphemeralParametersResponse,
		);
		vi.spyOn(API, "startWorkspace").mockResolvedValue(MockWorkspaceBuild);
		const { queryClient } = await renderWorkspacePage(MockStoppedWorkspace);

		const user = userEvent.setup();
		await user.click(screen.getByRole("button", { name: "Start" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Continue" }));
		act(() => {
			queryClient.setQueryData(
				workspaceByOwnerAndNameKey(
					MockStoppedWorkspace.owner_name,
					MockStoppedWorkspace.name,
				),
				mockStartingStoppedWorkspace,
			);
		});

		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "Workspace actions" }),
			).toHaveFocus(),
		);
	});

	it("requests cancellation when the user presses Cancel", async () => {
		server.use(
			http.get("/api/v2/users/:userId/workspace/:workspaceName", () => {
				return HttpResponse.json(MockStartingWorkspace);
			}),
		);

		const user = userEvent.setup({ delay: 0 });
		const cancelWorkspaceMock = vi
			.spyOn(API, "cancelWorkspaceBuild")
			.mockImplementation(() => Promise.resolve({ message: "job canceled" }));
		await renderWorkspacePage(MockStartingWorkspace);

		// Click on Cancel
		const cancelButton = await screen.findByRole("button", { name: "Cancel" });
		await user.click(cancelButton);

		// Get dialog and confirm
		const dialog = await screen.findByTestId("dialog");
		const confirmButton = within(dialog).getByRole("button", {
			name: "Confirm",
			hidden: false,
		});
		await user.click(confirmButton);

		expect(cancelWorkspaceMock).toHaveBeenCalledWith(
			MockStartingWorkspace.latest_build.id,
			undefined,
		);
	});

	it("returns focus to Cancel when its dialog is dismissed", async () => {
		server.use(
			http.get("/api/v2/users/:userId/workspace/:workspaceName", () => {
				return HttpResponse.json(MockStartingWorkspace);
			}),
		);

		const user = userEvent.setup({ delay: 0 });
		await renderWorkspacePage(MockStartingWorkspace);

		const cancelButton = await screen.findByRole("button", { name: "Cancel" });
		await user.click(cancelButton);
		await screen.findByTestId("dialog");
		await user.keyboard("{Escape}");

		await waitFor(() => expect(cancelButton).toHaveFocus());
	});

	it("requests cancellation when the user presses Cancel and the workspace is pending", async () => {
		server.use(
			http.get("/api/v2/users/:userId/workspace/:workspaceName", () => {
				return HttpResponse.json(MockPendingWorkspace);
			}),
		);

		const user = userEvent.setup({ delay: 0 });
		const cancelWorkspaceMock = vi
			.spyOn(API, "cancelWorkspaceBuild")
			.mockImplementation(() => Promise.resolve({ message: "job canceled" }));
		await renderWorkspacePage(MockPendingWorkspace);

		// Click on Cancel
		const cancelButton = await screen.findByRole("button", { name: "Cancel" });
		await user.click(cancelButton);

		// Get dialog and confirm
		const dialog = await screen.findByTestId("dialog");
		const confirmButton = within(dialog).getByRole("button", {
			name: "Confirm",
			hidden: false,
		});
		await user.click(confirmButton);

		expect(cancelWorkspaceMock).toHaveBeenCalledWith(
			MockPendingWorkspace.latest_build.id,
			{ expect_status: "pending" },
		);
	});

	it("requests an update when the user presses Update", async () => {
		// Mocks
		vi.spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValueOnce(
			MockOutdatedWorkspace,
		);

		const updateWorkspaceMock = vi
			.spyOn(API, "updateWorkspace")
			.mockResolvedValueOnce(MockWorkspaceBuild);

		// Render
		await renderWorkspacePage(MockWorkspace);

		// Actions
		const user = userEvent.setup();
		await user.click(screen.getByTestId("workspace-update-button"));
		const confirmButton = await screen.findByTestId("confirm-button");
		await user.click(confirmButton);

		// Assertions
		await waitFor(() => {
			expect(updateWorkspaceMock).toBeCalled();
		});
	});

	it("moves focus to the workspace actions menu once Update is confirmed", async () => {
		vi.spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValueOnce(
			MockOutdatedWorkspace,
		);
		vi.spyOn(API, "updateWorkspace").mockReturnValueOnce(new Promise(() => {}));
		await renderWorkspacePage(MockWorkspace);

		const user = userEvent.setup();
		await user.click(screen.getByRole("button", { name: /^Update and/ }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Update" }));

		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "Workspace actions" }),
			).toHaveFocus(),
		);
	});

	describe("Retrying failed workspaces", () => {
		const retryButtonRe = /^Retry$/i;
		const retryDebugButtonRe = /^Debug$/i;

		describe("Retries a failed 'Start' transition", () => {
			const mockRetry = vi
				.spyOn(API, "retryWorkspace")
				.mockResolvedValue(MockWorkspaceBuild);
			const failedStart: Workspace = {
				...MockFailedWorkspace,
				latest_build: {
					...MockFailedWorkspace.latest_build,
					transition: "start",
				},
			};

			test("Retry with no debug", async () => {
				await testButton(failedStart, retryButtonRe, mockRetry);

				expect(mockRetry).toBeCalledWith(
					failedStart,
					failedStart.latest_build.template_version_id,
					undefined,
					undefined,
				);
			});

			test("Retry with debug logs", async () => {
				await testButton(failedStart, retryDebugButtonRe, mockRetry);

				expect(mockRetry).toBeCalledWith(
					failedStart,
					failedStart.latest_build.template_version_id,
					"debug",
					undefined,
				);
			});
		});

		describe("Retries a failed 'Stop' transition", () => {
			const mockStop = vi.spyOn(API, "stopWorkspace");
			const failedStop: Workspace = {
				...MockFailedWorkspace,
				latest_build: {
					...MockFailedWorkspace.latest_build,
					transition: "stop",
				},
			};

			test("Retry with no debug", async () => {
				await testButton(failedStop, retryButtonRe, mockStop);
				expect(mockStop).toBeCalledWith(failedStop.id, undefined);
			});

			test("Retry with debug logs", async () => {
				await testButton(failedStop, retryDebugButtonRe, mockStop);
				expect(mockStop).toBeCalledWith(failedStop.id, "debug");
			});
		});

		describe("Retries a failed 'Delete' transition", () => {
			const mockDelete = vi.spyOn(API, "deleteWorkspace");
			const failedDelete: Workspace = {
				...MockFailedWorkspace,
				latest_build: {
					...MockFailedWorkspace.latest_build,
					transition: "delete",
				},
			};

			test("Retry with no debug", async () => {
				await testButton(failedDelete, retryButtonRe, mockDelete);
				expect(mockDelete).toBeCalledWith(failedDelete.id, {
					logLevel: undefined,
				});
			});

			test("Retry with debug logs", async () => {
				await testButton(failedDelete, retryDebugButtonRe, mockDelete);
				expect(mockDelete).toBeCalledWith<
					[string, apiModule.DeleteWorkspaceOptions]
				>(failedDelete.id, {
					log_level: "debug",
				});
			});
		});

		it("sends users who must use the active version to its parameters when a retry fails", async () => {
			const workspace: Workspace = {
				...MockFailedWorkspace,
				outdated: true,
				template_require_active_version: true,
				template_active_version_id: MockTemplateVersion2.id,
			};
			server.use(
				http.post("/api/v2/authcheck", () => {
					const permissions: WorkspacePermissions = {
						readWorkspace: true,
						shareWorkspace: true,
						updateWorkspace: true,
						updateWorkspaceVersion: false,
						deleteFailedWorkspace: false,
					};
					return HttpResponse.json(permissions);
				}),
			);
			vi.spyOn(API, "retryWorkspace").mockRejectedValueOnce({
				...mockApiError({ message: "cannot use non-active version" }),
				code: "ERR_BAD_REQUEST",
			});

			const ParametersPage: React.FC = () => {
				const [searchParams] = useSearchParams();
				return (
					<div>Parameters for {searchParams.get("templateVersionId")}</div>
				);
			};
			await renderWorkspacePage(workspace, {
				extraRoutes: [
					{
						path: "/:username/:workspace/settings/parameters",
						element: <ParametersPage />,
					},
				],
			});

			const user = userEvent.setup();
			const workspaceActions = screen.getByTestId("workspace-actions");
			await user.click(
				within(workspaceActions).getByRole("button", { name: retryButtonRe }),
			);
			await user.click(
				await screen.findByRole("button", {
					name: "Review workspace settings",
				}),
			);

			expect(
				await screen.findByText(`Parameters for ${MockTemplateVersion2.id}`),
			).toBeInTheDocument();
		});
	});

	describe("Current state", () => {
		// Opening a sidebar re-renders the whole page, and each role query
		// scans it, which can pass the 1s default on a loaded CI runner.
		const pageRender = { timeout: 5_000 };

		it("conveys which sidebar panel is open", async () => {
			const user = userEvent.setup();
			await renderWorkspacePage(MockWorkspace);

			await user.click(
				screen.getByRole("button", { name: "Resources", pressed: false }),
			);
			await screen.findByRole(
				"button",
				{ name: "Resources", pressed: true },
				pageRender,
			);
			screen.getByRole("button", { name: "History", pressed: false });

			await user.click(screen.getByRole("button", { name: "History" }));
			await screen.findByRole(
				"button",
				{ name: "History", pressed: true },
				pageRender,
			);
			screen.getByRole("button", { name: "Resources", pressed: false });
		});

		it("lets keyboard users reach and operate the sidebar rail", async () => {
			const user = userEvent.setup();
			await renderWorkspacePage(MockWorkspace);

			const resourcesButton = screen.getByRole("button", { name: "Resources" });
			const historyButton = screen.getByRole("button", { name: "History" });
			const skipLink = screen.getByRole("link", {
				name: "Skip to workspace sidebar",
			});
			skipLink.focus();
			await user.keyboard("{Enter}");
			expect(resourcesButton).toHaveFocus();

			// The rail is a single tab stop, so Tab skips the other button.
			await user.tab();
			expect(resourcesButton).not.toHaveFocus();
			expect(historyButton).not.toHaveFocus();

			skipLink.focus();
			await user.keyboard("{Enter}");
			await user.keyboard("{ArrowDown}");
			expect(historyButton).toHaveFocus();
			await user.keyboard("{Enter}");
			await screen.findByRole(
				"button",
				{ name: "History", pressed: true },
				pageRender,
			);
		});

		it("marks only the selected resource as current", async () => {
			const user = userEvent.setup();
			// Unit tests load no Tailwind CSS, so the stacked name and type spans
			// stay inline and join without the space a browser shows.
			const agentResourceName = new RegExp(`^${MockWorkspaceResource.name}`);
			const volumeResourceName = new RegExp(
				`^${MockWorkspaceVolumeResource.name}`,
			);
			await renderWorkspacePage({
				...MockWorkspace,
				latest_build: {
					...MockWorkspace.latest_build,
					resources: [MockWorkspaceResource, MockWorkspaceVolumeResource],
				},
			});
			await user.click(screen.getByRole("button", { name: "Resources" }));
			await screen.findByRole(
				"button",
				{ name: "Resources", pressed: true },
				pageRender,
			);

			await user.click(screen.getByRole("button", { name: agentResourceName }));
			await screen.findByRole(
				"button",
				{ name: agentResourceName, current: true },
				pageRender,
			);
			await user.click(
				screen.getByRole("button", {
					name: volumeResourceName,
					current: false,
				}),
			);
			await screen.findByRole(
				"button",
				{ name: volumeResourceName, current: true },
				pageRender,
			);
			screen.getByRole("button", { name: agentResourceName, current: false });
		});
	});

	describe("Navigation to other pages", () => {
		it("Shows a quota link when quota budget is greater than 0. Link navigates user to /workspaces route with the URL params populated with the corresponding organization", async () => {
			vi.spyOn(API, "getWorkspaceQuota").mockResolvedValueOnce({
				budget: 25,
				credits_consumed: 2,
			});

			const MockDashboardProvider: typeof DashboardProvider = ({
				children,
			}) => (
				<DashboardContext.Provider
					value={{
						appearance: MockAppearanceConfig,
						entitlements: MockEntitlements,
						experiments: [],
						buildInfo: {
							...MockBuildInfo,
							version: "v0.0.0-test",
						},
						organizations: [MockOrganization],
						showOrganizations: true,
						canViewOrganizationSettings: true,
					}}
				>
					{children}
				</DashboardContext.Provider>
			);

			const MockWorkspacesPage: React.FC = () => {
				return <h1>Workspaces</h1>;
			};

			const workspace: Workspace = {
				...MockWorkspace,
				organization_name: MockOrganization.name,
			};

			const { router } = await renderWorkspacePage(workspace, {
				mockAuthProviders: {
					DashboardProvider: MockDashboardProvider,
				},
				extraRoutes: [
					{
						path: "/workspaces",
						element: <MockWorkspacesPage />,
					},
				],
			});

			const quotaLink = await screen.findByRole<HTMLAnchorElement>("link", {
				name: /\d+ credits of \d+/i,
			});

			const orgName = encodeURIComponent(MockOrganization.name);
			expect(
				quotaLink.href.endsWith(`/workspaces?filter=organization:${orgName}`),
			).toBe(true);

			const user = userEvent.setup();
			await user.click(quotaLink);

			await waitFor(() => screen.findByText("Workspaces"));
			expect(router.state.location.pathname).toBe("/workspaces");
			expect(router.state.location.search).toBe(
				`?filter=organization:${orgName}`,
			);
		});
	});
});
