import { OneWayMessages, type ParsedMessage } from "../utils/oneWayMessages";
import {
	createWebSocketReconnectController,
	type SocketResult,
	type SubscriptionOptions,
} from "../utils/webSocketReconnectController";
import { encodePathSegment } from "./encodePathSegment";
import { followLogs, type LogSubscriptionOptions } from "./followLogs";
import type {
	GetInboxNotificationResponse,
	ProvisionerJobLog,
	ServerSentEvent,
	WorkspaceAgentListContainersResponse,
	WorkspaceAgentLog,
} from "./typesGenerated";
import { type SnapshotFrame, watchSnapshots } from "./watchSnapshots";
import { isMetadataSnapshot, isWorkspaceSnapshot } from "./workspaceSnapshots";

/** A relative stream request. The transport supplies the host and credentials. */
export type WebSocketRequest = {
	readonly apiRoute: string;
	readonly searchParams?: Readonly<Record<string, string>>;
	readonly signal?: AbortSignal;
	readonly onText?: (text: string) => void;
};

/** Attach onText and return the connecting socket before it opens, even after async setup. */
export type WebSocketTransport<T> = (request: WebSocketRequest) => T;

/** Callbacks for a single connection, without retries or envelope handling. */
export type OpenOptions<T> = {
	signal?: AbortSignal;
	onMessage?: (message: ParsedMessage<T>) => void;
};

/** Notifications must match every supplied target and any one of the supplied templates. */
export type InboxFilters = {
	read_status?: "read" | "unread" | "all";
	format?: "plaintext" | "markdown";
	templates?: readonly string[];
	targets?: readonly string[];
};

type WatchOptions<T> = SubscriptionOptions & {
	onMessage: (value: T) => void;
	onError: (error: unknown) => void;
};

type LogRecovery<T> = {
	isActive: (id: string, signal: AbortSignal) => Promise<boolean>;
	fetchFinalLogs: (id: string, signal: AbortSignal) => Promise<readonly T[]>;
	isPermanentError?: (error: unknown) => boolean;
};

type LogReaders = {
	buildLogs?: LogRecovery<ProvisionerJobLog>;
	agentLogs?: LogRecovery<WorkspaceAgentLog>;
};

type FollowOptions<T> = LogSubscriptionOptions<T> & { after?: number };

type LogOpenOptions<T> = OpenOptions<T> & { after?: number };
type AgentLogOptions = { noCompression?: boolean };

function followParams(after?: number) {
	const params: Record<string, string> = { follow: "true" };
	if (after !== undefined) params.after = after.toString();
	return params;
}

function snapshotWatch<Frame extends SnapshotFrame, T>(
	open: (id: string, options: OpenOptions<Frame>) => SocketResult,
	decode: (frame: Frame, id: string) => T | undefined,
) {
	return (id: string, options: WatchOptions<T>) => {
		// Invalid IDs are caller errors, not transient connection failures.
		encodePathSegment(id);
		return watchSnapshots<Frame>({
			...options,
			subscribe: (request) => open(id, request),
			onParseError: options.onError,
			onServerError: options.onError,
			onSnapshot(frame) {
				const data = decode(frame, id);
				if (data === undefined) {
					options.onError(new Error("Invalid snapshot payload"));
					return;
				}
				options.onMessage(data);
			},
		});
	};
}

// Go encodes nil slices as null when the last container disappears.
type ContainerFrame = Omit<
	WorkspaceAgentListContainersResponse,
	"containers" | "devcontainers"
> & {
	[K in "containers" | "devcontainers"]:
		| WorkspaceAgentListContainersResponse[K]
		| null;
};

function decodeContainerList(
	frame: ParsedMessage<ContainerFrame>,
): ParsedMessage<WorkspaceAgentListContainersResponse> {
	if (frame.parseError) return frame;
	const value = frame.parsedMessage;
	const containers = value?.containers === null ? [] : value?.containers;
	const devcontainers =
		value?.devcontainers === null ? [] : value?.devcontainers;
	if (!Array.isArray(containers) || !Array.isArray(devcontainers)) {
		return {
			parseError: new Error("Invalid container list"),
			parsedMessage: undefined,
		};
	}
	return {
		parsedMessage: { ...value, containers, devcontainers },
		parseError: undefined,
	};
}

function logFollower<
	Frame,
	T extends { id: number },
	Extra extends object = object,
>(
	open: (id: string, options: LogOpenOptions<Frame> & Extra) => SocketResult,
	reader: () => LogRecovery<T> | undefined,
	initialAfter: number,
	toBatch: (frame: Frame) => T[],
) {
	return (id: string, options: FollowOptions<T> & Extra) => {
		const recovery = reader();
		if (!recovery)
			throw new Error("Configure a log recovery reader before following logs");
		encodePathSegment(id);
		return followLogs<T>({
			...options,
			initialAfter: options.after ?? initialAfter,
			isActive: (signal) => recovery.isActive(id, signal),
			fetchFinalLogs: (signal) => recovery.fetchFinalLogs(id, signal),
			isPermanentError: recovery.isPermanentError,
			connect: (after, receive, signal) =>
				open(id, {
					...options,
					after,
					signal,
					onMessage(frame) {
						if (frame.parseError) return options.onError(frame.parseError);
						const batch = toBatch(frame.parsedMessage);
						if (
							!Array.isArray(batch) ||
							!batch.every((log) => Number.isSafeInteger(log?.id))
						) {
							options.onError(new Error("Invalid log payload"));
							return;
						}
						receive(batch);
					},
				}),
		});
	};
}

/**
 * Watch live data or follow logs with automatic recovery. Supply readers for the
 * logs you follow. The open methods return one transport socket without retries.
 */
export class WebSocketApi<TSocket extends SocketResult> {
	constructor(
		private readonly open: WebSocketTransport<TSocket>,
		private readonly readers: LogReaders = {},
	) {}

	private openStream<T>(
		apiRoute: string,
		{ signal, onMessage }: OpenOptions<T> = {},
		searchParams?: Record<string, string>,
	) {
		if (!onMessage) return this.open({ apiRoute, searchParams, signal });
		const messages = new OneWayMessages<T>(signal);
		messages.add(onMessage);
		return this.open({
			apiRoute,
			searchParams,
			signal,
			onText: messages.receive,
		});
	}

	/** Open one workspace stream, retaining its event envelopes. */
	openWorkspace = (
		workspaceId: string,
		options?: OpenOptions<ServerSentEvent>,
	) =>
		this.openStream(
			`/api/v2/workspaces/${encodePathSegment(workspaceId)}/watch-ws`,
			options,
		);

	/** Receive the full workspace initially and on each update or reconnect. */
	watchWorkspace = snapshotWatch(this.openWorkspace, ({ data }, id) =>
		isWorkspaceSnapshot(data) && data.id === id ? data : undefined,
	);

	/** Open one agent metadata stream, retaining its event envelopes. */
	openAgentMetadata = (
		agentId: string,
		options?: OpenOptions<ServerSentEvent>,
	) =>
		this.openStream(
			`/api/v2/workspaceagents/${encodePathSegment(agentId)}/watch-metadata-ws`,
			options,
		);

	/** Receive the complete metadata list, including empty lists. */
	watchAgentMetadata = snapshotWatch(this.openAgentMetadata, ({ data }) =>
		isMetadataSnapshot(data) ? data : undefined,
	);

	/** Open one container stream. The onMessage callback receives empty arrays instead of null. */
	openAgentContainers = (
		agentId: string,
		{
			signal,
			onMessage,
		}: OpenOptions<WorkspaceAgentListContainersResponse> = {},
	) =>
		this.openStream<ContainerFrame>(
			`/api/v2/workspaceagents/${encodePathSegment(agentId)}/containers/watch`,
			{
				signal,
				onMessage:
					onMessage && ((frame) => onMessage(decodeContainerList(frame))),
			},
		);

	/** Replace the container list on each update or reconnect. */
	watchAgentContainers = snapshotWatch(
		this.openAgentContainers,
		(list) => list,
	);

	/** Open one connection for matching inbox events without fetching history. */
	openInboxNotifications = (
		filters: InboxFilters & OpenOptions<GetInboxNotificationResponse> = {},
	) => {
		const searchParams: Record<string, string> = {};
		if (filters.read_status) searchParams.read_status = filters.read_status;
		if (filters.format) searchParams.format = filters.format;
		if (filters.templates) searchParams.templates = filters.templates.join(",");
		if (filters.targets) searchParams.targets = filters.targets.join(",");
		return this.openStream(
			"/api/v2/notifications/inbox/watch",
			filters,
			searchParams,
		);
	};

	/** Resubscribe after disconnects. Events missed during an outage are not replayed. */
	watchInboxNotifications = ({
		onMessage,
		onError,
		retryPolicy,
		onStateChange,
		...filters
	}: InboxFilters & WatchOptions<GetInboxNotificationResponse>) =>
		createWebSocketReconnectController({
			...retryPolicy,
			onStateChange,
			connect: (signal) =>
				this.openInboxNotifications({
					...filters,
					signal,
					onMessage(frame) {
						if (frame.parseError) return onError(frame.parseError);
						const data = frame.parsedMessage;
						if (
							!data?.notification ||
							typeof data.notification.title !== "string" ||
							!Number.isSafeInteger(data.unread_count)
						) {
							onError(new Error("Invalid notification payload"));
							return;
						}
						onMessage(data);
					},
				}),
		});

	/** Open one stream of agent log batches strictly after the supplied log ID. */
	openWorkspaceAgentLogs = (
		agentId: string,
		options?: LogOpenOptions<WorkspaceAgentLog[]> & AgentLogOptions,
	) => {
		const params = followParams(options?.after);
		if (options?.noCompression) params.no_compression = "";
		return this.openStream(
			`/api/v2/workspaceagents/${encodePathSegment(agentId)}/logs`,
			options,
			params,
		);
	};

	/** Resume agent log batches by ID and reconcile the final entries when the agent retires. */
	followWorkspaceAgentLogs = logFollower<
		WorkspaceAgentLog[],
		WorkspaceAgentLog,
		AgentLogOptions
	>(
		this.openWorkspaceAgentLogs,
		() => this.readers.agentLogs,
		0,
		(logs) => logs,
	);

	/** Open one stream of individual provisioner log entries for a workspace build. */
	openWorkspaceBuildLogs = (
		buildId: string,
		options?: LogOpenOptions<ProvisionerJobLog>,
	) =>
		this.openStream(
			`/api/v2/workspacebuilds/${encodePathSegment(buildId)}/logs`,
			options,
			followParams(options?.after),
		);

	/** Deliver each build log ID once, including logs written during a disconnect. */
	followWorkspaceBuildLogs = logFollower<ProvisionerJobLog, ProvisionerJobLog>(
		this.openWorkspaceBuildLogs,
		() => this.readers.buildLogs,
		-1,
		(log) => [log],
	);
}
