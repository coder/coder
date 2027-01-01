import { renderHook, waitFor } from "@testing-library/react";
import { API } from "#/api/api";
import type { WorkspaceAgentPortShare } from "#/api/typesGenerated";
import {
	MockListeningPortsWithVSCodeServer,
	MockWorkspace,
	MockWorkspaceAgent,
} from "#/testHelpers/entities";
import { createQueryWrapper } from "#/testHelpers/renderHelpers";
import { usePortsData } from "./usePortsData";

afterEach(() => {
	vi.restoreAllMocks();
});

it("omits detected VS Code Server ports while retaining explicitly shared ports", async () => {
	const explicitShare: WorkspaceAgentPortShare = {
		workspace_id: MockWorkspace.id,
		agent_name: MockWorkspaceAgent.name,
		port: 33481,
		share_level: "authenticated",
		protocol: "http",
	};
	vi.spyOn(API, "getAgentListeningPorts").mockResolvedValue(
		MockListeningPortsWithVSCodeServer,
	);
	vi.spyOn(API, "getWorkspaceAgentSharedPorts").mockResolvedValue({
		shares: [explicitShare],
	});

	const { result } = renderHook(
		() => usePortsData(MockWorkspace, MockWorkspaceAgent, true),
		{ wrapper: createQueryWrapper() },
	);

	const applicationPorts = [30000, 8080, 8081, 9000, 9001];
	await waitFor(() => {
		expect(result.current.sharedPorts).toEqual([explicitShare]);
		expect(result.current.listeningPorts?.map(({ port }) => port)).toEqual(
			applicationPorts,
		);
	});
	expect(result.current.privateListeningPorts.map(({ port }) => port)).toEqual(
		applicationPorts,
	);
	expect(result.current.totalCount).toBe(applicationPorts.length);
});
