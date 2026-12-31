import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import {
	defaultScheduler,
	notifyManager,
	type QueryClient,
	QueryClientProvider,
} from "react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, expect, it, onTestFinished, vi } from "vitest";
import {
	chatAutomationKey,
	chatAutomationPermissionKey,
	chatAutomationPermissionsKey,
	chatAutomationsKey,
} from "#/api/queries/chatAutomations";
import { chatListFamilyKey, chatPromptsKey } from "#/api/queries/chats";
import type {
	AuthorizationRequest,
	AuthorizationResponse,
	ChatAutomation,
	ChatAutomationRunResult,
	Experiment,
	UpdateChatAutomationRequest,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import { ThemeOverride } from "#/contexts/ThemeProvider";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import {
	MockChatAutomation,
	MockEventChatAutomation,
	MockNewChatAutomation,
	MockSecondOrganizationAutomation,
	MockStoppedEventChatAutomation,
} from "#/testHelpers/chatEntities";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockDefaultOrganization,
	MockEntitlements,
	MockOrganization2,
	MockUserOwner,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import themes, { DEFAULT_THEME } from "#/theme";
import AgentAutomationsPage from "./AgentAutomationsPage";

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({ user: MockUserOwner, permissions: {} }),
}));

vi.mock("../components/AgentPageHeader", () => ({
	AgentPageHeader: () => null,
}));

const organizations = [MockDefaultOrganization, MockOrganization2];
const mockRunnableSecondAutomation: ChatAutomation = {
	...MockSecondOrganizationAutomation,
	enabled: true,
};
const mockDisabledEventAutomation: ChatAutomation = {
	...MockEventChatAutomation,
	enabled: false,
};
const endpoint =
	"/api/experimental/organizations/:organizationId/chats/automations";

const renderPage = (
	enabled = true,
	permissionOverrides: AuthorizationResponse = {},
	{
		queryClient = createTestQueryClient(),
		initialFilter = "",
		authorize,
		experiments = [],
	}: {
		queryClient?: QueryClient;
		initialFilter?: string;
		authorize?: (
			checks: AuthorizationRequest["checks"],
		) => Response | Promise<Response>;
		experiments?: Experiment[];
	} = {},
) => {
	const checked: AuthorizationRequest["checks"][] = [];
	server.use(
		http.post<never, AuthorizationRequest>(
			"/api/v2/authcheck",
			async ({ request }) => {
				const { checks } = await request.json();
				checked.push(checks);
				if (authorize) {
					return authorize(checks);
				}
				const response: AuthorizationResponse = Object.fromEntries(
					Object.keys(checks).map((key) => [
						key,
						permissionOverrides[key] ?? true,
					]),
				);
				return HttpResponse.json(response);
			},
		),
	);
	const router = createMemoryRouter(
		[
			{ path: "/agents/automations", element: <AgentAutomationsPage /> },
			{ path: "/agents/automations/new", element: <div /> },
			{
				path: "/agents/automations/:organizationId/:automationId/edit",
				element: <div />,
			},
			{ path: "/agents/:chatId", element: <div /> },
			{ path: "/agents/settings/mcp-events", element: <div /> },
			{ path: "/agents", element: <div /> },
		],
		{
			initialEntries: [
				{
					pathname: "/agents/automations",
					search: new URLSearchParams({ filter: initialFilter }).toString(),
				},
			],
		},
	);
	render(
		<QueryClientProvider client={queryClient}>
			<ThemeOverride theme={themes[DEFAULT_THEME]}>
				<TooltipProvider>
					<DashboardContext.Provider
						value={{
							entitlements: MockEntitlements,
							experiments: enabled
								? ["chat-automations", ...experiments]
								: experiments,
							appearance: MockAppearanceConfig,
							buildInfo: MockBuildInfo,
							organizations,
							showOrganizations: false,
							canViewOrganizationSettings: false,
						}}
					>
						<RouterProvider router={router} />
					</DashboardContext.Provider>
				</TooltipProvider>
			</ThemeOverride>
		</QueryClientProvider>,
	);
	return { router, queryClient, checked };
};

const getEnabledSwitch = (automation: ChatAutomation) =>
	screen.getByRole("switch", { name: `Enabled for ${automation.name}` });

const openDelete = async (
	user: ReturnType<typeof userEvent.setup>,
	automation: ChatAutomation,
) => {
	await user.click(
		screen.getByRole("button", { name: `More actions for ${automation.name}` }),
	);
	await user.click(screen.getByRole("menuitem", { name: "Delete…" }));
	await screen.findByRole("dialog", { name: "Delete automation" });
};

afterEach(() => vi.restoreAllMocks());

it("fetches both organizations, cancels safely, then deletes in the right organization and refreshes only its list", async () => {
	const user = userEvent.setup();
	const fetched: string[] = [];
	const deleted: string[] = [];
	server.use(
		http.get(endpoint, ({ params }) => {
			const orgId = String(params.organizationId);
			fetched.push(orgId);
			if (orgId === MockOrganization2.id) {
				return HttpResponse.json(
					deleted.length === 0 ? [MockSecondOrganizationAutomation] : [],
				);
			}
			return HttpResponse.json([MockChatAutomation]);
		}),
		http.delete(`${endpoint}/:automationId`, ({ params }) => {
			deleted.push(`${params.organizationId}/${params.automationId}`);
			return new HttpResponse(null, { status: 204 });
		}),
	);
	const { queryClient } = renderPage();
	await waitFor(() =>
		expect(fetched).toEqual(
			expect.arrayContaining(organizations.map((org) => org.id)),
		),
	);
	await waitFor(() =>
		expect(
			queryClient.getQueryData(chatAutomationsKey(MockOrganization2.id)),
		).toEqual([MockSecondOrganizationAutomation]),
	);
	const detailKey = chatAutomationKey(
		MockOrganization2.id,
		MockSecondOrganizationAutomation.id,
	);
	queryClient.setQueryDefaults(detailKey, { gcTime: Number.POSITIVE_INFINITY });
	queryClient.setQueryData(detailKey, MockSecondOrganizationAutomation);
	await openDelete(user, MockSecondOrganizationAutomation);
	await user.click(screen.getByRole("button", { name: "Cancel" }));
	expect(deleted).toEqual([]);
	await waitFor(() =>
		expect(
			screen.getByRole("button", {
				name: `More actions for ${MockSecondOrganizationAutomation.name}`,
			}),
		).toHaveFocus(),
	);
	await user.keyboard("{Enter}");
	await user.click(await screen.findByRole("menuitem", { name: "Delete…" }));
	await user.type(
		await screen.findByRole("textbox", {
			name: "Name of the automation to delete",
		}),
		MockSecondOrganizationAutomation.name,
	);
	await user.click(screen.getByRole("button", { name: "Delete" }));
	await waitFor(() =>
		expect(deleted).toEqual([
			`${MockOrganization2.id}/${MockSecondOrganizationAutomation.id}`,
		]),
	);
	await waitFor(() =>
		expect(fetched.filter((id) => id === MockOrganization2.id)).toHaveLength(2),
	);
	expect(queryClient.getQueryData(detailKey)).toBeUndefined();
	expect(
		fetched.filter((id) => id === MockDefaultOrganization.id),
	).toHaveLength(1);
	await waitFor(() =>
		expect(screen.getByRole("region", { name: "Automations" })).toHaveFocus(),
	);
});

it("keeps the failed deletion actionable and reports the server error", async () => {
	const user = userEvent.setup();
	const deleted: string[] = [];
	const errorToast = vi.spyOn(toast, "error").mockImplementation(() => "error");
	server.use(
		http.get(endpoint, ({ params }) =>
			HttpResponse.json(
				params.organizationId === MockDefaultOrganization.id
					? [MockChatAutomation]
					: [],
			),
		),
		http.delete(`${endpoint}/:automationId`, ({ params }) => {
			deleted.push(String(params.automationId));
			return HttpResponse.json({ message: "Deletion denied" }, { status: 403 });
		}),
	);
	renderPage();
	await screen.findByRole("button", {
		name: `More actions for ${MockChatAutomation.name}`,
	});
	await openDelete(user, MockChatAutomation);
	await user.type(
		screen.getByRole("textbox", { name: "Name of the automation to delete" }),
		MockChatAutomation.name,
	);
	await user.click(screen.getByRole("button", { name: "Delete" }));
	await waitFor(() =>
		expect(errorToast).toHaveBeenCalledWith("Deletion denied"),
	);
	await user.click(screen.getByRole("button", { name: "Delete" }));
	await waitFor(() => expect(deleted).toHaveLength(2));
});

it("requests only selected organizations and sends the active filters to the server", async () => {
	const user = userEvent.setup();
	const requests: { organizationId: string; params: Record<string, string> }[] =
		[];
	server.use(
		http.get(endpoint, ({ params, request }) => {
			requests.push({
				organizationId: String(params.organizationId),
				params: Object.fromEntries(new URL(request.url).searchParams),
			});
			return HttpResponse.json(
				params.organizationId === MockOrganization2.id
					? [MockSecondOrganizationAutomation]
					: [],
			);
		}),
	);
	const owner = MockSecondOrganizationAutomation.owner.username;
	const { queryClient } = renderPage(
		true,
		{},
		{
			initialFilter: `organization:${MockOrganization2.name} owner:${owner} status:disabled release`,
		},
	);
	await screen.findByRole("button", {
		name: `More actions for ${MockSecondOrganizationAutomation.name}`,
	});
	const params = { owner, enabled: "false", q: "release" };
	expect(requests).toEqual([{ organizationId: MockOrganization2.id, params }]);
	await user.click(screen.getByRole("button", { name: "Filters" }));
	await user.click(await screen.findByRole("option", { name: "Organization" }));
	const choice = await screen.findByRole("button", {
		name: MockDefaultOrganization.display_name,
	});
	act(() => choice.focus());
	await user.keyboard("{Enter}");
	await waitFor(() =>
		expect(requests).toContainEqual({
			organizationId: MockDefaultOrganization.id,
			params,
		}),
	);
	await user.keyboard("{Escape}");
	await act(() =>
		queryClient.invalidateQueries({
			queryKey: chatAutomationsKey(MockOrganization2.id),
		}),
	);
	expect(
		requests.filter(
			({ organizationId }) => organizationId === MockOrganization2.id,
		),
	).toHaveLength(2);
});

it("sends a multi-word prompt search intact when an organization is selected", async () => {
	const user = userEvent.setup();
	const search = "Draft release notes";
	const searches: Array<string | null> = [];
	server.use(
		http.get(endpoint, ({ request }) => {
			searches.push(new URL(request.url).searchParams.get("q"));
			return HttpResponse.json([MockNewChatAutomation]);
		}),
	);
	renderPage(
		true,
		{},
		{ initialFilter: `organization:${MockDefaultOrganization.name}` },
	);
	await screen.findByRole("button", {
		name: `More actions for ${MockNewChatAutomation.name}`,
	});
	await user.type(
		screen.getByRole("combobox", { name: /Search and filter automations/ }),
		`${search}{Enter}`,
	);
	await waitFor(() => expect(searches).toEqual([null, search]));
});

it("retries only the failed organization while keeping the filter and usable rows", async () => {
	const user = userEvent.setup();
	const requests: string[] = [];
	server.use(
		http.get(endpoint, ({ params }) => {
			const id = String(params.organizationId);
			requests.push(id);
			if (
				id === MockOrganization2.id &&
				requests.filter((value) => value === id).length === 1
			) {
				return HttpResponse.json({ message: "Unavailable" }, { status: 503 });
			}
			return HttpResponse.json(
				id === MockOrganization2.id ? [] : [MockChatAutomation],
			);
		}),
	);
	const { queryClient } = renderPage(true, {}, { initialFilter: "Daily PR" });
	await screen.findByRole("button", {
		name: `Retry loading automations for ${MockOrganization2.display_name}`,
	});
	await user.click(
		screen.getByRole("button", {
			name: `More actions for ${MockChatAutomation.name}`,
		}),
	);
	await user.click(screen.getByRole("menuitem", { name: "Delete…" }));
	await user.click(await screen.findByRole("button", { name: "Cancel" }));
	const retry = await screen.findByRole("button", {
		name: `Retry loading automations for ${MockOrganization2.display_name}`,
	});
	act(() => retry.focus());
	await user.keyboard("{Enter}");
	expect(screen.getByRole("region", { name: "Automations" })).toHaveFocus();
	await user.tab();
	expect(screen.getByRole("link", { name: "Create automation" })).toHaveFocus();
	await user.tab();
	expect(screen.getByRole("button", { name: "Filters" })).toHaveFocus();
	await user.tab();
	expect(
		screen.getByRole("combobox", { name: /Search and filter automations/ }),
	).toHaveFocus();
	await waitFor(() =>
		expect(
			queryClient.getQueryData(
				chatAutomationsKey(MockOrganization2.id, { q: "Daily PR" }),
			),
		).toEqual([]),
	);
	expect(
		requests.filter((id) => id === MockDefaultOrganization.id),
	).toHaveLength(1);
	expect(requests.filter((id) => id === MockOrganization2.id)).toHaveLength(2);
	await user.click(screen.getByRole("button", { name: /More actions for/ }));
	await user.click(screen.getByRole("menuitem", { name: "Delete…" }));
	await user.click(await screen.findByRole("button", { name: "Cancel" }));
});

it("navigates to the target chat, editor, and creation page", async () => {
	const user = userEvent.setup();
	server.use(
		http.get(endpoint, ({ params }) =>
			HttpResponse.json(
				params.organizationId === MockDefaultOrganization.id
					? [MockChatAutomation]
					: [],
			),
		),
	);
	const { router } = renderPage();
	expect(document.title).toBe("Automations - Agents - Coder");
	await user.click(
		await screen.findByRole("button", {
			name: `More actions for ${MockChatAutomation.name}`,
		}),
	);
	await user.click(screen.getByRole("menuitem", { name: "View chat" }));
	await waitFor(() =>
		expect(router.state.location.pathname).toBe(
			`/agents/${MockChatAutomation.target_chat_id}`,
		),
	);
	await act(() => router.navigate("/agents/automations?archived=archived"));
	await user.click(
		await screen.findByRole("button", {
			name: `More actions for ${MockChatAutomation.name}`,
		}),
	);
	await user.click(screen.getByRole("menuitem", { name: "Edit" }));
	await waitFor(() =>
		expect(router.state.location.pathname).toBe(
			`/agents/automations/${MockChatAutomation.organization_id}/${MockChatAutomation.id}/edit`,
		),
	);
	expect(router.state.location.search).toBe("?archived=archived");
	await act(() => router.navigate("/agents/automations?archived=archived"));
	await user.click(
		await screen.findByRole("link", { name: "Create automation" }),
	);
	await waitFor(() =>
		expect(router.state.location.pathname).toBe("/agents/automations/new"),
	);
	expect(router.state.location.search).toBe("?archived=archived");
});

it("links the owner of a stopped Coder event automation to their MCP event settings", async () => {
	const user = userEvent.setup();
	server.use(
		http.get(endpoint, ({ params }) =>
			HttpResponse.json(
				params.organizationId === MockDefaultOrganization.id
					? [MockStoppedEventChatAutomation]
					: [],
			),
		),
	);
	const { router } = renderPage(
		true,
		{},
		{ experiments: ["mcp-server-producer-events"] },
	);

	await user.hover(await screen.findByRole("button", { name: "Failed" }));
	await user.click(
		await screen.findByRole("link", { name: "Open MCP events settings" }),
	);
	await waitFor(() =>
		expect(router.state.location.pathname).toBe("/agents/settings/mcp-events"),
	);
	expect(router.state.location.search).toBe(
		`?org=${MockDefaultOrganization.name}`,
	);
});

it.each([
	{
		result: { outcome: "accepted", reason: "", chat_id: "new-chat" },
		toastMethod: "success",
		message: "Automation run accepted.",
		description: undefined,
	},
	{
		result: { outcome: "skipped", reason: "chat_busy", chat_id: null },
		toastMethod: "warning",
		message: "Automation run skipped.",
		description: "chat busy",
	},
	{
		result: { outcome: "refused", reason: "", chat_id: null },
		toastMethod: "error",
		message: "Automation run refused.",
		description: "No reason was provided.",
	},
] as const)(
	"runs in its owning organization and reports $result.outcome",
	async ({ result, toastMethod, message, description }) => {
		const user = userEvent.setup();
		const fetched: string[] = [];
		const posts: {
			organizationId: string;
			automationId: string;
			body: string;
		}[] = [];
		const notify = vi
			.spyOn(toast, toastMethod)
			.mockImplementation(() => "toast");
		server.use(
			http.get(endpoint, ({ params }) => {
				const id = String(params.organizationId);
				fetched.push(id);
				return HttpResponse.json(
					id === MockOrganization2.id
						? [mockRunnableSecondAutomation]
						: [MockChatAutomation],
				);
			}),
			http.post(
				`${endpoint}/:automationId/runs`,
				async ({ params, request }) => {
					posts.push({
						organizationId: String(params.organizationId),
						automationId: String(params.automationId),
						body: await request.text(),
					});
					return HttpResponse.json(result satisfies ChatAutomationRunResult);
				},
			),
		);
		const { queryClient, checked, router } = renderPage();
		const chatListKey = [...chatListFamilyKey, "test-list"];
		queryClient.setQueryDefaults(chatListKey, { gcTime: 60_000 });
		queryClient.setQueryData(chatListKey, []);
		if (result.chat_id) {
			queryClient.setQueryDefaults(chatPromptsKey(result.chat_id), {
				gcTime: 60_000,
			});
			queryClient.setQueryData(chatPromptsKey(result.chat_id), { prompts: [] });
		}
		await waitFor(() =>
			expect(
				checked.some(
					(checks) =>
						chatAutomationPermissionKey(MockChatAutomation, "run") in checks &&
						chatAutomationPermissionKey(
							MockSecondOrganizationAutomation,
							"run",
						) in checks,
				),
			).toBe(true),
		);
		const batchedChecks = checked.find(
			(checks) =>
				chatAutomationPermissionKey(MockChatAutomation, "run") in checks &&
				chatAutomationPermissionKey(MockSecondOrganizationAutomation, "run") in
					checks,
		);
		expect(batchedChecks).toEqual(
			Object.fromEntries(
				[MockChatAutomation, MockSecondOrganizationAutomation].flatMap(
					(automation) =>
						(["run", "update", "delete"] as const).map((action) => [
							chatAutomationPermissionKey(automation, action),
							{
								action,
								object: {
									resource_type: "chat_automation",
									owner_id: automation.owner_id,
									organization_id: automation.organization_id,
								},
							},
						]),
				),
			),
		);
		await user.click(
			await screen.findByRole("button", {
				name: `More actions for ${MockSecondOrganizationAutomation.name}`,
			}),
		);
		await user.click(screen.getByRole("menuitem", { name: "Run now" }));
		await waitFor(() =>
			expect(posts).toEqual([
				{
					organizationId: MockOrganization2.id,
					automationId: MockSecondOrganizationAutomation.id,
					body: "",
				},
			]),
		);
		await waitFor(() =>
			expect(notify).toHaveBeenCalledWith(
				message,
				...(description ? [{ description }] : []),
			),
		);
		await waitFor(() =>
			expect(fetched.filter((id) => id === MockOrganization2.id)).toHaveLength(
				2,
			),
		);
		expect(
			fetched.filter((id) => id === MockDefaultOrganization.id),
		).toHaveLength(1);
		expect(queryClient.getQueryState(chatListKey)?.isInvalidated).toBe(true);
		if (result.chat_id) {
			expect(
				queryClient.getQueryState(chatPromptsKey(result.chat_id))
					?.isInvalidated,
			).toBe(true);
		}
		expect(router.state.location.pathname).toBe("/agents/automations");
	},
);

it.each([
	{ automation: MockChatAutomation, action: "Disable", enabled: false },
	{ automation: MockNewChatAutomation, action: "Enable", enabled: true },
	{ automation: MockEventChatAutomation, action: "Disable", enabled: false },
	{
		automation: mockDisabledEventAutomation,
		action: "Enable",
		enabled: true,
	},
])(
	"$action for $automation.name sends only enabled and refreshes the owner",
	async ({ automation, enabled }) => {
		const user = userEvent.setup();
		const fetched: string[] = [];
		const patches: {
			organizationId: string;
			automationId: string;
			body: unknown;
		}[] = [];
		const success = vi
			.spyOn(toast, "success")
			.mockImplementation(() => "toast");
		const mockUpdatedAutomation: ChatAutomation = { ...automation, enabled };
		server.use(
			http.get(endpoint, ({ params }) => {
				fetched.push(String(params.organizationId));
				return HttpResponse.json(
					params.organizationId === automation.organization_id
						? [
								fetched.filter((id) => id === automation.organization_id)
									.length > 1
									? mockUpdatedAutomation
									: automation,
							]
						: [],
				);
			}),
			http.patch(`${endpoint}/:automationId`, async ({ params, request }) => {
				patches.push({
					organizationId: String(params.organizationId),
					automationId: String(params.automationId),
					body: await request.json(),
				});
				return HttpResponse.json(mockUpdatedAutomation);
			}),
		);
		const { queryClient, checked } = renderPage();
		await waitFor(() =>
			expect(
				checked.some(
					(checks) => chatAutomationPermissionKey(automation, "run") in checks,
				),
			).toBe(true),
		);
		await user.click(getEnabledSwitch(automation));
		await waitFor(() =>
			expect(patches).toEqual([
				{
					organizationId: automation.organization_id,
					automationId: automation.id,
					body: { enabled },
				},
			]),
		);
		await waitFor(() =>
			expect(success).toHaveBeenCalledWith(
				`Automation ${enabled ? "enabled" : "disabled"}.`,
			),
		);
		await waitFor(() =>
			expect(
				queryClient.getQueryData(
					chatAutomationsKey(automation.organization_id),
				),
			).toEqual([mockUpdatedAutomation]),
		);
		await waitFor(() =>
			expect(
				fetched.filter((id) => id === automation.organization_id),
			).toHaveLength(2),
		);
		expect(
			fetched.filter((id) => id !== automation.organization_id),
		).toHaveLength(1);
	},
);

it("keeps cached state until PATCH succeeds, then uses its response before the refetch", async () => {
	const user = userEvent.setup();
	const mockUpdatedAutomation = { ...MockChatAutomation, enabled: false };
	let finishPatch = () => {};
	let finishRefresh = () => {};
	const pendingPatch = new Promise<void>((resolve) => {
		finishPatch = resolve;
	});
	const pendingRefresh = new Promise<void>((resolve) => {
		finishRefresh = resolve;
	});
	const patches: unknown[] = [];
	const fetched: string[] = [];
	const success = vi.spyOn(toast, "success").mockImplementation(() => "toast");
	server.use(
		http.get(endpoint, async ({ params }) => {
			const id = String(params.organizationId);
			fetched.push(id);
			if (
				id === MockDefaultOrganization.id &&
				fetched.filter((value) => value === id).length > 1
			) {
				await pendingRefresh;
			}
			return HttpResponse.json(
				id === MockDefaultOrganization.id
					? [
							fetched.filter((value) => value === id).length > 1
								? mockUpdatedAutomation
								: MockChatAutomation,
						]
					: [],
			);
		}),
		http.patch(`${endpoint}/:automationId`, async ({ request }) => {
			patches.push(await request.json());
			await pendingPatch;
			return HttpResponse.json(mockUpdatedAutomation);
		}),
	);
	const { queryClient, checked } = renderPage();
	const key = chatAutomationsKey(MockDefaultOrganization.id);
	const enabledKey = chatAutomationsKey(MockDefaultOrganization.id, {
		enabled: true,
		q: "review",
	});
	queryClient.setQueryDefaults(enabledKey, {
		gcTime: Number.POSITIVE_INFINITY,
	});
	queryClient.setQueryData(enabledKey, [MockChatAutomation]);
	try {
		await waitFor(() =>
			expect(queryClient.getQueryData(key)).toEqual([MockChatAutomation]),
		);
		await waitFor(() =>
			expect(
				checked.some(
					(checks) =>
						chatAutomationPermissionKey(MockChatAutomation, "update") in checks,
				),
			).toBe(true),
		);
		await user.click(getEnabledSwitch(MockChatAutomation));
		await waitFor(() => expect(patches).toEqual([{ enabled: false }]));
		expect(queryClient.getQueryData(key)).toEqual([MockChatAutomation]);
		finishPatch();
		await waitFor(() =>
			expect(success).toHaveBeenCalledWith("Automation disabled."),
		);
		expect(queryClient.getQueryData(key)).toEqual([mockUpdatedAutomation]);
		expect(queryClient.getQueryData(enabledKey)).toEqual([]);
	} finally {
		finishPatch();
		finishRefresh();
	}
});

it("keeps actions usable without rechecking permissions when same-scope automations are added or removed", async () => {
	const user = userEvent.setup();
	const MockSiblingAutomation = {
		...MockChatAutomation,
		id: "second-schedule",
		name: "Second schedule",
	};
	let automations = [MockChatAutomation];
	const patches: string[] = [];
	server.use(
		http.get(endpoint, ({ params }) =>
			HttpResponse.json(
				automations.filter(
					(item) => item.organization_id === params.organizationId,
				),
			),
		),
		http.patch<{ automationId: string }, UpdateChatAutomationRequest>(
			`${endpoint}/:automationId`,
			async ({ params, request }) => {
				const { enabled } = await request.json();
				if (enabled === undefined)
					return new HttpResponse(null, { status: 400 });
				patches.push(params.automationId);
				automations = automations.map((item) =>
					item.id === params.automationId ? { ...item, enabled } : item,
				);
				return HttpResponse.json(
					automations.find((item) => item.id === params.automationId),
				);
			},
		),
	);
	const { queryClient, checked } = renderPage();
	await waitFor(() =>
		expect(
			queryClient.getQueryState(chatAutomationPermissionsKey(automations))
				?.status,
		).toBe("success"),
	);

	automations = [MockChatAutomation, MockSiblingAutomation];
	await act(async () => {
		await queryClient.invalidateQueries({
			queryKey: chatAutomationsKey(MockDefaultOrganization.id),
			exact: true,
		});
	});
	await user.click(
		await screen.findByRole("switch", {
			name: `Enabled for ${MockSiblingAutomation.name}`,
		}),
	);
	await waitFor(() => expect(patches).toEqual([MockSiblingAutomation.id]));
	await waitFor(() => expect(queryClient.isMutating()).toBe(0));

	automations = automations.filter((item) => item.id !== MockChatAutomation.id);
	await act(async () => {
		await queryClient.invalidateQueries({
			queryKey: chatAutomationsKey(MockDefaultOrganization.id),
			exact: true,
		});
	});
	await user.click(getEnabledSwitch(MockSiblingAutomation));
	await waitFor(() =>
		expect(patches).toEqual([
			MockSiblingAutomation.id,
			MockSiblingAutomation.id,
		]),
	);
	await waitFor(() => expect(queryClient.isMutating()).toBe(0));
	expect(checked).toHaveLength(1);
});

it("keeps checked rows actionable while new owner and organization permissions load", async () => {
	const user = userEvent.setup();
	const MockOtherOrganizationAutomation = {
		...MockChatAutomation,
		id: "other-organization-schedule",
		name: "Other organization schedule",
		organization_id: MockOrganization2.id,
	};
	let automations = [MockChatAutomation];
	let finishChecks = () => {};
	const pendingChecks = new Promise<void>((resolve) => {
		finishChecks = resolve;
	});
	const patches: string[] = [];
	server.use(
		http.get(endpoint, ({ params }) =>
			HttpResponse.json(
				automations.filter(
					(item) => item.organization_id === params.organizationId,
				),
			),
		),
		http.patch<{ automationId: string }, UpdateChatAutomationRequest>(
			`${endpoint}/:automationId`,
			async ({ params, request }) => {
				const { enabled } = await request.json();
				if (enabled === undefined)
					return new HttpResponse(null, { status: 400 });
				patches.push(params.automationId);
				automations = automations.map((item) =>
					item.id === params.automationId ? { ...item, enabled } : item,
				);
				return HttpResponse.json(
					automations.find((item) => item.id === params.automationId),
				);
			},
		),
	);
	const { queryClient, checked } = renderPage(
		true,
		{},
		{
			authorize: async (checks) => {
				if (
					Object.values(checks).some(
						({ object }) =>
							object.owner_id !== MockChatAutomation.owner_id ||
							object.organization_id !== MockChatAutomation.organization_id,
					)
				) {
					await pendingChecks;
				}
				return HttpResponse.json(
					Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
				);
			},
		},
	);
	try {
		await waitFor(() =>
			expect(
				queryClient.getQueryState(chatAutomationPermissionsKey(automations))
					?.status,
			).toBe("success"),
		);
		automations = [
			MockChatAutomation,
			MockNewChatAutomation,
			MockOtherOrganizationAutomation,
		];
		await act(async () => {
			await Promise.all(
				organizations.map((organization) =>
					queryClient.invalidateQueries({
						queryKey: chatAutomationsKey(organization.id),
						exact: true,
					}),
				),
			);
		});
		await waitFor(() => expect(checked.length).toBeGreaterThan(1));
		await user.click(getEnabledSwitch(MockNewChatAutomation));
		await user.click(getEnabledSwitch(MockOtherOrganizationAutomation));
		expect(patches).toEqual([]);
		await user.click(getEnabledSwitch(MockChatAutomation));
		await waitFor(() => expect(patches).toEqual([MockChatAutomation.id]));

		await act(async () => finishChecks());
		await waitFor(() =>
			expect(
				queryClient.getQueryState(chatAutomationPermissionsKey(automations))
					?.status,
			).toBe("success"),
		);
		await user.click(getEnabledSwitch(MockNewChatAutomation));
		await user.click(getEnabledSwitch(MockOtherOrganizationAutomation));
		await waitFor(() =>
			expect(patches).toEqual([
				MockChatAutomation.id,
				MockNewChatAutomation.id,
				MockOtherOrganizationAutomation.id,
			]),
		);
		await waitFor(() => expect(queryClient.isMutating()).toBe(0));
	} finally {
		await act(async () => finishChecks());
	}
});

it("keeps filtered rows usable through pending, failed, and retried permissions", async () => {
	const user = userEvent.setup();
	let resolveFirstCheck = () => {};
	const firstCheck = new Promise<void>((resolve) => {
		resolveFirstCheck = resolve;
	});
	const runs: string[] = [];
	let attempts = 0;
	server.use(
		http.get(endpoint, ({ params }) =>
			HttpResponse.json(
				params.organizationId === MockDefaultOrganization.id
					? [MockChatAutomation]
					: [],
			),
		),
		http.post(`${endpoint}/:automationId/runs`, ({ params }) => {
			runs.push(String(params.automationId));
			return HttpResponse.json({
				outcome: "accepted",
				reason: "",
				chat_id: null,
			});
		}),
	);
	const { checked } = renderPage(
		true,
		{},
		{
			initialFilter: "Daily PR",
			authorize: async (checks) => {
				attempts++;
				if (attempts === 1) {
					await firstCheck;
					return HttpResponse.json(
						{ message: "Permission service unavailable" },
						{ status: 503 },
					);
				}
				return HttpResponse.json(
					Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
				);
			},
		},
	);
	try {
		await waitFor(() => expect(checked).toHaveLength(1));
		const trigger = screen.getByRole("button", { name: /More actions for/ });
		await user.click(trigger);
		await user.click(screen.getByRole("menuitem", { name: "Run now" }));
		expect(runs).toEqual([]);
		await user.keyboard("{Escape}{Escape}");
		await act(async () => {
			resolveFirstCheck();
		});
		const retry = await screen.findByRole("button", {
			name: "Retry loading automation permissions",
		});
		expect(checked).toHaveLength(1);
		await user.click(trigger);
		await user.click(screen.getByRole("menuitem", { name: "Run now" }));
		expect(runs).toEqual([]);
		await user.keyboard("{Escape}{Escape}");
		act(() => retry.focus());
		await user.keyboard("{Enter}");
		expect(screen.getByRole("region", { name: "Automations" })).toHaveFocus();
		await waitFor(() => expect(checked).toHaveLength(2));
		expect(
			screen.getByRole("combobox", { name: /Search and filter automations/ }),
		).toHaveValue("Daily PR");
		await user.click(trigger);
		await user.click(screen.getByRole("menuitem", { name: "Run now" }));
		await waitFor(() => expect(runs).toEqual([MockChatAutomation.id]));
	} finally {
		resolveFirstCheck();
	}
});

it("does not run disabled schedules or MCP events and denies unauthorized actions", async () => {
	const user = userEvent.setup();
	const MockUnauthorizedAutomation: ChatAutomation = {
		...MockChatAutomation,
		owner_id: "unauthorized-owner",
		owner: { ...MockChatAutomation.owner, id: "unauthorized-owner" },
	};
	const writes: string[] = [];
	server.use(
		http.get(endpoint, ({ params }) =>
			HttpResponse.json(
				params.organizationId === MockDefaultOrganization.id
					? [
							MockUnauthorizedAutomation,
							MockNewChatAutomation,
							MockEventChatAutomation,
						]
					: [],
			),
		),
		http.post(`${endpoint}/:automationId/runs`, () => {
			writes.push("run");
			return HttpResponse.json({
				outcome: "accepted",
				reason: "",
				chat_id: null,
			});
		}),
		http.patch(`${endpoint}/:automationId`, () => {
			writes.push("update");
			return HttpResponse.json(MockChatAutomation);
		}),
		http.delete(`${endpoint}/:automationId`, () => {
			writes.push("delete");
			return new HttpResponse(null, { status: 204 });
		}),
	);
	const { checked } = renderPage(true, {
		[chatAutomationPermissionKey(MockUnauthorizedAutomation, "run")]: false,
		[chatAutomationPermissionKey(MockUnauthorizedAutomation, "update")]: false,
		[chatAutomationPermissionKey(MockUnauthorizedAutomation, "delete")]: false,
	});
	await waitFor(() =>
		expect(
			checked.some(
				(checks) =>
					chatAutomationPermissionKey(MockChatAutomation, "run") in checks,
			),
		).toBe(true),
	);
	for (const { automation, reason } of [
		{
			automation: MockUnauthorizedAutomation,
			reason: "Only the owner can run this automation.",
		},
		{
			automation: MockNewChatAutomation,
			reason: "Enable this automation first.",
		},
		{
			automation: MockEventChatAutomation,
			reason: "Event automations run when an event arrives.",
		},
	]) {
		act(() =>
			screen
				.getByRole("button", {
					name: `More actions for ${automation.name}`,
				})
				.focus(),
		);
		await user.keyboard("{ArrowDown}");
		await waitFor(() =>
			expect(
				screen.getByRole("menuitem", {
					name: "Run now",
					description: reason,
				}),
			).toHaveFocus(),
		);
		await user.keyboard("{Enter} ");
		const run = screen.getByRole("menuitem", { name: "Run now" });
		await user.click(run);
		await user.pointer({ keys: "[TouchA]", target: run });
		await waitFor(() =>
			expect(
				screen.getByRole("menuitem", {
					name: "Run now",
					description: reason,
				}),
			).toHaveFocus(),
		);
		if (automation === MockUnauthorizedAutomation) {
			await user.keyboard("{End}");
			await waitFor(() =>
				expect(
					screen.getByRole("menuitem", {
						name: "Delete…",
						description:
							"You do not have permission to delete this automation.",
					}),
				).toHaveFocus(),
			);
			await user.keyboard("{Enter} ");
			await user.click(screen.getByRole("menuitem", { name: "Delete…" }));
		}
		await user.keyboard("{Escape}{Escape}");
	}
	await user.click(getEnabledSwitch(MockUnauthorizedAutomation));
	expect(writes).toEqual([]);
});

it("prevents another run or toggle while a run is pending", async () => {
	const user = userEvent.setup();
	const requests: string[] = [];
	const success = vi.spyOn(toast, "success").mockImplementation(() => "toast");
	let finishRun = () => {};
	const pendingRun = new Promise<void>((resolve) => {
		finishRun = resolve;
	});
	server.use(
		http.get(endpoint, ({ params }) =>
			HttpResponse.json(
				params.organizationId === MockDefaultOrganization.id
					? [MockChatAutomation]
					: [],
			),
		),
		http.post(`${endpoint}/:automationId/runs`, async () => {
			requests.push("run");
			await pendingRun;
			return HttpResponse.json({
				outcome: "accepted",
				reason: "",
				chat_id: null,
			});
		}),
		http.patch(`${endpoint}/:automationId`, () => {
			requests.push("update");
			return HttpResponse.json({ ...MockChatAutomation, enabled: false });
		}),
	);
	const { checked } = renderPage();
	await waitFor(() =>
		expect(
			checked.some(
				(checks) =>
					chatAutomationPermissionKey(MockChatAutomation, "run") in checks,
			),
		).toBe(true),
	);
	try {
		const trigger = await screen.findByRole("button", {
			name: `More actions for ${MockChatAutomation.name}`,
		});
		await user.click(trigger);
		await user.click(screen.getByRole("menuitem", { name: "Run now" }));
		await waitFor(() => expect(requests).toEqual(["run"]));
		await user.click(trigger);
		await user.click(screen.getByRole("menuitem", { name: "Run now" }));
		await user.keyboard("{Escape}");
		await user.click(getEnabledSwitch(MockChatAutomation));
		expect(requests).toEqual(["run"]);
		finishRun();
		await waitFor(() =>
			expect(success).toHaveBeenCalledWith("Automation run accepted."),
		);
		expect(requests).toEqual(["run"]);
	} finally {
		finishRun();
	}
});

it.each([
	{
		action: "Run now",
		method: "post",
		status: 409,
		message: "Only an enabled schedule can run now.",
		description: undefined,
	},
	{
		action: "Run now",
		method: "post",
		status: 500,
		message: "Run service unavailable",
		description: "The run may have started. Retrying could run it twice.",
	},
	{
		action: "Disable",
		method: "patch",
		status: 403,
		message: "Update forbidden",
		description: undefined,
	},
] as const)(
	"does not retry $action after HTTP $status and refetches its owner",
	async ({ action, method, status, message, description }) => {
		const user = userEvent.setup();
		const writes: string[] = [];
		const fetched: string[] = [];
		const error = vi.spyOn(toast, "error").mockImplementation(() => "toast");
		server.use(
			http.get(endpoint, ({ params }) => {
				fetched.push(String(params.organizationId));
				return HttpResponse.json(
					params.organizationId === MockDefaultOrganization.id
						? [MockChatAutomation]
						: [],
				);
			}),
			http[method](
				`${endpoint}/:automationId${method === "post" ? "/runs" : ""}`,
				() => {
					writes.push(method);
					return HttpResponse.json({ message }, { status });
				},
			),
		);
		const queryClient = createTestQueryClient();
		queryClient.setDefaultOptions({
			...queryClient.getDefaultOptions(),
			mutations: { retry: 2 },
		});
		const { checked } = renderPage(true, {}, { queryClient });
		await waitFor(() =>
			expect(
				checked.some(
					(checks) =>
						chatAutomationPermissionKey(MockChatAutomation, "run") in checks,
				),
			).toBe(true),
		);
		if (action === "Disable") {
			await user.click(getEnabledSwitch(MockChatAutomation));
		} else {
			await user.click(
				screen.getByRole("button", {
					name: `More actions for ${MockChatAutomation.name}`,
				}),
			);
			await user.click(screen.getByRole("menuitem", { name: action }));
		}
		await waitFor(() => expect(error.mock.calls[0]?.[0]).toBe(message));
		if (description) {
			expect(error.mock.calls[0]?.[1]).toEqual({ description });
		}
		await waitFor(() =>
			expect(
				fetched.filter((id) => id === MockDefaultOrganization.id),
			).toHaveLength(2),
		);
		expect(fetched.filter((id) => id === MockOrganization2.id)).toHaveLength(1);
		expect(writes).toEqual([method]);
	},
);

it.each([
	{
		scenario: "with immediate rendering",
		deferNotifications: false,
		moveFocus: false,
	},
	{
		scenario: "with deferred rendering",
		deferNotifications: true,
		moveFocus: false,
	},
	{
		scenario: "after focus moves to the filter",
		deferNotifications: true,
		moveFocus: true,
	},
])(
	"preserves focus when a status update removes the row $scenario",
	async ({ deferNotifications, moveFocus }) => {
		const user = userEvent.setup();
		const mockUpdatedAutomation = { ...MockChatAutomation, enabled: false };
		let current: ChatAutomation = MockChatAutomation;
		server.use(
			http.get(endpoint, ({ params, request }) =>
				HttpResponse.json(
					params.organizationId === MockDefaultOrganization.id &&
						(!new URL(request.url).searchParams.has("enabled") ||
							current.enabled)
						? [current]
						: [],
				),
			),
			http.patch(`${endpoint}/:automationId`, () => {
				current = mockUpdatedAutomation;
				return HttpResponse.json(mockUpdatedAutomation);
			}),
		);
		const { checked, queryClient } = renderPage(
			true,
			{},
			{ initialFilter: "status:enabled" },
		);
		await waitFor(() =>
			expect(
				checked.some(
					(checks) =>
						chatAutomationPermissionKey(MockChatAutomation, "run") in checks,
				),
			).toBe(true),
		);
		const filter = screen.getByRole("combobox", {
			name: /Search and filter automations/,
		});

		getEnabledSwitch(MockChatAutomation).focus();
		const notifications: Array<() => void> = [];
		if (deferNotifications) {
			notifyManager.setScheduler((callback) => notifications.push(callback));
			onTestFinished(() => notifyManager.setScheduler(defaultScheduler));
		}
		await user.keyboard(" ");
		if (deferNotifications) {
			await waitFor(() => {
				expect(
					queryClient.getQueryData(
						chatAutomationsKey(MockDefaultOrganization.id, { enabled: true }),
					),
				).toEqual([]);
				expect(queryClient.isMutating()).toBe(0);
			});
			// A request can settle a frame before React receives its cache notification.
			await act(async () => {
				await new Promise<void>((resolve) =>
					requestAnimationFrame(() => resolve()),
				);
			});
			if (moveFocus) {
				await user.click(filter);
				await user.keyboard("{Escape}");
			}
			notifyManager.setScheduler(defaultScheduler);
			await act(async () => {
				for (const notify of notifications) notify();
			});
		}
		await waitFor(() =>
			expect(
				moveFocus
					? filter
					: screen.getByRole("region", { name: "Automations" }),
			).toHaveFocus(),
		);
	},
);

it.each([true, false])(
	"preserves focus when a refetch disables an automation with its menu open (enabled filter: %s)",
	async (filterEnabled) => {
		const user = userEvent.setup();
		let current: ChatAutomation = MockChatAutomation;
		server.use(
			http.get(endpoint, ({ params, request }) =>
				HttpResponse.json(
					params.organizationId === MockDefaultOrganization.id &&
						(!new URL(request.url).searchParams.has("enabled") ||
							current.enabled)
						? [current]
						: [],
				),
			),
		);
		const { queryClient } = renderPage(
			true,
			{},
			{ initialFilter: filterEnabled ? "status:enabled" : "" },
		);
		await user.click(
			await screen.findByRole("button", {
				name: `More actions for ${MockChatAutomation.name}`,
			}),
		);
		await user.keyboard("{Home}");
		expect(screen.getByRole("menuitem", { name: "Run now" })).toHaveFocus();
		current = { ...MockChatAutomation, enabled: false };
		await act(async () => {
			await queryClient.invalidateQueries({
				queryKey: chatAutomationsKey(
					MockDefaultOrganization.id,
					filterEnabled
						? {
								enabled: true,
							}
						: {},
				),
				exact: true,
			});
		});
		await waitFor(() =>
			expect(
				filterEnabled
					? screen.getByRole("region", { name: "Automations" })
					: screen.getByRole("menuitem", {
							name: "Run now",
							description: "Enable this automation first.",
						}),
			).toHaveFocus(),
		);
	},
);

it("redirects without requesting lists when the experiment is off", async () => {
	const requests: string[] = [];
	server.use(
		http.get(endpoint, ({ params }) => {
			requests.push(String(params.organizationId));
			return HttpResponse.json([]);
		}),
	);
	const { router } = renderPage(false);
	await waitFor(() => expect(router.state.location.pathname).toBe("/agents"));
	expect(requests).toEqual([]);
});
