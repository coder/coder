import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { API } from "#/api/api";
import type {
	CreateFoundationPlanRequest,
	FoundationBuild,
} from "#/api/typesGenerated";
import FoundationLayout from "#/pages/FoundationPage/FoundationLayout";
import { MockOrganization } from "#/testHelpers/entities";
import {
	foundationRoutePath,
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationDestroyPlanBuild,
	MockFoundationPermissions,
	MockFoundationPlanBuild,
	MockFoundationPlanLogs,
	MockFoundationRunningPlanBuild,
	MockFoundationVersion,
} from "#/testHelpers/foundations";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import {
	createMockWebSocket,
	type MockWebSocketServer,
} from "#/testHelpers/websockets";
import { OneWayWebSocket } from "#/utils/OneWayWebSocket";
import FoundationBuildPage from "./FoundationBuildPage";

const renderPage = (
	builds: readonly FoundationBuild[],
	{
		foundationSegment = MockFoundation.name,
	}: { foundationSegment?: string } = {},
) => {
	let buildReads = 0;
	server.use(
		http.get(foundationRoutePath, () => HttpResponse.json(MockFoundation)),
		http.post("/api/v2/authcheck", () =>
			HttpResponse.json(MockFoundationPermissions),
		),
		http.get(`${foundationRoutePath}/versions/:version`, () =>
			HttpResponse.json(MockFoundationVersion),
		),
		http.get(`${foundationRoutePath}/builds`, () => HttpResponse.json([])),
		http.get(`${foundationRoutePath}/builds/:build`, () => {
			const build = builds[Math.min(buildReads, builds.length - 1)];
			buildReads++;
			return HttpResponse.json(build);
		}),
	);
	const { router } = renderWithAuth(<FoundationLayout />, {
		route: `/foundations/${MockOrganization.name}/${foundationSegment}/builds/${MockFoundationPlanBuild.build_number}`,
		path: "/foundations/:organization/:foundation",
		children: [
			{ path: "builds/:buildNumber", element: <FoundationBuildPage /> },
		],
	});
	return { router, buildReads: () => buildReads };
};

describe("FoundationBuildPage", () => {
	beforeEach(() => {
		vi.spyOn(API.experimental, "watchFoundationBuildLogs").mockImplementation(
			() =>
				new OneWayWebSocket({
					apiRoute: "/api/experimental/logs",
					websocketInit: (url, protocol) =>
						createMockWebSocket(url, protocol)[0],
				}),
		);
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	it("cancels the build", async () => {
		const cancel = vi
			.spyOn(API.experimental, "cancelFoundationBuild")
			.mockResolvedValue({ message: "" });
		const user = userEvent.setup();
		renderPage([MockFoundationRunningPlanBuild]);

		await user.click(await screen.findByRole("button", { name: "Cancel" }));

		await waitFor(() =>
			expect(cancel).toHaveBeenCalledWith(
				MockOrganization.name,
				MockFoundation.name,
				MockFoundationRunningPlanBuild.id,
				undefined,
			),
		);
	});

	it("force cancels the build once confirmed", async () => {
		const cancel = vi
			.spyOn(API.experimental, "cancelFoundationBuild")
			.mockResolvedValue({ message: "" });
		const user = userEvent.setup();
		renderPage([MockFoundationRunningPlanBuild]);

		await user.click(
			await screen.findByRole("button", { name: "Force cancel" }),
		);
		expect(cancel).not.toHaveBeenCalled();
		await user.click(
			within(screen.getByRole("dialog")).getByRole("button", {
				name: "Force cancel",
			}),
		);

		await waitFor(() =>
			expect(cancel).toHaveBeenCalledWith(
				MockOrganization.name,
				MockFoundation.name,
				MockFoundationRunningPlanBuild.id,
				{ force: true },
			),
		);
	});

	it("reads an active build again on an interval until it finishes", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		const { buildReads } = renderPage([
			MockFoundationRunningPlanBuild,
			MockFoundationPlanBuild,
		]);

		await waitFor(() => expect(buildReads()).toBe(1));
		await vi.advanceTimersByTimeAsync(5_000);
		await waitFor(() => expect(buildReads()).toBe(2));

		await vi.advanceTimersByTimeAsync(15_000);
		expect(buildReads()).toBe(2);
	});

	it.each<[string, FoundationBuild, CreateFoundationPlanRequest]>([
		[
			"a plan of its version",
			MockFoundationPlanBuild,
			{
				plan_mode: "normal",
				version_id: MockFoundationPlanBuild.foundation_version_id,
			},
		],
		[
			"a destroy plan with no version",
			{ ...MockFoundationPlanBuild, plan_mode: "destroy" },
			{ plan_mode: "destroy" },
		],
	])("starts %s again and goes to the new plan", async (_, plan, expected) => {
		const requests: unknown[] = [];
		const user = userEvent.setup();
		const { router } = renderPage([plan]);
		server.use(
			http.post(`${foundationRoutePath}/plan`, async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json(
					{ ...plan, id: "test-foundation-build-23", build_number: 23 },
					{ status: 201 },
				);
			}),
		);

		await user.click(await screen.findByRole("button", { name: "Plan again" }));

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${MockOrganization.name}/${MockFoundation.name}/builds/23`,
			),
		);
		expect(requests).toEqual([expected]);
	});

	it("applies the plan and goes to the new build's page", async () => {
		const requests: unknown[] = [];
		const user = userEvent.setup();
		const { router } = renderPage([MockFoundationPlanBuild]);
		server.use(
			http.post(`${foundationRoutePath}/apply`, async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json(
					{ ...MockFoundationApplyBuild, build_number: 15 },
					{ status: 201 },
				);
			}),
		);

		await user.click(
			await screen.findByRole("button", { name: "Apply this plan" }),
		);
		await user.click(
			within(screen.getByRole("dialog")).getByRole("button", { name: "Apply" }),
		);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${MockOrganization.name}/${MockFoundation.name}/builds/15`,
			),
		);
		expect(requests).toEqual([{ plan_build_id: MockFoundationPlanBuild.id }]);
	});

	it("stays on the plan after a refusal, reads it again, and sends no second request", async () => {
		let applyRequests = 0;
		let readsAtRefusal: number | undefined;
		const user = userEvent.setup();
		const { router, buildReads } = renderPage([MockFoundationPlanBuild]);
		server.use(
			http.post(`${foundationRoutePath}/apply`, () => {
				applyRequests++;
				readsAtRefusal = buildReads();
				return HttpResponse.json(
					{ message: "The plan is stale." },
					{ status: 409 },
				);
			}),
		);
		const planPath = `/foundations/${MockOrganization.name}/${MockFoundation.name}/builds/${MockFoundationPlanBuild.build_number}`;

		await user.click(
			await screen.findByRole("button", { name: "Apply this plan" }),
		);
		await user.click(
			within(screen.getByRole("dialog")).getByRole("button", { name: "Apply" }),
		);

		await waitFor(() =>
			expect(buildReads()).toBeGreaterThan(
				readsAtRefusal ?? Number.POSITIVE_INFINITY,
			),
		);
		expect(applyRequests).toBe(1);
		expect(router.state.location.pathname).toBe(planPath);
		expect(
			within(screen.getByRole("dialog")).getByRole("button", { name: "Apply" }),
		).toBeEnabled();
	});

	it("destroys once the foundation's name is typed, also on a URL by the foundation's ID", async () => {
		const requests: unknown[] = [];
		const user = userEvent.setup();
		renderPage([MockFoundationDestroyPlanBuild], {
			foundationSegment: MockFoundation.id,
		});
		server.use(
			http.post(`${foundationRoutePath}/destroy`, async ({ request }) => {
				requests.push(await request.json());
				return HttpResponse.json(
					{ ...MockFoundationApplyBuild, action: "destroy", build_number: 15 },
					{ status: 201 },
				);
			}),
		);

		await user.click(await screen.findByRole("button", { name: "Destroy" }));
		const dialog = within(screen.getByRole("dialog"));
		await user.click(dialog.getByRole("button", { name: "Destroy" }));
		await user.type(dialog.getByLabelText("Foundation name"), "wrong{Enter}");
		expect(requests).toEqual([]);
		await user.clear(dialog.getByLabelText("Foundation name"));
		await user.type(
			dialog.getByLabelText("Foundation name"),
			MockFoundation.name,
		);
		await user.click(dialog.getByRole("button", { name: "Destroy" }));

		await waitFor(() =>
			expect(requests).toEqual([
				{ plan_build_id: MockFoundationDestroyPlanBuild.id },
			]),
		);
	});

	it("opens the logs again after the last log when the stream of an active build closes", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		const logServers: MockWebSocketServer[] = [];
		const watchLogs = vi
			.spyOn(API.experimental, "watchFoundationBuildLogs")
			.mockImplementation(
				() =>
					new OneWayWebSocket({
						apiRoute: "/api/experimental/logs",
						websocketInit: (url, protocol) => {
							const [socket, logServer] = createMockWebSocket(url, protocol);
							logServers.push(logServer);
							return socket;
						},
					}),
			);
		renderPage([MockFoundationRunningPlanBuild]);

		await waitFor(() => expect(logServers).toHaveLength(1));
		logServers[0].publishMessage(
			new MessageEvent("message", {
				data: JSON.stringify(MockFoundationPlanLogs[1]),
			}),
		);
		logServers[0].publishClose(new CloseEvent("close"));
		await vi.advanceTimersByTimeAsync(1_000);

		await waitFor(() => expect(watchLogs).toHaveBeenCalledTimes(2));
		expect(watchLogs).toHaveBeenLastCalledWith(
			MockOrganization.name,
			MockFoundation.name,
			MockFoundationRunningPlanBuild.id,
			{ after: MockFoundationPlanLogs[1].id },
		);
	});

	it("opens a build's logs from the first log again when the page returns to it after a reconnect", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		const logServers: MockWebSocketServer[] = [];
		const watchLogs = vi
			.spyOn(API.experimental, "watchFoundationBuildLogs")
			.mockImplementation(
				() =>
					new OneWayWebSocket({
						apiRoute: "/api/experimental/logs",
						websocketInit: (url, protocol) => {
							const [socket, logServer] = createMockWebSocket(url, protocol);
							logServers.push(logServer);
							return socket;
						},
					}),
			);
		const { router } = renderPage([MockFoundationPlanBuild]);
		const buildsPath = `/foundations/${MockOrganization.name}/${MockFoundation.name}/builds`;
		await waitFor(() => expect(logServers).toHaveLength(1));
		server.use(
			http.get(`${foundationRoutePath}/builds/:build`, ({ params }) =>
				HttpResponse.json(
					params.build === String(MockFoundationRunningPlanBuild.build_number)
						? MockFoundationRunningPlanBuild
						: MockFoundationPlanBuild,
				),
			),
		);

		await router.navigate(
			`${buildsPath}/${MockFoundationRunningPlanBuild.build_number}`,
		);
		await waitFor(() => expect(logServers).toHaveLength(2));
		logServers[1].publishMessage(
			new MessageEvent("message", {
				data: JSON.stringify(MockFoundationPlanLogs[1]),
			}),
		);
		logServers[1].publishClose(new CloseEvent("close"));
		await vi.advanceTimersByTimeAsync(1_000);
		await waitFor(() => expect(logServers).toHaveLength(3));

		await router.navigate(
			`${buildsPath}/${MockFoundationPlanBuild.build_number}`,
		);
		await waitFor(() => expect(logServers).toHaveLength(4));
		logServers[3].publishMessage(
			new MessageEvent("message", {
				data: JSON.stringify(MockFoundationPlanLogs[0]),
			}),
		);
		logServers[3].publishClose(new CloseEvent("close"));

		await router.navigate(
			`${buildsPath}/${MockFoundationRunningPlanBuild.build_number}`,
		);
		await waitFor(() => expect(logServers).toHaveLength(5));
		expect(watchLogs).toHaveBeenLastCalledWith(
			MockOrganization.name,
			MockFoundation.name,
			MockFoundationRunningPlanBuild.id,
			{ after: -1 },
		);
	});

	it("shows each log once when the page returns to a build before another build's logs arrive", async () => {
		const logServers: MockWebSocketServer[] = [];
		const watchLogs = vi
			.spyOn(API.experimental, "watchFoundationBuildLogs")
			.mockImplementation(
				() =>
					new OneWayWebSocket({
						apiRoute: "/api/experimental/logs",
						websocketInit: (url, protocol) => {
							const [socket, logServer] = createMockWebSocket(url, protocol);
							logServers.push(logServer);
							return socket;
						},
					}),
			);
		const heldLogs = [MockFoundationPlanLogs[1], MockFoundationPlanLogs[4]];
		const publishLogsAfter = (
			logServer: MockWebSocketServer,
			after: number,
		) => {
			for (const log of heldLogs.filter((log) => log.id > after)) {
				logServer.publishMessage(
					new MessageEvent("message", { data: JSON.stringify(log) }),
				);
			}
		};
		const { router } = renderPage([MockFoundationPlanBuild]);
		const buildsPath = `/foundations/${MockOrganization.name}/${MockFoundation.name}/builds`;
		await waitFor(() => expect(logServers).toHaveLength(1));
		server.use(
			http.get(`${foundationRoutePath}/builds/:build`, ({ params }) =>
				HttpResponse.json(
					params.build === String(MockFoundationRunningPlanBuild.build_number)
						? MockFoundationRunningPlanBuild
						: MockFoundationPlanBuild,
				),
			),
		);

		await router.navigate(
			`${buildsPath}/${MockFoundationRunningPlanBuild.build_number}`,
		);
		await waitFor(() => expect(logServers).toHaveLength(2));
		publishLogsAfter(logServers[1], -1);
		await router.navigate(
			`${buildsPath}/${MockFoundationPlanBuild.build_number}`,
		);
		await waitFor(() => expect(logServers).toHaveLength(3));
		await router.navigate(
			`${buildsPath}/${MockFoundationRunningPlanBuild.build_number}`,
		);
		await waitFor(() => expect(logServers).toHaveLength(4));
		const reopenedAfter = watchLogs.mock.lastCall?.[3]?.after ?? -1;
		publishLogsAfter(logServers[3], reopenedAfter);

		const logs = within(await screen.findByRole("region", { name: "Logs" }));
		for (const log of heldLogs) {
			expect(logs.getAllByText(log.output)).toHaveLength(1);
		}
		expect(watchLogs).toHaveBeenLastCalledWith(
			MockOrganization.name,
			MockFoundation.name,
			MockFoundationRunningPlanBuild.id,
			{ after: heldLogs[1].id },
		);
	});
});
