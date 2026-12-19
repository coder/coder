import { composeStories } from "@storybook/react-vite";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as apiModule from "#/api/api";
import { API } from "#/api/api";
import { workspaceByIdKey } from "#/api/queries/workspaces";
import { MockOpenPreviewResult } from "#/testHelpers/chatEntities";
import { MockWorkspace, MockWorkspaceAgent } from "#/testHelpers/entities";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { createMockWebSocket } from "#/testHelpers/websockets";
import { OneWayWebSocket } from "#/utils/OneWayWebSocket";
import { ChatWorkspaceContext } from "../../../context/ChatWorkspaceContext";
import { Tool } from "./Tool";
import * as stories from "./Tool.stories";

afterEach(() => {
	vi.restoreAllMocks();
});

const renderWebSearch = (
	props: Partial<React.ComponentProps<typeof Tool>> = {},
) =>
	renderComponent(
		<QueryClientProvider client={createTestQueryClient()}>
			<Tool
				name="web_search"
				providerExecuted
				status="completed"
				result={{}}
				organizationId="organization-id"
				mcpServers={[]}
				isError={false}
				subagentTitles={new Map()}
				subagentVariants={new Map()}
				shellToolDisplayMode="auto"
				codeDiffDisplayMode="auto"
				{...props}
			/>
		</QueryClientProvider>,
	);

// Labels and pills are visual states covered by the web search stories.
describe("Tool web search rows", () => {
	it("uses the generic row for a client tool named web_search", () => {
		renderWebSearch({
			providerExecuted: false,
			args: { query: "coder templates" },
		});
		expect(screen.getByRole("button")).toHaveAccessibleName("web_search");
	});

	it("links only web URLs and keeps source icon requests local", async () => {
		renderWebSearch({
			args: { type: "search", queries: ["coder"] },
			foundPages: [
				{ url: "https://coder.com/docs/ai", title: "" },
				{ url: "http://coder.com/", title: "Coder" },
				{ url: "https://internal.example/release", title: "Release notes" },
				{ url: "ftp://example.com/release.txt", title: "" },
				{ url: "data:text/html,unsafe", title: "" },
			],
		});
		await userEvent.click(screen.getByRole("button", { expanded: false }));

		expect(
			screen.getAllByRole("link").map((link) => link.getAttribute("href")),
		).toEqual([
			"https://coder.com/docs/ai",
			"http://coder.com/",
			"https://internal.example/release",
		]);
		expect(
			screen.queryAllByAltText("").map((image) => image.getAttribute("src")),
		).toEqual(["/icon/coder.svg", "/icon/coder.svg"]);
	});
});

describe("Tool subagent links", () => {
	const {
		ExploreSubagentRunning,
		SpawnComputerUseAgentCompleted,
		SubagentAwaitPreferredTitle,
	} = composeStories(stories);

	it.each([
		{
			variant: "a running explore agent",
			Story: ExploreSubagentRunning,
			path: "/agents/explore-chat-id",
		},
		{
			variant: "a completed computer-use agent",
			Story: SpawnComputerUseAgentCompleted,
			path: "/agents/desktop-child-1",
		},
		{
			variant: "a wait result with a child title",
			Story: SubagentAwaitPreferredTitle,
			path: "/agents/child-chat-id",
		},
	])("opens the child chat for $variant", async ({ Story, path }) => {
		const router = createMemoryRouter([{ path: "*", element: <Story /> }]);
		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<RouterProvider router={router} />
			</QueryClientProvider>,
		);

		await userEvent.click(screen.getByRole("link", { name: "View agent" }));

		expect(router.state.location.pathname).toBe(path);
	});
});

describe("Tool open_preview rows", () => {
	it("opens previews only for the chat's agent", async () => {
		const openPreview = vi.fn();
		const mockMcpPreview = {
			...MockOpenPreviewResult,
			preview_slug: "preview--8081",
		};
		const row = (props: Partial<React.ComponentProps<typeof Tool>>) => (
			<Tool
				name="open_preview"
				status="completed"
				result={MockOpenPreviewResult}
				organizationId="organization-id"
				mcpServers={[]}
				isError={false}
				subagentTitles={new Map()}
				subagentVariants={new Map()}
				shellToolDisplayMode="auto"
				codeDiffDisplayMode="auto"
				{...props}
			/>
		);
		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<ChatWorkspaceContext
					value={{
						workspaceId: MockWorkspace.id,
						agentName: MockWorkspaceAgent.name,
						previewAccess: { open: openPreview },
					}}
				>
					{row({})}
					{row({ mcpServerConfigId: "mcp-server", result: mockMcpPreview })}
					{row({
						result: { ...MockOpenPreviewResult, agent_name: "other-agent" },
					})}
				</ChatWorkspaceContext>
			</QueryClientProvider>,
		);

		for (const button of screen.getAllByRole("button", {
			name: "Open preview",
		})) {
			await userEvent.click(button);
		}

		expect(openPreview).toHaveBeenCalledTimes(1);
		expect(openPreview).toHaveBeenCalledWith(
			expect.objectContaining({
				agentName: MockWorkspaceAgent.name,
				slug: MockOpenPreviewResult.preview_slug,
			}),
		);
	});
});

describe("Tool workspace lifecycle rows", () => {
	it.each(
		[
			{ name: "start_workspace", streamsAgentLogs: true },
			{ name: "create_workspace", streamsAgentLogs: true },
			{ name: "stop_workspace", streamsAgentLogs: false },
		].flatMap((row) => [
			{ ...row, status: "running" as const },
			{ ...row, status: "completed" as const },
		]),
	)(
		"$name $status shows its build's logs, agent logs: $streamsAgentLogs",
		async ({ name, status, streamsAgentLogs }) => {
			const buildId = MockWorkspace.latest_build.id;
			const isRunning = status === "running";
			const watchBuildLogs = vi
				.spyOn(apiModule, "watchBuildLogsByBuildId")
				.mockImplementation(() => createMockWebSocket("ws://test")[0]);
			const getBuildLogs = vi
				.spyOn(API, "getWorkspaceBuildLogs")
				.mockResolvedValue([]);
			const watchAgentLogs = vi
				.spyOn(apiModule, "watchWorkspaceAgentLogs")
				.mockImplementation(
					(agentId) =>
						new OneWayWebSocket({
							apiRoute: `/api/v2/workspaceagents/${agentId}/logs`,
							websocketInit: (url, protocol) =>
								createMockWebSocket(url, protocol)[0],
						}),
				);
			vi.spyOn(API, "getWorkspace").mockResolvedValue(MockWorkspace);
			const queryClient = createTestQueryClient();
			queryClient.setQueryData(
				workspaceByIdKey(MockWorkspace.id),
				MockWorkspace,
			);

			// Completed rows omit the binding so only the result build_id matches.
			render(
				<QueryClientProvider client={queryClient}>
					<ChatWorkspaceContext
						value={{
							workspaceId: MockWorkspace.id,
							buildId: isRunning ? buildId : undefined,
							agentId: MockWorkspaceAgent.id,
						}}
					>
						<Tool
							name={name}
							status={status}
							result={isRunning ? undefined : { build_id: buildId }}
							organizationId="organization-id"
							mcpServers={[]}
							isError={false}
							subagentTitles={new Map()}
							subagentVariants={new Map()}
							shellToolDisplayMode="auto"
							codeDiffDisplayMode="auto"
						/>
					</ChatWorkspaceContext>
				</QueryClientProvider>,
			);
			if (!isRunning) {
				await userEvent.click(screen.getByRole("button", { expanded: false }));
			}

			if (isRunning) {
				expect(watchBuildLogs).toHaveBeenCalledWith(buildId, expect.anything());
			} else {
				await waitFor(() => {
					expect(getBuildLogs).toHaveBeenCalledWith(buildId);
				});
			}
			if (streamsAgentLogs) {
				expect(watchAgentLogs).toHaveBeenCalledWith(
					MockWorkspaceAgent.id,
					expect.anything(),
				);
			} else {
				expect(watchAgentLogs).not.toHaveBeenCalled();
			}
		},
	);
});

describe("Tool generic rows", () => {
	it("falls back to the tool name when the model intent is whitespace", () => {
		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<Tool
					name="custom_tool"
					organizationId="organization-id"
					mcpServers={[]}
					status="completed"
					args={{ query: "value" }}
					isError={false}
					modelIntent="   "
					subagentTitles={new Map()}
					subagentVariants={new Map()}
					shellToolDisplayMode="auto"
					codeDiffDisplayMode="auto"
				/>
			</QueryClientProvider>,
		);

		expect(screen.getByRole("button")).toHaveAccessibleName("custom_tool");
	});
});
