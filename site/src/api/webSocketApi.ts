import { OneWayMessages } from "../utils/oneWayMessages";
import {
	createWebSocketReconnectController,
	type RetryPolicy,
	type SocketResult,
	type Subscription,
	type SubscriptionOptions,
} from "../utils/webSocketReconnectController";
import { encodePathSegment } from "./encodePathSegment";
import { type FollowLogsOptions, followLogs } from "./followLogs";
import {
	decodeInboxEvent,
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
export type WebSocketRequest = {
	apiRoute: string;
	searchParams?: Record<string, string>;
	signal: AbortSignal;
	onText: (text: string) => void;
};

/** Install onText before returning the connecting socket. Async transports own errors until handoff. */
export type WebSocketTransport = (request: WebSocketRequest) => SocketResult;

/** Client-wide options per route. Their hooks run first, and both retry checks must pass. */
type DefaultsForRoute = (apiRoute: string) => SubscriptionOptions;

/** Watchers retry every drop until disposed. Observe onStateChange for "retrying". */
type WatchOptions<T> = SubscriptionOptions & {
	/** A validated value. Snapshot streams send a complete value on each connection. */
	onMessage: (value: T) => void;
	/** A frame was rejected, or the server sent an error event and the stream reconnects. */
	onError: (error: unknown) => void;
};

/** Match every supplied target and any one of the supplied notification templates. */
type InboxFilters = {
	read_status?: "read" | "unread" | "all";
	format?: "plaintext" | "markdown";
	templates?: readonly string[];
	targets?: readonly string[];
};

/** Server-side inbox filters. onMessage gets validated events, with null lists as empty. */
type InboxWatchOptions = InboxFilters &
	WatchOptions<GetInboxNotificationResponse>;

function logStreamRequest(
	apiRoute: string,
	after: number,
	noCompression = false,
) {
	const searchParams: Record<string, string> = {
		follow: "true",
		after: String(after),
	};
	if (noCompression) searchParams.no_compression = "";
	return { apiRoute, searchParams };
}

function inboxWatchRequest({
	read_status,
	format,
	templates,
	targets,
}: InboxFilters) {
	const searchParams: Record<string, string> = {};
	if (read_status) searchParams.read_status = read_status;
	if (format) searchParams.format = format;
	if (templates) searchParams.templates = templates.join(",");
	if (targets) searchParams.targets = targets.join(",");
	return { apiRoute: "/api/v2/notifications/inbox/watch", searchParams };
}

type Route = Pick<WebSocketRequest, "apiRoute" | "searchParams">;

function chain<A extends unknown[]>(
	first?: (...args: A) => void,
	second?: (...args: A) => void,
) {
	if (!first || !second) return first ?? second;
	return (...args: A) => {
		first(...args);
		second(...args);
	};
}

function withDefaults<T extends SubscriptionOptions>(
	options: T,
	defaults: SubscriptionOptions,
): T {
	const base = defaults.retryPolicy ?? {};
	const own = options.retryPolicy ?? {};
	const baseRetry = base.shouldRetry;
	const ownRetry = own.shouldRetry;
	const shouldRetry: RetryPolicy["shouldRetry"] =
		baseRetry && ownRetry
			? async (failure, signal) => {
					const allowed = await baseRetry(failure, signal);
					if (!allowed || signal.aborted) return false;
					return ownRetry(failure, signal);
				}
			: (baseRetry ?? ownRetry);
	return {
		...options,
		retryPolicy: {
			...base,
			...own,
			shouldRetry,
			onRetryScheduled: chain(base.onRetryScheduled, own.onRetryScheduled),
		},
		onStateChange: chain(defaults.onStateChange, options.onStateChange),
	};
}

/** Watch live data with automatic recovery. */
export class WebSocketApi {
	private readonly undisposed = new Set<Subscription>();

	constructor(
		private readonly open: WebSocketTransport,
		private readonly defaultsForRoute: DefaultsForRoute = () => ({}),
	) {}

	/** Undisposed subscriptions, so a client can reconnect or close them together. */
	get subscriptions(): ReadonlySet<Subscription> {
		return this.undisposed;
	}

	/** Apply the client's defaults for the route and track the subscription until disposed. */
	private manage<T extends SubscriptionOptions>(
		apiRoute: string,
		options: T,
		start: (options: T) => Subscription,
	): Subscription {
		const subscription = start(
			withDefaults(options, this.defaultsForRoute(apiRoute)),
		);
		const tracked: Subscription = {
			get state() {
				return subscription.state;
			},
			disconnect: () => subscription.disconnect(),
			reconnect: () => subscription.reconnect(),
			dispose: () => {
				this.undisposed.delete(tracked);
				subscription.dispose();
			},
		};
		this.undisposed.add(tracked);
		return tracked;
	}

	private connect(
		route: Route,
		signal: AbortSignal,
		onError: (error: unknown) => void,
		receive: (data: unknown) => void,
	) {
		const messages = new OneWayMessages<unknown>(signal);
		messages.add(({ parsedMessage, parseError }) => {
			// JSON.parse errors may quote the payload in a user-facing message.
			if (parseError)
				onError(new Error("Received a malformed stream message."));
			else receive(parsedMessage);
		});
		return this.open({ ...route, signal, onText: messages.receive });
	}

	private watch<T>(
		route: Route,
		options: WatchOptions<T>,
		decode: (frame: unknown, fail: (error: unknown) => void) => T | undefined,
	) {
		return this.manage(
			route.apiRoute,
			options,
			({ onMessage, onError, retryPolicy, onStateChange }) =>
				createWebSocketReconnectController({
					...retryPolicy,
					onStateChange,
					connect: (signal, fail) =>
						this.connect(route, signal, onError, (frame) => {
							const value = decode(frame, fail);
							if (value !== undefined) onMessage(value);
						}),
				}),
		);
	}

	/** Receive the current workspace on connection and after each change. */
	watchWorkspace(id: string, options: WatchOptions<Workspace>) {
		return this.watch(
			{ apiRoute: `/api/v2/workspaces/${encodePathSegment(id)}/watch-ws` },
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
			{
				apiRoute: `/api/v2/workspaceagents/${encodePathSegment(id)}/watch-metadata-ws`,
			},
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
		return this.watch(
			{
				apiRoute: `/api/v2/workspaceagents/${encodePathSegment(id)}/containers/watch`,
			},
			options,
			(data) => {
				if (isRecord(data)) {
					// Go encodes nil slices as null when the last container disappears.
					const containers = data.containers === null ? [] : data.containers;
					const devcontainers =
						data.devcontainers === null ? [] : data.devcontainers;
					if (Array.isArray(containers) && Array.isArray(devcontainers)) {
						return { ...data, containers, devcontainers };
					}
				}
				options.onError(new Error("Received an invalid container list."));
			},
		);
	}

	/** Notifications created after each open. Missed ones are not replayed, so refetch on "open". */
	watchInboxNotifications(options: InboxWatchOptions) {
		return this.watch(inboxWatchRequest(options), options, (data) => {
			const event = decodeInboxEvent(data);
			if (event) return event;
			options.onError(new Error("Received an invalid notification."));
		});
	}

	/** Resume agent log batches by ID until the agent leaves the latest build. */
	followAgentLogs(
		id: string,
		options: FollowLogsOptions<WorkspaceAgentLog> & {
			/** Ask the server not to compress frames, for clients that mishandle large ones. */
			noCompression?: boolean;
		},
	) {
		const path = `/api/v2/workspaceagents/${encodePathSegment(id)}/logs`;
		return this.manage(path, options, (managed) =>
			followLogs(managed, {
				id,
				isLog: isAgentLog,
				initialAfter: options.after ?? 0,
				connect: (signal, after, onBatch) =>
					this.connect(
						logStreamRequest(path, after, options.noCompression),
						signal,
						options.onError,
						onBatch,
					),
			}),
		);
	}

	/** Deliver build logs once per ID, reconciling the tail after completion. */
	followBuildLogs(id: string, options: FollowLogsOptions<ProvisionerJobLog>) {
		const path = `/api/v2/workspacebuilds/${encodePathSegment(id)}/logs`;
		return this.manage(path, options, (managed) =>
			followLogs(managed, {
				id,
				isLog: isBuildLog,
				initialAfter: options.after ?? -1,
				connect: (signal, after, onBatch) =>
					this.connect(
						logStreamRequest(path, after),
						signal,
						options.onError,
						(log) => onBatch([log]),
					),
			}),
		);
	}
}

function eventData<T>(
	onError: (error: unknown) => void,
	decode: (data: unknown) => T | undefined,
) {
	return (event: unknown, fail: (error: unknown) => void) => {
		if (isRecord(event)) {
			if (event.type === "ping") return;
			if (event.type === "error") {
				// An error means a missed or stalled update; reconnecting sends a new snapshot.
				onError(event.data);
				fail(event.data);
				return;
			}
			if (event.type === "data") {
				const data = decode(event.data);
				if (data !== undefined) return data;
			}
		}
		onError(new Error("Received an invalid snapshot."));
	};
}
