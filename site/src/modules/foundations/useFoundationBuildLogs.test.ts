import { act, renderHook } from "@testing-library/react";
import { API } from "#/api/api";
import { MockOrganization } from "#/testHelpers/entities";
import {
	MockFoundation,
	MockFoundationPlanBuild,
} from "#/testHelpers/foundations";
import {
	createMockWebSocket,
	type MockWebSocketServer,
} from "#/testHelpers/websockets";
import { OneWayWebSocket } from "#/utils/OneWayWebSocket";
import { useFoundationBuildLogs } from "./useFoundationBuildLogs";

describe("useFoundationBuildLogs", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("reports a stream that fails before its first log", () => {
		const logServers: MockWebSocketServer[] = [];
		vi.spyOn(API.experimental, "watchFoundationBuildLogs").mockImplementation(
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
		const { result } = renderHook(() =>
			useFoundationBuildLogs(
				MockOrganization.name,
				MockFoundation.name,
				MockFoundationPlanBuild,
			),
		);

		act(() => {
			logServers[0].publishError(new Event("error"));
			logServers[0].publishClose(new CloseEvent("close"));
		});

		expect(result.current).toEqual({ logs: [], hasFailed: true });
	});
});
