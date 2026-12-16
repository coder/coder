import { OneWayMessages } from "../utils/oneWayMessages";
import {
	createWebSocketReconnectController,
	type SocketResult,
	type SubscriptionOptions,
} from "../utils/webSocketReconnectController";
import { encodePathSegment } from "./encodePathSegment";
import {
	type FollowLogsOptions,
	followLogs,
	type LogRecovery,
} from "./followLogs";
import {
	isAgentLog,
	isBuildLog,
	isMetadataSnapshot,
	isRecord,
	isWorkspaceSnapshot,
} from "./streamValidation";
import type {
	GetInboxNotificationResponse,
	ProvisionerJobLog,
	Workspace,
	WorkspaceAgentListContainersResponse,
	WorkspaceAgentLog,
	WorkspaceAgentMetadata,
} from "./typesGenerated";

/** A relative stream request. Only the transport knows the host and credentials. */
type WebSocketRequest = {
	apiRoute: string;
	searchParams?: Record<string, string>;
	signal: AbortSignal;
	onText: (text: string) => void;
};

/** Install onText before returning the connecting socket. Async transports own errors until handoff. */
export type WebSocketTransport = (request: WebSocketRequest) => SocketResult;

type WatchOptions<T> = SubscriptionOptions & {
	onMessage: (value: T) => void;
	onError: (error: unknown) => void;
};

/** Match every supplied target and any one of the supplied notification templates. */
export type InboxFilters = {
	read_status?: "read" | "unread" | "all";
	format?: "plaintext" | "markdown";
	templates?: readonly string[];
	targets?: readonly string[];
};

/** Construct a request to follow agent or build logs after an exclusive ID. */
export function buildLogStreamRequest(
	apiRoute: string,
	{ after, noCompression }: { after?: number; noCompression?: boolean },
) {
	const searchParams: Record<string, string> = { follow: "true" };
	if (after !== undefined) searchParams.after = String(after);
	if (noCompression) searchParams.no_compression = "";
	return { apiRoute, searchParams };
}

/** Request workspace snapshots as WebSocket event envelopes. */
export const workspaceWatchRequest = (id: string) => ({
	apiRoute: `/api/v2/workspaces/${encodePathSegment(id)}/watch-ws`,
});

/** Request agent metadata as WebSocket event envelopes. */
export const agentMetadataWatchRequest = (id: string) => ({
	apiRoute: `/api/v2/workspaceagents/${encodePathSegment(id)}/watch-metadata-ws`,
});

/** Request complete container lists for a connected agent. */
export const agentContainersWatchRequest = (id: string) => ({
	apiRoute: `/api/v2/workspaceagents/${encodePathSegment(id)}/containers/watch`,
});

/** Request new inbox notifications matching the supplied filters. */
export function inboxWatchRequest({
	read_status,
	format,
	templates,
	targets,
}: InboxFilters = {}) {
	const searchParams: Record<string, string> = {};
	if (read_status) searchParams.read_status = read_status;
	if (format) searchParams.format = format;
	if (templates) searchParams.templates = templates.join(",");
	if (targets) searchParams.targets = targets.join(",");
	return { apiRoute: "/api/v2/notifications/inbox/watch", searchParams };
}

/** API path for batches of workspace agent logs. */
export const agentLogsPath = (id: string) =>
	`/api/v2/workspaceagents/${encodePathSegment(id)}/logs`;

/** API path for the provisioner logs of a workspace build. */
export const buildLogsPath = (id: string) =>
	`/api/v2/workspacebuilds/${encodePathSegment(id)}/logs`;

type Route = Pick<WebSocketRequest, "apiRoute" | "searchParams">;

function requireLogRecovery<T>(recovery: LogRecovery<T> | undefined) {
	if (!recovery)
		throw new Error("Configure log recovery before following logs");
	return recovery;
}

type LogRecoveryOptions = {
	buildLogs?: LogRecovery<ProvisionerJobLog>;
	agentLogs?: LogRecovery<WorkspaceAgentLog>;
};

/** Watch live data with automatic recovery. Only log followers need status and final-read callbacks. */
export class WebSocketApi {
	constructor(
		private readonly open: WebSocketTransport,
		private readonly recovery: LogRecoveryOptions = {},
	) {}

	private connect(
		route: Route,
		signal: AbortSignal,
		onError: (error: unknown) => void,
		receive: (data: unknown) => void,
	) {
		const messages = new OneWayMessages<unknown>(signal);
		messages.add(({ parsedMessage, parseError }) => {
			if (parseError) onError(parseError);
			else receive(parsedMessage);
		});
		return this.open({ ...route, signal, onText: messages.receive });
	}

	private watch<T>(
		route: Route,
		options: WatchOptions<T>,
		decode: (data: unknown) => T | undefined,
	) {
		const { onMessage, onError, retryPolicy, onStateChange } = options;
		return createWebSocketReconnectController({
			...retryPolicy,
			onStateChange,
			connect: (signal) =>
				this.connect(route, signal, onError, (frame) => {
					const value = decode(frame);
					if (value !== undefined) onMessage(value);
				}),
		});
	}

	/** Receive the current workspace on connection and after each change. */
	watchWorkspace(id: string, options: WatchOptions<Workspace>) {
		return this.watch(
			workspaceWatchRequest(id),
			options,
			eventData(options.onError, (data) =>
				isWorkspaceSnapshot(data, id) ? data : undefined,
			),
		);
	}

	/** Receive the complete list of metadata readings, including empty lists. */
	watchAgentMetadata(
		id: string,
		options: WatchOptions<WorkspaceAgentMetadata[]>,
	) {
		return this.watch(
			agentMetadataWatchRequest(id),
			options,
			eventData(options.onError, (data) =>
				isMetadataSnapshot(data) ? data : undefined,
			),
		);
	}

	/** Receive container snapshots with empty lists normalized to arrays. */
	watchAgentContainers(
		id: string,
		options: WatchOptions<WorkspaceAgentListContainersResponse>,
	) {
		return this.watch(agentContainersWatchRequest(id), options, (data) => {
			if (isRecord(data)) {
				// Go encodes nil slices as null when the last container disappears.
				const containers = data.containers === null ? [] : data.containers;
				const devcontainers =
					data.devcontainers === null ? [] : data.devcontainers;
				if (Array.isArray(containers) && Array.isArray(devcontainers)) {
					return { ...data, containers, devcontainers };
				}
			}
			options.onError(new Error("Invalid container list"));
		});
	}

	/** Resubscribe to inbox events. Notifications missed during an outage are not replayed. */
	watchInboxNotifications(
		options: InboxFilters & WatchOptions<GetInboxNotificationResponse>,
	) {
		return this.watch(inboxWatchRequest(options), options, (data) => {
			if (isNotification(data)) return data;
			options.onError(new Error("Invalid notification payload"));
		});
	}

	/** Resume agent log batches by ID until the agent leaves the latest build. */
	followWorkspaceAgentLogs(
		id: string,
		options: FollowLogsOptions<WorkspaceAgentLog> & {
			noCompression?: boolean;
		},
	) {
		const path = agentLogsPath(id);
		const { noCompression, onError } = options;
		return followLogs(options, {
			id,
			isLog: isAgentLog,
			recovery: requireLogRecovery(this.recovery.agentLogs),
			initialAfter: options.after ?? 0,
			connect: (signal, after, onBatch) => {
				const request = buildLogStreamRequest(path, { after, noCompression });
				return this.connect(request, signal, onError, onBatch);
			},
		});
	}

	/** Deliver build logs once per ID, reconciling the tail after completion. */
	followWorkspaceBuildLogs(
		id: string,
		options: FollowLogsOptions<ProvisionerJobLog>,
	) {
		const path = buildLogsPath(id);
		return followLogs(options, {
			id,
			isLog: isBuildLog,
			recovery: requireLogRecovery(this.recovery.buildLogs),
			initialAfter: options.after ?? -1,
			connect: (signal, after, onBatch) => {
				const request = buildLogStreamRequest(path, { after });
				return this.connect(request, signal, options.onError, (log) =>
					onBatch([log]),
				);
			},
		});
	}
}

function eventData<T>(
	onError: (error: unknown) => void,
	decode: (data: unknown) => T | undefined,
) {
	return (event: unknown) => {
		if (isRecord(event)) {
			if (event.type === "ping") return;
			if (event.type === "error") {
				onError(event.data);
				return;
			}
			if (event.type === "data") {
				const data = decode(event.data);
				if (data !== undefined) return data;
			}
		}
		onError(new Error("Invalid snapshot payload"));
	};
}

function isNotification(data: unknown): data is GetInboxNotificationResponse {
	return (
		isRecord(data) &&
		Number.isSafeInteger(data.unread_count) &&
		isRecord(data.notification) &&
		typeof data.notification.title === "string"
	);
}
