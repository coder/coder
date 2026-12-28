/** @file Dashboard sockets outside Api.streams, with the session token in the query. */
import { openBrowserWebSocket } from "../utils/browserWebSocket";
import {
	OneWayWebSocket,
	type OneWayWebSocketApi,
} from "../utils/OneWayWebSocket";
import { API, SessionTokenCookie } from "./api";
import { encodePathSegment } from "./encodePathSegment";
import type * as TypesGen from "./typesGenerated";

export const watchChat = (
	chatId: string,
	snapshotVersion: number,
): OneWayWebSocketApi<TypesGen.ChatStreamEvent[]> => {
	const params = new URLSearchParams();
	params.set("snapshot_version", snapshotVersion.toString());
	const token = API.getSessionToken();
	if (token) {
		params.set(SessionTokenCookie, token);
	}
	const query = params.toString();
	const route = `/api/v2/chats/${encodePathSegment(chatId)}/stream${query ? `?${query}` : ""}`;
	return new OneWayWebSocket({
		apiRoute: route,
	});
};

export const watchChats = (): OneWayWebSocket<TypesGen.ChatWatchEvent> => {
	const searchParams: Record<string, string> = {};
	const token = API.getSessionToken();
	if (token) {
		searchParams[SessionTokenCookie] = token;
	}
	return new OneWayWebSocket({
		apiRoute: "/api/v2/chats/watch",
		searchParams,
	});
};

export const watchChatGit = (chatId: string): WebSocket => {
	return createWebSocket(
		`/api/v2/chats/${encodePathSegment(chatId)}/stream/git`,
		API.getSessionToken(),
	);
};

export const watchChatDesktop = (chatId: string): WebSocket => {
	const socket = createWebSocket(
		`/api/experimental/chats/${encodePathSegment(chatId)}/stream/desktop`,
		API.getSessionToken(),
	);
	// RFB is a binary protocol: noVNC expects arraybuffer, not blob.
	socket.binaryType = "arraybuffer";
	return socket;
};

export const watchAppPreview = (
	workspaceId: string,
	agentName: string,
	previewSlug: string,
): OneWayWebSocket<TypesGen.AppPreviewWatchEvent> => {
	const token = API.getSessionToken();
	return new OneWayWebSocket({
		apiRoute: `/api/experimental/workspaces/${encodePathSegment(workspaceId)}/app-previews/watch`,
		searchParams: {
			agent_name: agentName,
			preview_slug: previewSlug,
			...(token ? { [SessionTokenCookie]: token } : {}),
		},
	});
};

type WatchBuildLogsByTemplateVersionIdOptions = {
	after?: number;
	onMessage: (log: TypesGen.ProvisionerJobLog) => void;
	onDone?: () => void;
	onError: (error: Error) => void;
};

export const watchBuildLogsByTemplateVersionId = (
	versionId: string,
	{
		onMessage,
		onDone,
		onError,
		after,
	}: WatchBuildLogsByTemplateVersionIdOptions,
) => {
	const searchParams = new URLSearchParams({ follow: "true" });
	if (after !== undefined) {
		searchParams.append("after", after.toString());
	}

	const socket = createWebSocket(
		`/api/v2/templateversions/${encodePathSegment(versionId)}/logs`,
		API.getSessionToken(),
		searchParams,
	);

	socket.addEventListener("message", (event) =>
		onMessage(JSON.parse(event.data) as TypesGen.ProvisionerJobLog),
	);

	socket.addEventListener("error", () => {
		onError(new Error("Connection for logs failed."));
		socket.close();
	});

	socket.addEventListener("close", () => {
		// When the socket closes, logs have finished streaming!
		onDone?.();
	});

	return socket;
};

/** Evaluate parameter values for a template version. Errors call onError, then close the socket. */
export const templateVersionDynamicParameters = (
	versionId: string,
	userId: string,
	{
		onOpen,
		onMessage,
		onError,
		onClose,
	}: {
		onOpen?: () => void;
		onMessage: (response: TypesGen.DynamicParametersResponse) => void;
		onError: (error: Error) => void;
		onClose: () => void;
	},
): WebSocket => {
	const socket = createWebSocket(
		`/api/v2/templateversions/${encodePathSegment(versionId)}/dynamic-parameters`,
		API.getSessionToken(),
		new URLSearchParams({ user_id: userId }),
	);

	socket.addEventListener("open", () => {
		onOpen?.();
	});

	socket.addEventListener("message", (event) =>
		onMessage(JSON.parse(event.data) as TypesGen.DynamicParametersResponse),
	);

	socket.addEventListener("error", () => {
		onError(new Error("Connection for dynamic parameters failed."));
		socket.close();
	});

	socket.addEventListener("close", () => {
		onClose();
	});

	return socket;
};

function createWebSocket(
	path: string,
	token: string | undefined,
	params = new URLSearchParams(),
) {
	return openBrowserWebSocket({
		apiRoute: path,
		searchParams: withSessionToken(params, token),
	});
}

function withSessionToken(params: URLSearchParams, token: string | undefined) {
	// Browser WebSockets cannot send the embedded session header.
	if (token) params.set(SessionTokenCookie, token);
	return params;
}
