import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { Link } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import {
	chatAutomationKey,
	chatAutomationPermissionKey,
	chatAutomationsKey,
} from "#/api/queries/chatAutomations";
import {
	chatListFamilyKey,
	organizationChatModelsKey,
} from "#/api/queries/chats";
import type {
	AuthorizationRequest,
	Chat,
	CreateChatAutomationRequest,
	OrganizationChatModelsResponse,
	UpdateChatAutomationRequest,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import {
	MockChat,
	MockChatAutomation,
	MockEventChatAutomation,
	MockNewChatAutomation,
} from "#/testHelpers/chatEntities";
import {
	MockChatModelProviderDescriptor,
	MockDefaultChatModel,
	MockPersonalReasoningChatModel,
} from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockChatProject,
	MockDefaultOrganization,
	MockEntitlements,
	MockOrganization2,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import AgentEditAutomationPage from "../AgentEditAutomationPage";
import { buildAgentAutomationEditPath } from "../utils/navigation";
import AgentCreateAutomationPage from "./AgentCreateAutomationPage";

vi.mock("../components/AgentPageHeader", () => ({
	AgentPageHeader: () => <Link to="/agents/automations">Automations</Link>,
}));

const endpoint =
	"/api/experimental/organizations/:organizationId/chats/automations";
const modelsEndpoint = "/api/v2/organizations/:organizationId/chats/models";
const MockReasoningModel = {
	...MockPersonalReasoningChatModel,
	organization_id: MockDefaultOrganization.id,
};
const MockSecondModel = {
	...MockDefaultChatModel,
	id: "second-org-model",
	organization_id: MockOrganization2.id,
	display_name: "Second organization model",
};
const MockOwnedChat: Chat = {
	...MockChat,
	organization_id: MockDefaultOrganization.id,
	title: "Release preparation",
};
const MockSecondChat: Chat = {
	...MockOwnedChat,
	id: "second-org-chat",
	organization_id: MockOrganization2.id,
};
const mockModelCatalog: OrganizationChatModelsResponse = {
	models: [MockReasoningModel, MockDefaultChatModel],
	providers: [MockChatModelProviderDescriptor],
	unsupported_providers: [],
};

const renderPage = ({ enabled = true, search = "" } = {}) =>
	renderWithAuth(<AgentCreateAutomationPage />, {
		path: "/agents/automations/new",
		route: `/agents/automations/new${search}`,
		extraRoutes: [
			{
				path: "/agents/automations/:organizationId/:automationId/edit",
				element: <AgentEditAutomationPage />,
			},
			{
				path: "/agents/automations",
				element: <Link to="/agents/automations/new">Create automation</Link>,
			},
			{ path: "/agents", element: <div /> },
		],
		mockAuthProviders: {
			DashboardProvider: ({ children }) => (
				<DashboardContext.Provider
					value={{
						entitlements: MockEntitlements,
						experiments: enabled ? ["chat-automations"] : [],
						appearance: MockAppearanceConfig,
						buildInfo: MockBuildInfo,
						organizations: [MockDefaultOrganization, MockOrganization2],
						showOrganizations: true,
						canViewOrganizationSettings: false,
					}}
				>
					{children}
				</DashboardContext.Provider>
			),
		},
	});

const select = async (
	user: ReturnType<typeof userEvent.setup>,
	label: string,
	option: string | RegExp,
) => {
	await user.click(screen.getByLabelText(new RegExp(`^${label}\\b`)));
	if (label === "Time zone" && typeof option === "string") {
		await user.click(
			screen.getByRole("combobox", { name: "Search time zone" }),
		);
		await user.paste(option);
	}
	await user.click(await screen.findByRole("option", { name: option }));
};
const fillDetails = async (user: ReturnType<typeof userEvent.setup>) => {
	await user.click(await screen.findByRole("textbox", { name: /^Name\b/ }));
	await user.paste("Daily report");
	await user.click(screen.getByRole("textbox", { name: /^Prompt\b/ }));
	await user.paste("Summarize changes.");
};
const chooseModel = (user: ReturnType<typeof userEvent.setup>) =>
	select(user, "Model", /^GPT-5\b/);
const submit = (user: ReturnType<typeof userEvent.setup>) =>
	user.click(screen.getByRole("button", { name: "Create automation" }));

beforeEach(() => {
	server.use(
		http.post<never, AuthorizationRequest>(
			"/api/v2/authcheck",
			async ({ request }) => {
				const { checks } = await request.clone().json();
				if (
					!Object.values(checks).some(
						(check) => check.object.resource_type === "chat_automation",
					)
				)
					return;
				return HttpResponse.json(
					Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
				);
			},
		),
		http.get(`${endpoint}/:automationId`, () =>
			HttpResponse.json(MockNewChatAutomation),
		),
		http.get(modelsEndpoint, ({ params }) =>
			HttpResponse.json<OrganizationChatModelsResponse>({
				...mockModelCatalog,
				models:
					params.organizationId === MockDefaultOrganization.id
						? mockModelCatalog.models
						: [MockSecondModel],
			}),
		),
		http.get("/api/experimental/chats/projects", () =>
			HttpResponse.json([MockChatProject]),
		),
		http.get("/api/v2/chats", () =>
			HttpResponse.json([MockOwnedChat, MockSecondChat]),
		),
	);
});
afterEach(() => vi.restoreAllMocks());

it("creates a fully configured schedule and invalidates only its organization's list", async () => {
	const user = userEvent.setup();
	const requests: {
		organizationId: string;
		req: CreateChatAutomationRequest;
	}[] = [];
	server.use(
		http.post<{ organizationId: string }, CreateChatAutomationRequest>(
			endpoint,
			async ({ params, request }) => {
				requests.push({
					organizationId: params.organizationId,
					req: await request.json(),
				});
				return HttpResponse.json(MockNewChatAutomation, { status: 201 });
			},
		),
	);
	const { router, queryClient } = renderPage({ search: "?archived=archived" });
	await waitFor(() =>
		expect(
			screen.getByRole("region", { name: "Create automation" }),
		).toHaveFocus(),
	);
	for (const organization of [MockDefaultOrganization, MockOrganization2]) {
		queryClient.setQueryDefaults(chatAutomationsKey(organization.id), {
			gcTime: Number.POSITIVE_INFINITY,
		});
		queryClient.setQueryData(chatAutomationsKey(organization.id), []);
	}
	const otherDetail = chatAutomationKey(
		MockDefaultOrganization.id,
		MockChatAutomation.id,
	);
	queryClient.setQueryDefaults(otherDetail, {
		gcTime: Number.POSITIVE_INFINITY,
	});
	queryClient.setQueryData(otherDetail, MockChatAutomation);
	const name = "🛠".repeat(128);
	await user.click(await screen.findByRole("textbox", { name: /^Name\b/ }));
	await user.paste(` ${name} `);
	await user.click(screen.getByRole("textbox", { name: /^Prompt\b/ }));
	await user.paste("  Preserve prompt spacing.\n");
	await user.clear(screen.getByRole("textbox", { name: /^Cron schedule\b/ }));
	await user.paste("30 8 * * 1");
	await select(user, "Time zone", "America/New_York");
	await chooseModel(user);
	await select(user, "Project", MockChatProject.name);
	await submit(user);
	await waitFor(() =>
		expect(requests).toEqual([
			{
				organizationId: MockDefaultOrganization.id,
				req: {
					name,
					prompt: "  Preserve prompt spacing.\n",
					target_mode: "new_chat",
					schedule_cron: "30 8 * * 1",
					schedule_time_zone: "America/New_York",
					new_chat_model_config_id: MockReasoningModel.id,
					project_id: MockChatProject.id,
				},
			},
		]),
	);
	await waitFor(() =>
		expect(
			queryClient.getQueryState(chatAutomationsKey(MockDefaultOrganization.id))
				?.isInvalidated,
		).toBe(true),
	);
	expect(
		queryClient.getQueryState(chatAutomationsKey(MockOrganization2.id))
			?.isInvalidated,
	).toBe(false);
	await waitFor(() =>
		expect(router.state.location.pathname).toBe(
			`/agents/automations/${MockNewChatAutomation.organization_id}/${MockNewChatAutomation.id}/edit`,
		),
	);
	expect(queryClient.getQueryState(otherDetail)?.isInvalidated).toBe(false);
	expect(router.state.location.search).toBe("?archived=archived");
	expect(router.state.historyAction).toBe("REPLACE");
	await waitFor(() =>
		expect(
			screen.getByRole("heading", { name: MockNewChatAutomation.name }),
		).toHaveFocus(),
	);
}, 10_000);

it.each(["existing_chat", "new_chat"] as const)(
	"sends only applicable fields after switching to %s",
	async (target) => {
		const user = userEvent.setup();
		const requests: CreateChatAutomationRequest[] = [];
		server.use(
			http.post<{ organizationId: string }, CreateChatAutomationRequest>(
				endpoint,
				async ({ request }) => {
					requests.push(await request.json());
					return HttpResponse.json(
						target === "new_chat" ? MockNewChatAutomation : MockChatAutomation,
						{ status: 201 },
					);
				},
			),
		);
		renderPage();
		await fillDetails(user);
		await chooseModel(user);
		await select(user, "Project", MockChatProject.name);
		await select(user, "Target mode", "Use an existing chat");
		await select(user, "Existing chat", MockOwnedChat.title);
		if (target === "new_chat") {
			await select(user, "Target mode", "Start a new chat");
			await select(user, "Project", "None");
		}
		await submit(user);
		await waitFor(() =>
			expect(requests).toEqual([
				{
					name: "Daily report",
					prompt: "Summarize changes.",
					target_mode: target,
					schedule_cron: "0 9 * * 1-5",
					schedule_time_zone: "UTC",
					...(target === "new_chat"
						? { new_chat_model_config_id: MockReasoningModel.id }
						: { target_chat_id: MockOwnedChat.id }),
				},
			]),
		);
	},
	10_000,
);

it("clears organization-scoped selections without discarding the automation draft", async () => {
	const user = userEvent.setup();
	const requests: {
		organizationId: string;
		req: CreateChatAutomationRequest;
	}[] = [];
	server.use(
		http.post<{ organizationId: string }, CreateChatAutomationRequest>(
			endpoint,
			async ({ params, request }) => {
				requests.push({
					organizationId: params.organizationId,
					req: await request.json(),
				});
				return HttpResponse.json(MockNewChatAutomation, { status: 201 });
			},
		),
	);
	renderPage();
	await fillDetails(user);
	await chooseModel(user);
	await select(user, "Project", MockChatProject.name);
	await select(user, "Target mode", "Use an existing chat");
	await select(user, "Existing chat", MockOwnedChat.title);
	await user.click(screen.getByRole("combobox", { name: "Organization *" }));
	await user.click(
		await screen.findByRole("option", {
			name: new RegExp(MockOrganization2.display_name),
		}),
	);
	expect(
		screen.getByRole("button", { name: "Create automation" }),
	).toBeDisabled();
	expect(requests).toEqual([]);
	await select(user, "Target mode", "Start a new chat");
	expect(
		screen.getByRole("button", { name: "Create automation" }),
	).toBeDisabled();
	expect(requests).toEqual([]);
	await select(user, "Model", /^Second organization model/);
	await submit(user);
	await waitFor(() =>
		expect(requests).toEqual([
			{
				organizationId: MockOrganization2.id,
				req: {
					name: "Daily report",
					prompt: "Summarize changes.",
					target_mode: "new_chat",
					schedule_cron: "0 9 * * 1-5",
					schedule_time_zone: "UTC",
					new_chat_model_config_id: MockSecondModel.id,
				},
			},
		]),
	);
}, 10_000);

it("retries a failed catalog and preserves edits through a background refetch", async () => {
	const user = userEvent.setup();
	let modelRequests = 0;
	const modelRetry = createDeferred<undefined>();
	const requests: CreateChatAutomationRequest[] = [];
	server.use(
		http.get(modelsEndpoint, async () => {
			modelRequests++;
			if (modelRequests === 1) {
				return HttpResponse.json(
					{ message: "Models unavailable" },
					{ status: 503 },
				);
			}
			await modelRetry.promise;
			return HttpResponse.json(mockModelCatalog);
		}),
		http.post<{ organizationId: string }, CreateChatAutomationRequest>(
			endpoint,
			async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json(MockNewChatAutomation, { status: 201 });
			},
		),
	);
	const { queryClient } = renderPage();
	await fillDetails(user);
	const retry = await screen.findByRole("button", {
		name: "Retry loading models",
	});
	act(() => retry.focus());
	try {
		await user.keyboard("{Enter}");
		expect(
			screen.getByRole("region", { name: "Create automation" }),
		).toHaveFocus();
	} finally {
		modelRetry.resolve(undefined);
	}
	await waitFor(() =>
		expect(
			queryClient.getQueryState(
				organizationChatModelsKey(MockDefaultOrganization.id),
			)?.status,
		).toBe("success"),
	);
	expect(
		screen.getByRole("region", { name: "Create automation" }),
	).toHaveFocus();
	await chooseModel(user);
	await select(user, "Model", /^gpt-5\b/);
	await act(() =>
		queryClient.invalidateQueries({
			queryKey: organizationChatModelsKey(MockDefaultOrganization.id),
		}),
	);
	await submit(user);
	await waitFor(() =>
		expect(requests).toEqual([
			{
				name: "Daily report",
				prompt: "Summarize changes.",
				target_mode: "new_chat",
				schedule_cron: "0 9 * * 1-5",
				schedule_time_zone: "UTC",
				new_chat_model_config_id: MockDefaultChatModel.id,
			},
		]),
	);
	expect(modelRequests).toBe(3);
});

it.each([
	{
		invalidInput: "more than 131,072 UTF-8 bytes",
		prompt: `${"🙂".repeat(32_768)}a`,
		correctedPrompt: "🙂".repeat(32_768),
	},
	{
		invalidInput: "null characters",
		prompt: "Review\0updates.",
		correctedPrompt: "Review updates.",
	},
])(
	"rejects prompts with $invalidInput and submits the corrected prompt",
	async ({ prompt, correctedPrompt }) => {
		const user = userEvent.setup();
		const requests: CreateChatAutomationRequest[] = [];
		server.use(
			http.post<{ organizationId: string }, CreateChatAutomationRequest>(
				endpoint,
				async ({ request }) => {
					requests.push(await request.json());
					return HttpResponse.json(MockNewChatAutomation, { status: 201 });
				},
			),
		);
		renderPage();
		await fillDetails(user);
		await user.clear(screen.getByRole("textbox", { name: /^Prompt\b/ }));
		await user.paste(prompt);
		await chooseModel(user);
		expect(
			screen.getByRole("button", { name: "Create automation" }),
		).toBeDisabled();
		expect(requests).toEqual([]);
		await user.clear(screen.getByRole("textbox", { name: /^Prompt\b/ }));
		await user.paste(correctedPrompt);
		await submit(user);
		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0].prompt).toBe(correctedPrompt);
	},
);

it("focuses validation errors and retries with the corrected draft", async () => {
	const user = userEvent.setup();
	const requests: CreateChatAutomationRequest[] = [];
	server.use(
		http.post<{ organizationId: string }, CreateChatAutomationRequest>(
			endpoint,
			async ({ request }) => {
				requests.push(await request.json());
				return requests.length === 1
					? HttpResponse.json(
							{
								message: "Invalid automation",
								validations: [
									{
										field: "schedule_cron",
										detail: "Runs must be at least five minutes apart.",
									},
								],
							},
							{ status: 400 },
						)
					: HttpResponse.json(MockNewChatAutomation, { status: 201 });
			},
		),
	);
	renderPage();
	await fillDetails(user);
	await chooseModel(user);
	const name = screen.getByRole("textbox", { name: /^Name/ });
	const cron = screen.getByRole("textbox", { name: /^Cron schedule/ });
	const create = screen.getByRole("button", { name: "Create automation" });
	await user.clear(name);
	await user.paste(" ");
	await user.click(create);
	expect(create).toBeDisabled();
	expect(requests).toEqual([]);
	await user.clear(name);
	await user.paste("Daily report");
	await waitFor(() => expect(create).toBeEnabled());
	await user.clear(cron);
	await user.paste("bad bad bad bad bad");
	await user.click(create);
	expect(create).toBeDisabled();
	expect(requests).toEqual([]);
	await user.clear(cron);
	await user.paste("* * * * *");
	await user.click(screen.getByText("Trigger"));
	await submit(user);
	await waitFor(() =>
		expect(
			screen.getByRole("textbox", { name: /^Cron schedule\b/ }),
		).toHaveFocus(),
	);
	await user.clear(screen.getByRole("textbox", { name: /^Cron schedule\b/ }));
	await user.paste("*/5 * * * *");
	await submit(user);
	await waitFor(() => expect(requests).toHaveLength(2));
	expect(requests[1]).toEqual({ ...requests[0], schedule_cron: "*/5 * * * *" });
});

it("prevents duplicate creation and navigation while a request is pending", async () => {
	const user = userEvent.setup();
	const response = createDeferred<undefined>();
	const requests: CreateChatAutomationRequest[] = [];
	server.use(
		http.post<{ organizationId: string }, CreateChatAutomationRequest>(
			endpoint,
			async ({ request }) => {
				requests.push(await request.json());
				await response.promise;
				return HttpResponse.json(MockNewChatAutomation, { status: 201 });
			},
		),
	);
	try {
		const { router } = renderPage();
		await fillDetails(user);
		await chooseModel(user);
		await user.dblClick(
			screen.getByRole("button", { name: "Create automation" }),
		);
		await waitFor(() => expect(requests).toHaveLength(1));
		await user.click(screen.getByRole("button", { name: "Cancel" }));
		await user.click(screen.getByRole("link", { name: "Back to automations" }));
		const dialog = await screen.findByRole("dialog", {
			name: "Creating automation",
		});
		await user.click(within(dialog).getByRole("button", { name: "Leave" }));
		expect(router.state.location.pathname).toBe("/agents/automations/new");
		await user.click(within(dialog).getByRole("button", { name: "Stay" }));
		await waitFor(() =>
			expect(
				screen.getByRole("link", { name: "Back to automations" }),
			).toHaveFocus(),
		);
		expect(requests).toHaveLength(1);
		response.resolve(undefined);
		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/agents/automations/${MockNewChatAutomation.organization_id}/${MockNewChatAutomation.id}/edit`,
			),
		);
	} finally {
		response.resolve(undefined);
	}
});

it("warns before discarding a draft and restores focus when staying", async () => {
	const user = userEvent.setup();
	const { router } = renderPage({ search: "?archived=archived" });
	await fillDetails(user);
	await user.click(screen.getByRole("button", { name: "Cancel" }));
	const dialog = within(
		await screen.findByRole("dialog", { name: "Unsaved changes" }),
	);
	await user.click(dialog.getByRole("button", { name: "Stay" }));
	expect(router.state.location.pathname).toBe("/agents/automations/new");
	await waitFor(() =>
		expect(screen.getByRole("button", { name: "Cancel" })).toHaveFocus(),
	);
	await user.click(screen.getByRole("button", { name: "Cancel" }));
	await user.click(
		within(
			await screen.findByRole("dialog", { name: "Unsaved changes" }),
		).getByRole("button", { name: "Leave" }),
	);
	await waitFor(() =>
		expect(router.state.location.pathname).toBe("/agents/automations"),
	);
	expect(router.state.location.search).toBe("?archived=archived");
});

it("loads later chat pages and selects only an owned active root chat in the selected organization", async () => {
	const user = userEvent.setup();
	const chatRequests: URLSearchParams[] = [];
	let failNextPage = true;
	const requests: CreateChatAutomationRequest[] = [];
	server.use(
		http.get("/api/v2/chats", ({ request }) => {
			const params = new URL(request.url).searchParams;
			chatRequests.push(params);
			if (params.get("offset") !== "0" && failNextPage) {
				return HttpResponse.json(
					{ message: "Could not load chats." },
					{ status: 503 },
				);
			}
			const limit = Number(params.get("limit"));
			return HttpResponse.json(
				params.get("offset") === "0"
					? Array.from({ length: limit }, (_, index) => ({
							...MockSecondChat,
							id: `other-org-${index}`,
						}))
					: [
							{ ...MockOwnedChat, id: "other-owner", owner_id: "someone-else" },
							{ ...MockOwnedChat, id: "child", parent_chat_id: "parent" },
							{ ...MockOwnedChat, id: "archived", archived: true },
							MockOwnedChat,
						],
			);
		}),
		http.post<{ organizationId: string }, CreateChatAutomationRequest>(
			endpoint,
			async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json(MockNewChatAutomation, { status: 201 });
			},
		),
	);
	const { queryClient } = renderPage();
	queryClient.setQueryDefaults(chatListFamilyKey, { retryDelay: 0 });
	await fillDetails(user);
	await select(user, "Target mode", "Use an existing chat");
	await waitFor(() => expect(chatRequests).toHaveLength(1));
	await user.click(screen.getByRole("button", { name: /^Existing chat\b/ }));
	await user.tab();
	expect(screen.getByRole("button", { name: "Load more chats" })).toHaveFocus();
	await user.keyboard("{Enter}");
	await user.keyboard("{Escape}");
	const retry = await screen.findByRole("button", {
		name: "Retry loading chats",
	});
	failNextPage = false;
	await user.click(retry);
	await user.click(screen.getByRole("button", { name: /^Existing chat/ }));
	await user.click(
		await screen.findByRole("option", { name: MockOwnedChat.title }),
	);
	await submit(user);
	await waitFor(() =>
		expect(requests).toEqual([
			{
				name: "Daily report",
				prompt: "Summarize changes.",
				target_mode: "existing_chat",
				schedule_cron: "0 9 * * 1-5",
				schedule_time_zone: "UTC",
				target_chat_id: MockOwnedChat.id,
			},
		]),
	);
	expect(
		chatRequests.filter((params) => params.get("offset") === "0"),
	).toHaveLength(1);
	expect(chatRequests.at(-1)?.get("offset")).toBe("50");
	expect(chatRequests[0].get("q")).toBe("archived:false source:created_by_me");
});

it("redirects without loading resources when the experiment is off", async () => {
	const requested = vi.fn();
	server.use(
		http.get(modelsEndpoint, () => {
			requested();
			return HttpResponse.json(mockModelCatalog);
		}),
		http.get("/api/experimental/chats/projects", () => {
			requested();
			return HttpResponse.json([]);
		}),
		http.get("/api/v2/chats", () => {
			requested();
			return HttpResponse.json([]);
		}),
	);
	const { router } = renderPage({ enabled: false });
	await waitFor(() => expect(router.state.location.pathname).toBe("/agents"));
	expect(requested).not.toHaveBeenCalled();
});

it("opens the created automation and disables it", async () => {
	const user = userEvent.setup();
	const path = `/api/experimental/organizations/${MockChatAutomation.organization_id}/chats/automations/${MockChatAutomation.id}`;
	let automation = MockChatAutomation;
	const patch = createDeferred<undefined>();
	const staleRead = createDeferred<undefined>();
	const started = createDeferred<undefined>();
	let holdRead = false;
	let body: unknown;
	const detailKey = chatAutomationKey(
		automation.organization_id,
		automation.id,
	);
	server.use(
		http.post(endpoint, () => HttpResponse.json(automation, { status: 201 })),
		http.get(path, async () => {
			const snapshot = automation;
			if (holdRead) {
				started.resolve(undefined);
				await staleRead.promise;
			}
			return HttpResponse.json(snapshot);
		}),
		http.patch(path, async ({ request }) => {
			body = await request.json();
			await patch.promise;
			automation = { ...automation, enabled: false };
			return HttpResponse.json(automation);
		}),
	);
	const { queryClient, router } = renderPage({ search: "?archived=archived" });
	await fillDetails(user);
	expect(document.title).toBe("Create automation - Agents - Coder");
	await chooseModel(user);
	await submit(user);
	const toggle = await screen.findByRole("switch", { name: "Enable" });
	expect(screen.getByRole("textbox", { name: /^Name/ })).toHaveValue(
		automation.name,
	);
	expect(screen.getByRole("textbox", { name: /^Prompt/ })).toHaveValue(
		automation.prompt,
	);

	const save = screen.getByRole("button", { name: "Save changes" });
	expect(save).toBeDisabled();
	await waitFor(() => expect(toggle).toBeEnabled());
	await user.click(toggle);
	expect(save).toBeEnabled();
	automation = { ...automation, name: "Renamed elsewhere" };
	await act(() => queryClient.invalidateQueries({ queryKey: detailKey }));
	await waitFor(() =>
		expect(screen.getByRole("textbox", { name: /^Name/ })).toHaveValue(
			automation.name,
		),
	);
	expect(document.title).toBe("Renamed elsewhere - Agents - Coder");
	expect(toggle).not.toBeChecked();
	await user.click(screen.getByRole("link", { name: "Back to automations" }));
	const dialog = await screen.findByRole("dialog", {
		name: "Unsaved changes",
	});
	await user.click(within(dialog).getByRole("button", { name: "Stay" }));
	expect(toggle).not.toBeChecked();
	await user.click(toggle);
	expect(save).toBeDisabled();
	await user.click(toggle);
	expect(body).toBeUndefined();
	try {
		holdRead = true;
		const refresh = queryClient.invalidateQueries({ queryKey: detailKey });
		await started.promise;
		await user.click(save);
		await waitFor(() => expect(body).toEqual({ enabled: false }));
		await user.click(screen.getByRole("link", { name: "Back to automations" }));
		await screen.findByRole("dialog", { name: "Saving automation" });
		patch.resolve(undefined);
		await waitFor(() => expect(toggle).toBeEnabled());
		staleRead.resolve(undefined);
		await act(() => refresh);
		expect(save).toBeDisabled();
		expect(toggle).not.toBeChecked();
		expect(queryClient.getQueryData(detailKey)).toEqual(automation);
		await user.click(screen.getByRole("link", { name: "Back to automations" }));
		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/agents/automations"),
		);
		expect(router.state.location.search).toBe("?archived=archived");
	} finally {
		patch.resolve(undefined);
		staleRead.resolve(undefined);
	}
});

it("edits a schedule and replaces its target without resending the enabled state", async () => {
	const user = userEvent.setup();
	const requests: UpdateChatAutomationRequest[] = [];
	server.use(
		http.get(`${endpoint}/:automationId`, () =>
			HttpResponse.json(MockChatAutomation),
		),
		http.patch<never, UpdateChatAutomationRequest>(
			`${endpoint}/:automationId`,
			async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json({
					...MockNewChatAutomation,
					id: MockChatAutomation.id,
					owner_id: MockChatAutomation.owner_id,
					owner: MockChatAutomation.owner,
					name: "Weekly report",
					prompt: "Share a summary.",
					schedule_cron: "30 8 * * 1",
					schedule_time_zone: "America/New_York",
					new_chat_model_config_id: MockReasoningModel.id,
					project_id: MockChatProject.id,
					enabled: true,
				});
			},
		),
	);
	const { router, queryClient } = renderPage();
	await act(() =>
		router.navigate(buildAgentAutomationEditPath(MockChatAutomation)),
	);
	const name = await screen.findByRole("textbox", { name: /^Name/ });
	await waitFor(() =>
		expect(screen.getByRole("switch", { name: "Enable" })).toBeEnabled(),
	);
	const save = screen.getByRole("button", { name: "Save changes" });
	await user.clear(name);
	await user.paste("  Weekly ");
	act(() => {
		queryClient.setQueryData(
			chatAutomationKey(
				MockChatAutomation.organization_id,
				MockChatAutomation.id,
			),
			{ ...MockChatAutomation, prompt: "Updated elsewhere" },
		);
	});
	const prompt = screen.getByRole("textbox", { name: /^Prompt/ });
	await waitFor(() => expect(prompt).toHaveValue("Updated elsewhere"));
	await user.paste("report  ");
	await user.clear(prompt);
	await user.paste("Share a summary.");
	await user.click(screen.getByText("Trigger"));
	const cron = screen.getByRole("textbox", { name: /^Cron schedule/ });
	await user.clear(cron);
	await user.paste("bad schedule");
	await waitFor(() => expect(save).toBeDisabled());
	await user.clear(cron);
	await user.paste("30 8 * * 1");
	await select(user, "Time zone", "America/New_York");
	await user.click(screen.getByText("Target"));
	await select(user, "Target mode", "Start a new chat");
	expect(save).toBeDisabled();
	await chooseModel(user);
	await select(user, "Project", MockChatProject.name);
	await user.click(save);
	await waitFor(() =>
		expect(requests).toEqual([
			{
				name: "Weekly report",
				prompt: "Share a summary.",
				schedule_cron: "30 8 * * 1",
				schedule_time_zone: "America/New_York",
				target_mode: "new_chat",
				new_chat_model_config_id: MockReasoningModel.id,
				project_id: MockChatProject.id,
			},
		]),
	);
	await waitFor(() => expect(name).toHaveValue("Weekly report"));
	expect(save).toBeDisabled();
	expect(document.title).toBe("Weekly report - Agents - Coder");
});

it("keeps an event prompt draft on refresh and saves only the changed prompt", async () => {
	const user = userEvent.setup();
	let automation = MockEventChatAutomation;
	const requests: UpdateChatAutomationRequest[] = [];
	server.use(
		http.get(`${endpoint}/:automationId`, () => HttpResponse.json(automation)),
		http.patch<never, UpdateChatAutomationRequest>(
			`${endpoint}/:automationId`,
			async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json({ ...automation, prompt: "Check the build." });
			},
		),
	);
	const { router, queryClient } = renderPage();
	await act(() => router.navigate(buildAgentAutomationEditPath(automation)));
	const prompt = await screen.findByRole("textbox", { name: /^Prompt/ });
	await waitFor(() =>
		expect(screen.getByRole("switch", { name: "Enable" })).toBeEnabled(),
	);
	await user.clear(prompt);
	await user.paste("Check the build.");
	automation = { ...automation, name: "Changed elsewhere" };
	await act(() =>
		queryClient.invalidateQueries({
			queryKey: chatAutomationKey(automation.organization_id, automation.id),
		}),
	);
	await waitFor(() =>
		expect(screen.getByRole("textbox", { name: /^Name/ })).toHaveValue(
			automation.name,
		),
	);
	await user.click(screen.getByText("Target"));
	expect(screen.getByLabelText(/^Target mode/)).toBeDisabled();
	await user.click(screen.getByRole("button", { name: "Save changes" }));
	await waitFor(() =>
		expect(requests).toEqual([{ prompt: "Check the build." }]),
	);
});

it("retries permission checks and defaults to the organization that permits creation", async () => {
	const user = userEvent.setup();
	const created: string[] = [];
	let fail = true;
	server.use(
		http.post<never, AuthorizationRequest>(
			"/api/v2/authcheck",
			async ({ request }) => {
				const { checks } = await request.clone().json();
				const check = checks[MockOrganization2.id];
				if (!check) return;
				if (fail) {
					fail = false;
					return HttpResponse.json({ message: "Unavailable" }, { status: 503 });
				}
				return HttpResponse.json({
					[MockOrganization2.id]:
						check.action === "create" &&
						check.object.resource_type === "chat_automation" &&
						check.object.owner_id === "me" &&
						check.object.organization_id === MockOrganization2.id,
				});
			},
		),
		http.post(endpoint, ({ params }) => {
			created.push(String(params.organizationId));
			return HttpResponse.json(
				{ ...MockNewChatAutomation, organization_id: MockOrganization2.id },
				{ status: 201 },
			);
		}),
	);
	renderPage();
	await user.click(await screen.findByRole("button", { name: /Retry/i }));
	await fillDetails(user);
	await select(user, "Model", /^Second organization model/);
	await submit(user);
	await waitFor(() => expect(created).toEqual([MockOrganization2.id]));
});

it("holds unsaved changes while a manual run is in flight", async () => {
	const user = userEvent.setup();
	const run = createDeferred<undefined>();
	const started = vi.fn();
	server.use(
		http.get(`${endpoint}/:automationId`, () =>
			HttpResponse.json(MockChatAutomation),
		),
		http.post(`${endpoint}/:automationId/runs`, async () => {
			started();
			await run.promise;
			return HttpResponse.json({
				outcome: "accepted",
				reason: "",
				chat_id: MockChatAutomation.target_chat_id,
			});
		}),
	);
	const { router } = renderPage();
	await act(() =>
		router.navigate(buildAgentAutomationEditPath(MockChatAutomation)),
	);
	const toggle = await screen.findByRole("switch", { name: "Enable" });
	await waitFor(() => expect(toggle).toBeEnabled());
	await user.click(toggle);
	const save = screen.getByRole("button", { name: "Save changes" });
	expect(save).toBeEnabled();
	try {
		await user.click(
			screen.getByRole("button", { name: "Automation actions" }),
		);
		await user.click(await screen.findByRole("menuitem", { name: "Run now" }));
		await waitFor(() => expect(started).toHaveBeenCalledOnce());
		expect(save).toBeDisabled();
	} finally {
		run.resolve(undefined);
	}
	await waitFor(() => expect(save).toBeEnabled());
	expect(toggle).not.toBeChecked();
});

it.each([204, 404])(
	"returns to the filtered list after deleting an automation with unsaved changes when the server returns %s",
	async (status) => {
		const user = userEvent.setup();
		const deleted: string[] = [];
		const errorToast = vi
			.spyOn(toast, "error")
			.mockImplementation(() => "error");
		server.use(
			http.delete(`${endpoint}/:automationId`, ({ params }) => {
				deleted.push(`${params.organizationId}/${params.automationId}`);
				return status === 404
					? HttpResponse.json(
							{
								message:
									"Resource not found or you do not have access to this resource",
							},
							{ status },
						)
					: new HttpResponse(null, { status });
			}),
		);
		const { router } = renderPage();
		await act(() =>
			router.navigate({
				pathname: buildAgentAutomationEditPath(MockNewChatAutomation),
				search: "?archived=archived",
			}),
		);
		const toggle = await screen.findByRole("switch", { name: "Enable" });
		await waitFor(() => expect(toggle).toBeEnabled());
		await user.click(toggle);
		const actions = screen.getByRole("button", { name: "Automation actions" });
		await user.click(actions);
		await user.click(await screen.findByRole("menuitem", { name: "Delete…" }));
		await user.click(
			await screen.findByRole("textbox", {
				name: "Name of the automation to delete",
			}),
		);
		await user.paste(MockNewChatAutomation.name);
		await user.click(screen.getByRole("button", { name: "Delete" }));
		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/agents/automations"),
		);
		expect(router.state.location.search).toBe("?archived=archived");
		expect(router.state.historyAction).toBe("REPLACE");
		expect(deleted).toEqual([
			`${MockNewChatAutomation.organization_id}/${MockNewChatAutomation.id}`,
		]);
		expect(errorToast).not.toHaveBeenCalled();
	},
);

it("retries a failed editor load and keeps it read-only without update permission", async () => {
	const user = userEvent.setup();
	const patch = vi.fn();
	let detailRequests = 0;
	const detailRetry = createDeferred<undefined>();
	server.use(
		http.get(`${endpoint}/:automationId`, async () => {
			detailRequests++;
			if (detailRequests === 1) {
				return HttpResponse.json({ message: "Unavailable" }, { status: 503 });
			}
			await detailRetry.promise;
			return HttpResponse.json(MockNewChatAutomation);
		}),
		http.post<never, AuthorizationRequest>(
			"/api/v2/authcheck",
			async ({ request }) => {
				const { checks } = await request.clone().json();
				if (
					checks[chatAutomationPermissionKey(MockNewChatAutomation, "update")]
				)
					return HttpResponse.json({});
			},
		),
		http.patch(`${endpoint}/:automationId`, () => {
			patch();
			return HttpResponse.json(MockNewChatAutomation);
		}),
	);
	const { router } = renderPage();
	await act(() =>
		router.navigate(buildAgentAutomationEditPath(MockNewChatAutomation)),
	);
	const retry = await screen.findByRole("button", { name: "Retry" });
	act(() => retry.focus());
	try {
		await user.keyboard("{Enter}");
		expect(
			screen.getByRole("region", { name: "Edit automation" }),
		).toHaveFocus();
	} finally {
		detailRetry.resolve(undefined);
	}
	await screen.findByText(
		"You do not have permission to update this automation.",
	);
	expect(
		screen.getByRole("heading", { name: MockNewChatAutomation.name }),
	).toHaveFocus();
	const toggle = screen.getByRole("switch", { name: "Enable" });
	await user.click(toggle);
	await user.click(screen.getByRole("button", { name: "Save changes" }));
	expect(toggle).toBeDisabled();
	expect(patch).not.toHaveBeenCalled();
});

it("reconciles a lost save response and follows later changes without restoring the old draft", async () => {
	const user = userEvent.setup();
	let automation = MockNewChatAutomation;
	server.use(
		http.get(`${endpoint}/:automationId`, () => HttpResponse.json(automation)),
		http.patch<never, UpdateChatAutomationRequest>(
			`${endpoint}/:automationId`,
			async ({ request }) => {
				automation = { ...automation, ...(await request.json()) };
				return HttpResponse.error();
			},
		),
	);
	const { router, queryClient } = renderPage();
	await act(() => router.navigate(buildAgentAutomationEditPath(automation)));
	const toggle = await screen.findByRole("switch", { name: "Enable" });
	await waitFor(() => expect(toggle).toBeEnabled());
	await user.click(toggle);
	const save = screen.getByRole("button", { name: "Save changes" });
	await user.click(save);
	const queryKey = chatAutomationKey(automation.organization_id, automation.id);
	await waitFor(() =>
		expect(queryClient.getQueryData(queryKey)).toEqual({
			...MockNewChatAutomation,
			enabled: true,
		}),
	);
	await waitFor(() => expect(toggle).toBeEnabled());
	expect(save).toBeDisabled();
	automation = MockNewChatAutomation;
	await act(() => queryClient.invalidateQueries({ queryKey }));
	await waitFor(() => expect(toggle).not.toBeChecked());
	expect(save).toBeDisabled();
	await user.click(screen.getByRole("button", { name: "Cancel" }));
	await waitFor(() =>
		expect(router.state.location.pathname).toBe("/agents/automations"),
	);
});
