import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { act } from "react";
import { API } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockOutdatedStoppedWorkspaceRequireActiveVersion,
	MockPreviewParameter1,
	MockPreviewParameter2,
	MockPreviewParameter4,
	MockPreviewParameter7,
	MockStoppedWorkspace,
	MockTemplateVersion2,
	MockWorkspace,
	MockWorkspaceBuild,
	MockWorkspaceBuildParameter1,
	MockWorkspaceBuildParameter4,
	MockWorkspaceBuildParameter7,
} from "#/testHelpers/entities";
import {
	checkParameters,
	editParameters,
	isBuildParameter,
} from "#/testHelpers/parameters";
import {
	renderWithWorkspaceSettingsLayout,
	waitForLoaderToBeRemoved,
} from "#/testHelpers/renderHelpers";
import {
	type MockWebSocketServer,
	mockDynamicParameterWebSocket,
} from "#/testHelpers/websockets";
import WorkspaceParametersPage from "./WorkspaceParametersPage";

async function connectWithInitialParameters(
	mockPublisher: MockWebSocketServer,
	parameters: readonly TypesGen.PreviewParameter[],
): Promise<void> {
	await waitFor(() => {
		expect(API.templateVersionDynamicParameters).toHaveBeenCalled();
	});
	await act(async () => {
		mockPublisher.publishOpen(new Event("open"));
		// The initial message always has the default values.
		mockPublisher.publishMessage(
			new MessageEvent("message", {
				data: JSON.stringify({ id: -1, parameters, diagnostics: [] }),
			}),
		);
	});
}

describe("WorkspaceParametersPage", () => {
	const renderWorkspaceParametersPage = (
		route = `/@${MockWorkspace.owner_name}/${MockWorkspace.name}/settings`,
	) => {
		return renderWithWorkspaceSettingsLayout(<WorkspaceParametersPage />, {
			route,
			path: "/:username/:workspace/settings",
			extraRoutes: [
				{
					// Need this because after submit the user is redirected.
					path: "/:username/:workspace",
					element: <div>Workspace Page</div>,
				},
			],
		});
	};

	beforeEach(() => {
		vi.clearAllMocks();
		vi.spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValueOnce(
			MockWorkspace,
		);
		vi.spyOn(API, "postWorkspaceBuild").mockRejectedValueOnce(
			new Error("not implemented"),
		);
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	it("waits for and sends initial build parameters", async () => {
		const { promise, resolve } =
			createDeferred<TypesGen.WorkspaceBuildParameter[]>();
		vi.spyOn(API, "getWorkspaceBuildParameters").mockReturnValueOnce(promise);

		const [_, mockPublisher] = mockDynamicParameterWebSocket();

		renderWorkspaceParametersPage();

		await connectWithInitialParameters(mockPublisher, [
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		]);

		expect(API.getWorkspaceBuildParameters).toHaveBeenCalled();
		expect(mockPublisher.clientSentData).toHaveLength(0);

		const buildParameters = [
			MockWorkspaceBuildParameter1,
			MockWorkspaceBuildParameter4,
			MockWorkspaceBuildParameter7,
		];
		await act(async () => {
			resolve(buildParameters);
		});

		// The client's init message should include all the build values.
		await waitFor(() => {
			expect(mockPublisher.clientSentData).toHaveLength(1);
			expect(JSON.parse(mockPublisher.clientSentData[0] as string)).toEqual(
				expect.objectContaining({
					id: 0,
					inputs: Object.fromEntries(
						buildParameters.map((p) => [p.name, p.value]),
					),
				}),
			);
		});

		// Should still be waiting for the response.
		expect(screen.queryByTestId("loader")).toBeInTheDocument();

		// Respond to the init message with up-to-date values.
		mockPublisher.publishMessage(
			new MessageEvent("message", {
				data: JSON.stringify({
					id: 0,
					parameters: [
						{
							...MockPreviewParameter1,
							value: { valid: true, value: MockWorkspaceBuildParameter1.value },
						},
						{
							...MockPreviewParameter4,
							value: { valid: true, value: MockWorkspaceBuildParameter4.value },
						},
						{
							...MockPreviewParameter7,
							value: { valid: true, value: MockWorkspaceBuildParameter7.value },
						},
					],
					diagnostics: [],
				}),
			}),
		);

		// Finally the page is rendered with the build values.
		await waitForLoaderToBeRemoved();
		await checkParameters(
			MockWorkspaceBuildParameter1,
			MockWorkspaceBuildParameter4,
			MockWorkspaceBuildParameter7,
		);

		// The submit button should be enabled.
		const form = screen.getByTestId("form");
		const submitButton = within(form).getByRole("button", {
			name: /update and restart/i,
		});
		await waitFor(() => expect(submitButton).toBeEnabled());
	});

	it("skips zero-length initial parameters", async () => {
		const { promise, resolve } =
			createDeferred<TypesGen.WorkspaceBuildParameter[]>();
		vi.spyOn(API, "getWorkspaceBuildParameters").mockReturnValueOnce(promise);

		const [_, mockPublisher] = mockDynamicParameterWebSocket();

		renderWorkspaceParametersPage();

		await connectWithInitialParameters(mockPublisher, [
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		]);

		expect(API.getWorkspaceBuildParameters).toHaveBeenCalled();
		expect(mockPublisher.clientSentData).toHaveLength(0);

		await act(async () => {
			resolve([]);
		});

		// Since there are no build values, the page is rendered with defaults and
		// the client does not need to send anything.
		await waitForLoaderToBeRemoved();
		await checkParameters(
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		);
		expect(mockPublisher.clientSentData).toHaveLength(0);

		// The submit button should be enabled.
		const form = screen.getByTestId("form");
		const submitButton = within(form).getByRole("button", {
			name: /update and restart/i,
		});
		await waitFor(() => expect(submitButton).toBeEnabled());
	});

	it("does not clobber build parameters", async () => {
		const buildParameters = [
			MockWorkspaceBuildParameter1,
			MockWorkspaceBuildParameter4,
			MockWorkspaceBuildParameter7,
		];

		vi.spyOn(API, "getWorkspaceBuildParameters").mockResolvedValueOnce(
			buildParameters,
		);

		const [, mockPublisher] = mockDynamicParameterWebSocket();

		renderWorkspaceParametersPage();

		await connectWithInitialParameters(mockPublisher, [
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		]);

		// Wait for the client's init message then respond with different values.
		await waitFor(() => {
			expect(mockPublisher.clientSentData).toHaveLength(1);
			expect(JSON.parse(mockPublisher.clientSentData[0] as string)).toEqual(
				expect.objectContaining({
					id: 0,
					inputs: Object.fromEntries(
						buildParameters.map((p) => [p.name, p.value]),
					),
				}),
			);
		});

		mockPublisher.publishMessage(
			new MessageEvent("message", {
				data: JSON.stringify({
					id: 0,
					parameters: [
						MockPreviewParameter1,
						MockPreviewParameter2, // new field
						MockPreviewParameter4,
						MockPreviewParameter7,
					],
					diagnostics: [],
				}),
			}),
		);

		// Page should render with the build values, but the new field that was not
		// part of the previous build should also show up.
		await waitForLoaderToBeRemoved();
		await checkParameters(
			MockWorkspaceBuildParameter1,
			MockWorkspaceBuildParameter4,
			MockWorkspaceBuildParameter7,
			MockPreviewParameter2,
		);

		// However the submit button should be disabled because the state
		// mismatches.
		const form = screen.getByTestId("form");
		const submitButton = within(form).getByRole("button", {
			name: /update and restart/i,
		});
		await waitFor(() => expect(submitButton).toBeDisabled());
	});

	it("allows updating to a required active version without permission to change versions", async () => {
		const workspace = MockOutdatedStoppedWorkspaceRequireActiveVersion;
		vi.mocked(API.getWorkspaceByOwnerAndName)
			.mockReset()
			.mockResolvedValue(workspace);
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			readWorkspace: true,
			shareWorkspace: true,
			updateWorkspace: true,
			updateWorkspaceVersion: false,
			deleteFailedWorkspace: false,
		});
		vi.spyOn(API, "getWorkspaceBuildParameters").mockResolvedValueOnce([]);

		const [, mockPublisher] = mockDynamicParameterWebSocket();

		renderWorkspaceParametersPage(
			`/@${workspace.owner_name}/${workspace.name}/settings?templateVersionId=${workspace.template_active_version_id}`,
		);

		await connectWithInitialParameters(mockPublisher, [
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		]);
		await waitForLoaderToBeRemoved();

		const form = screen.getByTestId("form");
		const submitButton = within(form).getByRole("button", {
			name: /update and start/i,
		});
		await waitFor(() => expect(submitButton).toBeEnabled());

		await userEvent.click(submitButton);
		await waitFor(() =>
			expect(API.postWorkspaceBuild).toHaveBeenCalledWith(
				workspace.id,
				expect.objectContaining({
					template_version_id: workspace.template_active_version_id,
				}),
			),
		);
	});

	it("uses the required active version when opened without one", async () => {
		const workspace: TypesGen.Workspace = {
			...MockOutdatedStoppedWorkspaceRequireActiveVersion,
			template_active_version_id: MockTemplateVersion2.id,
		};
		vi.mocked(API.getWorkspaceByOwnerAndName)
			.mockReset()
			.mockResolvedValue(workspace);
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			readWorkspace: true,
			shareWorkspace: true,
			updateWorkspace: true,
			updateWorkspaceVersion: false,
			deleteFailedWorkspace: false,
		});
		vi.spyOn(API, "getWorkspaceBuildParameters").mockResolvedValueOnce([]);

		const [, mockPublisher] = mockDynamicParameterWebSocket();

		renderWorkspaceParametersPage(
			`/@${workspace.owner_name}/${workspace.name}/settings`,
		);

		await connectWithInitialParameters(mockPublisher, [
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		]);
		expect(API.templateVersionDynamicParameters).toHaveBeenCalledTimes(1);
		expect(API.templateVersionDynamicParameters).toHaveBeenCalledWith(
			workspace.template_active_version_id,
			workspace.owner_id,
			expect.anything(),
		);
		await waitForLoaderToBeRemoved();

		const form = screen.getByTestId("form");
		const submitButton = within(form).getByRole("button", {
			name: /update and start/i,
		});
		await waitFor(() => expect(submitButton).toBeEnabled());

		await userEvent.click(submitButton);
		await waitFor(() =>
			expect(API.postWorkspaceBuild).toHaveBeenCalledWith(
				workspace.id,
				expect.objectContaining({
					template_version_id: workspace.template_active_version_id,
				}),
			),
		);
	});

	it("does not clobber edited parameters", async () => {
		vi.spyOn(API, "getWorkspaceBuildParameters").mockResolvedValueOnce([]);

		const [, mockPublisher] = mockDynamicParameterWebSocket();

		renderWorkspaceParametersPage();

		await connectWithInitialParameters(mockPublisher, [
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		]);

		// Page should render with the default values.
		await waitForLoaderToBeRemoved();
		await checkParameters(
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		);

		// Make the debounce fire after each macrotask, to avoid the waitFor() calls
		// timing out.  As the edits come in and are (sometimes slowly) processed on
		// top of the 500ms debounce, this can trip waitFor()'s 1000ms timeout.
		vi.useFakeTimers();
		vi.setTimerTickMode("nextTimerAsync");

		// Blank out one field and fill out another.
		const editedParameters = [
			// Put the blank one first to ensure we are preserving blank values and
			// not just including it the first time due to the change handler.
			{
				name: MockPreviewParameter1.name,
				value: "",
			},
			{
				name: MockPreviewParameter7.name,
				value: "not-blank",
			},
		];
		editParameters(...editedParameters);

		// The client should now send all parameters.
		await waitFor(() => {
			expect(mockPublisher.clientSentData).toHaveLength(1);
			expect(JSON.parse(mockPublisher.clientSentData[0] as string)).toEqual(
				expect.objectContaining({
					id: 0,
					inputs: Object.fromEntries(
						[...editedParameters, MockPreviewParameter4].map((p) => [
							p.name,
							isBuildParameter(p) ? p.value : p.value.value,
						]),
					),
				}),
			);
		});

		// Respond with different values.
		mockPublisher.publishMessage(
			new MessageEvent("message", {
				data: JSON.stringify({
					id: 0,
					parameters: [
						MockPreviewParameter1,
						MockPreviewParameter2, // new field
						MockPreviewParameter4,
						MockPreviewParameter7,
					],
					diagnostics: [],
				}),
			}),
		);

		// The form should keep the user's values but include the new field.
		await checkParameters(
			...editedParameters,
			MockPreviewParameter4,
			MockPreviewParameter2,
		);

		// However the submit button should be disabled because the state
		// mismatches.
		const form = screen.getByTestId("form");
		const submitButton = within(form).getByRole("button", {
			name: /update and restart/i,
		});
		await waitFor(() => expect(submitButton).toBeDisabled());
	});

	it("asks for confirmation and stops then starts a running workspace on submit", async () => {
		const user = userEvent.setup();
		const stopWorkspaceSpy = vi
			.spyOn(API, "stopWorkspace")
			.mockResolvedValue(MockWorkspaceBuild);
		const waitForBuildSpy = vi
			.spyOn(API, "waitForBuild")
			.mockResolvedValue({ ...MockWorkspaceBuild.job, status: "succeeded" });
		const postWorkspaceBuildSpy = vi
			.spyOn(API, "postWorkspaceBuild")
			.mockReset()
			.mockResolvedValue(MockWorkspaceBuild);
		vi.spyOn(API, "getWorkspaceBuildParameters").mockResolvedValueOnce([]);

		const [, mockPublisher] = mockDynamicParameterWebSocket();

		renderWorkspaceParametersPage();

		await connectWithInitialParameters(mockPublisher, [
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		]);
		await waitForLoaderToBeRemoved();

		const submitButton = screen.getByRole("button", {
			name: "Update and restart",
		});
		await waitFor(() => expect(submitButton).toBeEnabled());
		await user.click(submitButton);

		const dialog = await screen.findByRole("dialog", {
			name: "Restart your workspace?",
		});
		expect(stopWorkspaceSpy).not.toHaveBeenCalled();

		await user.click(within(dialog).getByRole("button", { name: "Restart" }));

		await waitFor(() => {
			expect(stopWorkspaceSpy).toHaveBeenCalledWith(MockWorkspace.id);
			expect(waitForBuildSpy).toHaveBeenCalledWith(MockWorkspaceBuild);
			expect(postWorkspaceBuildSpy).toHaveBeenCalledWith(
				MockWorkspace.id,
				expect.objectContaining({
					transition: "start",
					template_version_id: MockWorkspace.latest_build.template_version_id,
					reason: "dashboard",
				}),
			);
		});
	});

	it("starts a stopped workspace directly without confirmation or stopping", async () => {
		const user = userEvent.setup();
		const stopWorkspaceSpy = vi
			.spyOn(API, "stopWorkspace")
			.mockResolvedValue(MockWorkspaceBuild);
		const postWorkspaceBuildSpy = vi
			.spyOn(API, "postWorkspaceBuild")
			.mockReset()
			.mockResolvedValue(MockWorkspaceBuild);
		vi.mocked(API.getWorkspaceByOwnerAndName)
			.mockReset()
			.mockResolvedValue(MockStoppedWorkspace);
		vi.spyOn(API, "getWorkspaceBuildParameters").mockResolvedValueOnce([]);

		const [, mockPublisher] = mockDynamicParameterWebSocket();

		renderWorkspaceParametersPage(
			`/@${MockStoppedWorkspace.owner_name}/${MockStoppedWorkspace.name}/settings`,
		);

		await connectWithInitialParameters(mockPublisher, [
			MockPreviewParameter1,
			MockPreviewParameter4,
			MockPreviewParameter7,
		]);
		await waitForLoaderToBeRemoved();

		const submitButton = screen.getByRole("button", {
			name: "Update and start",
		});
		await waitFor(() => expect(submitButton).toBeEnabled());
		await user.click(submitButton);

		await waitFor(() =>
			expect(postWorkspaceBuildSpy).toHaveBeenCalledWith(
				MockStoppedWorkspace.id,
				expect.objectContaining({
					transition: "start",
					template_version_id:
						MockStoppedWorkspace.latest_build.template_version_id,
					reason: "dashboard",
				}),
			),
		);
		expect(stopWorkspaceSpy).not.toHaveBeenCalled();
		expect(screen.queryByRole("dialog")).toBeNull();
	});
});
