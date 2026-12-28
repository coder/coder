import { act, render } from "@testing-library/react";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { workspaceByIdKey } from "#/api/queries/workspaces";
import type { Workspace } from "#/api/typesGenerated";
import {
	MockStartingWorkspace,
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceAgentLogs,
	MockWorkspaceAgentStarting,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import { ChatWorkspaceContext } from "../../../context/ChatWorkspaceContext";
import { WorkspaceAgentLogSection } from "./WorkspaceAgentLogSection";

afterEach(() => {
	vi.restoreAllMocks();
});

type SectionProps = { status: "running" | "completed"; buildId?: string };

const renderSection = ({
	props,
	chatBuildId,
	chatAgentId = MockWorkspaceAgent.id,
	workspace,
}: {
	props: SectionProps;
	chatBuildId?: string;
	chatAgentId?: string;
	workspace: Workspace;
}) => {
	const servers = mockBrowserStreams();
	vi.spyOn(API, "getWorkspace").mockResolvedValue(workspace);

	const queryClient = createTestQueryClient();
	queryClient.setQueryData(workspaceByIdKey(workspace.id), workspace);

	const ui = (next: SectionProps) => (
		<QueryClientProvider client={queryClient}>
			<ChatWorkspaceContext
				value={{
					workspaceId: workspace.id,
					buildId: chatBuildId,
					agentId: chatAgentId,
				}}
			>
				<WorkspaceAgentLogSection {...next} />
			</ChatWorkspaceContext>
		</QueryClientProvider>
	);
	const { rerender } = render(ui(props));

	return {
		servers,
		rerender: (next: SectionProps) => rerender(ui(next)),
	};
};

const currentBuildId = MockWorkspace.latest_build.id;

describe("WorkspaceAgentLogSection", () => {
	it.each([
		{
			case: "running, bound build is current, agent in build",
			props: { status: "running" },
			chatBuildId: currentBuildId,
			workspace: MockWorkspace,
			streams: true,
		},
		{
			case: "running, bound build still starting",
			props: { status: "running" },
			chatBuildId: MockStartingWorkspace.latest_build.id,
			chatAgentId: MockWorkspaceAgentStarting.id,
			workspace: MockStartingWorkspace,
			streams: false,
		},
		{
			case: "running, bound agent not in current build",
			props: { status: "running" },
			chatBuildId: currentBuildId,
			chatAgentId: "agent-from-a-previous-build",
			workspace: MockWorkspace,
			streams: false,
		},
		{
			case: "running, bound build differs from current build",
			props: { status: "running" },
			chatBuildId: "build-not-yet-reflected-in-workspace",
			workspace: MockWorkspace,
			streams: false,
		},
		{
			case: "completed, result build is current",
			props: { status: "completed", buildId: currentBuildId },
			workspace: MockWorkspace,
			streams: true,
		},
		{
			case: "completed, result build replaced by the bound build",
			props: { status: "completed", buildId: "an-older-build" },
			chatBuildId: currentBuildId,
			workspace: MockWorkspace,
			streams: false,
		},
	] satisfies Array<{
		case: string;
		props: SectionProps;
		chatBuildId?: string;
		chatAgentId?: string;
		workspace: Workspace;
		streams: boolean;
	}>)("$case", ({ streams, ...input }) => {
		const { servers } = renderSection(input);

		expect(servers.map(({ url }) => url.pathname)).toEqual(
			streams ? [`/api/v2/workspaceagents/${MockWorkspaceAgent.id}/logs`] : [],
		);
	});

	it("keeps streaming agent logs after the call completes without scrolling the transcript", () => {
		const scrollIntoView = vi.spyOn(HTMLElement.prototype, "scrollIntoView");
		const { servers, rerender } = renderSection({
			props: { status: "running" },
			chatBuildId: currentBuildId,
			workspace: MockWorkspace,
		});
		act(() => servers[0].publishJson(MockWorkspaceAgentLogs.slice(0, 2)));

		rerender({ status: "completed", buildId: currentBuildId });
		act(() => servers[0].publishJson(MockWorkspaceAgentLogs.slice(2, 4)));

		expect(servers).toHaveLength(1);
		expect(servers[0].isConnectionOpen).toBe(true);
		expect(scrollIntoView).not.toHaveBeenCalled();
	});
});
