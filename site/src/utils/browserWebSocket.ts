/** Browser connection settings for a relative API route. */
export type BrowserWebSocketInit = Readonly<{
	apiRoute: string;
	serverProtocols?: string | string[];
	searchParams?: Record<string, string> | URLSearchParams;
	binaryType?: BinaryType;
	onText?: (text: string) => void;
	websocketInit?: (url: string, protocols?: string | string[]) => WebSocket;
	location?: Pick<Location, "protocol" | "host">;
}>;

/** Open a WebSocket for an API route on the supplied host or the current page's host. */
export function openBrowserWebSocket({
	apiRoute,
	searchParams,
	serverProtocols,
	binaryType = "blob",
	onText,
	location = window.location,
	websocketInit = (url, protocols) => new WebSocket(url, protocols),
}: BrowserWebSocketInit): WebSocket {
	if (
		!apiRoute.startsWith("/api/v2/") &&
		!apiRoute.startsWith("/api/experimental")
	) {
		throw new Error(
			`API route '${apiRoute}' does not begin with '/api/v2/' or '/api/experimental'`,
		);
	}
	const protocol = location.protocol === "https:" ? "wss:" : "ws:";
	const query = new URLSearchParams(searchParams).toString();
	const socket = websocketInit(
		`${protocol}//${location.host}${apiRoute}${query ? `?${query}` : ""}`,
		serverProtocols,
	);
	socket.binaryType = binaryType;
	if (onText) {
		socket.addEventListener("message", (event) => {
			if (typeof event.data === "string") onText(event.data);
		});
	}
	return socket;
}
