import dayjs from "dayjs";
import { mockChatCost } from "#/testHelpers/chatEntities";
import { MockStoppedWorkspace } from "#/testHelpers/entities";
import { getOverviewCost, getOverviewWorkspace } from "./ChatOverviewCard";

describe("getOverviewCost", () => {
	const cost = mockChatCost("root", 1_250_000);

	it.each([
		{
			name: "AI Gateway is off",
			showCost: false,
			data: cost,
			isError: false,
			expected: undefined,
		},
		{
			name: "the request is pending",
			showCost: true,
			data: undefined,
			isError: false,
			expected: undefined,
		},
		{
			name: "the request failed",
			showCost: true,
			data: undefined,
			isError: true,
			expected: "unavailable",
		},
		{
			name: "a refetch failed",
			showCost: true,
			data: cost,
			isError: true,
			expected: cost,
		},
		{
			name: "the chat has no requests",
			showCost: true,
			data: { ...cost, request_count: 0 },
			isError: false,
			expected: undefined,
		},
	])(
		"returns $expected when $name",
		({ showCost, data, isError, expected }) => {
			expect(getOverviewCost(showCost, { data, isError })).toEqual(expected);
		},
	);
});

describe("getOverviewWorkspace", () => {
	const workspace = {
		...MockStoppedWorkspace,
		owner_name: "sam",
		name: "fix-flake",
	};
	const loaded = {
		name: "fix-flake",
		href: "/@sam/fix-flake",
		status: { kind: "stopped", label: "Stopped" },
	};

	it.each([
		{
			name: "the request is pending",
			workspace: undefined,
			isWorkspaceError: false,
			expected: undefined,
		},
		{
			name: "the request failed",
			workspace: undefined,
			isWorkspaceError: true,
			expected: "unavailable",
		},
		{
			name: "the workspace loaded",
			workspace,
			isWorkspaceError: false,
			expected: loaded,
		},
		{
			name: "a refetch failed",
			workspace,
			isWorkspaceError: true,
			expected: loaded,
		},
	])("returns $expected when $name", ({ expected, ...state }) => {
		expect(
			getOverviewWorkspace({ ...state, workspaceAgent: undefined }, dayjs()),
		).toEqual(expected);
	});
});
