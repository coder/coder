import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { assert } from "vitest";
import { API } from "#/api/api";
import {
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceBuild,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import WorkspaceBuildPage from "./WorkspaceBuildPage";
import { LOGS_TAB_KEY } from "./WorkspaceBuildPageView";

describe("WorkspaceBuildPage", () => {
	test("gets the right workspace build", async () => {
		const getWorkspaceBuildSpy = vi
			.spyOn(API, "getWorkspaceBuildByNumber")
			.mockResolvedValue(MockWorkspaceBuild);
		renderWithAuth(<WorkspaceBuildPage />, {
			route: `/@${MockWorkspace.owner_name}/${MockWorkspace.name}/builds/${MockWorkspace.latest_build.build_number}`,
			path: "/:username/:workspace/builds/:buildNumber",
		});
		await waitFor(() =>
			expect(getWorkspaceBuildSpy).toBeCalledWith(
				MockWorkspace.owner_name,
				MockWorkspace.name,
				MockWorkspaceBuild.build_number,
			),
		);
	});

	test("follows the selected agent only while its log tab is active", async () => {
		const servers = mockBrowserStreams();
		const user = userEvent.setup();

		renderWithAuth(<WorkspaceBuildPage />, {
			route: `/@${MockWorkspace.owner_name}/${MockWorkspace.name}/builds/${MockWorkspace.latest_build.build_number}?${LOGS_TAB_KEY}=${MockWorkspaceAgent.id}`,
			path: "/:username/:workspace/builds/:buildNumber",
		});

		await screen.findByText(`Build #${MockWorkspaceBuild.build_number}`);

		const server = servers.find(
			({ url }) =>
				url.pathname ===
				`/api/v2/workspaceagents/${MockWorkspaceAgent.id}/logs`,
		);
		assert.isDefined(server);
		expect(server.isConnectionOpen).toBe(true);
		await user.click(screen.getByRole("tab", { name: "Build" }));
		await waitFor(() => expect(server.isConnectionOpen).toBe(false));
	});
});
