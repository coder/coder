import {
	createMockOneWayWebSocket,
	createMockWebSocket,
} from "#/testHelpers/websockets";
import { OneWayWebSocket } from "./OneWayWebSocket";

const websocketInit = (url: string) => createMockWebSocket(url)[0];

it("rejects paths outside the API before opening a connection", () => {
	for (const apiRoute of ["blah", "", "/", "/api", "/api/v225"]) {
		expect(() => new OneWayWebSocket({ apiRoute, websocketInit })).toThrow(
			/API route/,
		);
	}
});

it.each([
	{
		protocol: "https:",
		searchParams: { key: "a & b" },
		expected: "wss://example.com/api/v2/test?key=a+%26+b",
	},
	{
		protocol: "http:",
		searchParams: new URLSearchParams({ key: "a & b" }),
		expected: "ws://example.com/api/v2/test?key=a+%26+b",
	},
	{
		protocol: "https:",
		searchParams: undefined,
		expected: "wss://example.com/api/v2/test",
	},
])("opens $expected", ({ protocol, searchParams, expected }) => {
	const socket = new OneWayWebSocket({
		apiRoute: "/api/v2/test",
		location: { protocol, host: "example.com" },
		searchParams,
		websocketInit,
	});
	expect(socket.url).toBe(expected);
});

it.each(["open", "message", "error", "close"] as const)(
	"deduplicates %s listeners and removes only the specified callback",
	(event) => {
		const [socket, server] = createMockOneWayWebSocket();
		const publish = {
			open: () => server.publishOpen(new Event("open")),
			message: () => server.publishJson(null),
			error: () => server.publishError(new Event("error")),
			close: () => server.publishClose(new CloseEvent("close")),
		}[event];
		const first = vi.fn();
		const second = vi.fn();
		socket.addEventListener(event, first);
		socket.addEventListener(event, first);
		socket.addEventListener(event, second);
		publish();
		expect(first).toHaveBeenCalledOnce();
		expect(second).toHaveBeenCalledOnce();
		socket.removeEventListener(event, first);
		publish();
		expect(first).toHaveBeenCalledOnce();
		expect(second).toHaveBeenCalledTimes(2);
	},
);

it("preserves the browser event and does not mistake listener exceptions for parse errors", () => {
	const [socket, server] = createMockOneWayWebSocket();
	const onMessage = vi.fn();
	socket.addEventListener("message", onMessage);
	const invalid = new MessageEvent("message", { data: "{" });
	server.publishMessage(invalid);
	expect(onMessage).toHaveBeenCalledExactlyOnceWith({
		sourceEvent: invalid,
		parsedMessage: undefined,
		parseError: expect.any(Error),
	});
	const valid = new MessageEvent("message", { data: '{"value":5}' });
	const listenerError = new Error("listener failed");
	const other = vi.fn();
	socket.addEventListener("message", other);
	onMessage.mockImplementationOnce(() => {
		throw listenerError;
	});
	expect(() => server.publishMessage(valid)).toThrow(listenerError);
	expect(onMessage).toHaveBeenCalledTimes(2);
	expect(other).toHaveBeenCalledOnce();
	socket.removeEventListener("message", other);
	server.publishMessage(valid);
	expect(other).toHaveBeenCalledOnce();
	expect(onMessage).toHaveBeenLastCalledWith({
		sourceEvent: valid,
		parsedMessage: { value: 5 },
		parseError: undefined,
	});
});
