import { OneWayMessages, type ParsedMessage } from "../utils/oneWayMessages";
import type { ReconnectSocket } from "../utils/webSocketReconnectController";
import { encodePathSegment } from "./encodePathSegment";
import type {
	GetInboxNotificationResponse,
	ProvisionerJobLog,
	ServerSentEvent,
	WorkspaceAgentListContainersResponse,
	WorkspaceAgentLog,
} from "./typesGenerated";

/** A relative stream request. The transport supplies the host and credentials. */
export type WebSocketRequest = {
	readonly apiRoute: string;
	readonly searchParams?: Readonly<Record<string, string>>;
	readonly signal?: AbortSignal;
	readonly onText?: (text: string) => void;
};

/** Attach onText and return the connecting socket before it opens, even after async setup. */
export type WebSocketTransport<T> = (request: WebSocketRequest) => T;

/** Receive decoded frames or parse errors until the subscription is aborted. */
export type WatchOptions<T> = {
	signal?: AbortSignal;
	onMessage?: (message: ParsedMessage<T>) => void;
};

/** Notifications must match every supplied target and any one of the supplied templates. */
export type InboxWatchOptions = WatchOptions<GetInboxNotificationResponse> & {
	read_status?: "read" | "unread" | "all";
	format?: "plaintext" | "markdown";
	templates?: readonly string[];
	targets?: readonly string[];
};

type LogWatchOptions<T> = WatchOptions<T> & { after?: number };

function followParams(after?: number) {
	const params: Record<string, string> = { follow: "true" };
	if (after !== undefined) params.after = after.toString();
	return params;
}

/** Open one connection per watch using a synchronous or asynchronous transport. */
export class WebSocketApi<
	TSocket extends ReconnectSocket | Promise<ReconnectSocket>,
> {
	constructor(private readonly open: WebSocketTransport<TSocket>) {}

	private watch<T>(
		apiRoute: string,
		{ signal, onMessage }: WatchOptions<T> = {},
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

	/** Each data event contains the full workspace, initially and after each change. */
	watchWorkspace = (
		workspaceId: string,
		options?: WatchOptions<ServerSentEvent>,
	) =>
		this.watch(
			`/api/v2/workspaces/${encodePathSegment(workspaceId)}/watch-ws`,
			options,
		);

	/** Each data event contains the agent's complete metadata list. */
	watchAgentMetadata = (
		agentId: string,
		options?: WatchOptions<ServerSentEvent>,
	) =>
		this.watch(
			`/api/v2/workspaceagents/${encodePathSegment(agentId)}/watch-metadata-ws`,
			options,
		);

	/** Each frame contains the complete container list, not a delta. */
	watchAgentContainers = (
		agentId: string,
		options?: WatchOptions<WorkspaceAgentListContainersResponse>,
	) =>
		this.watch(
			`/api/v2/workspaceagents/${encodePathSegment(agentId)}/containers/watch`,
			options,
		);

	/** Subscribe to matching inbox events without requesting a historical snapshot. */
	watchInboxNotifications = (filters: InboxWatchOptions = {}) => {
		const searchParams: Record<string, string> = {};
		if (filters.read_status) searchParams.read_status = filters.read_status;
		if (filters.format) searchParams.format = filters.format;
		if (filters.templates) searchParams.templates = filters.templates.join(",");
		if (filters.targets) searchParams.targets = filters.targets.join(",");
		return this.watch(
			"/api/v2/notifications/inbox/watch",
			filters,
			searchParams,
		);
	};

	/** Follow agent log batches strictly after the supplied log ID. */
	watchWorkspaceAgentLogs = (
		agentId: string,
		options?: LogWatchOptions<WorkspaceAgentLog[]> & {
			noCompression?: boolean;
		},
	) => {
		const params = followParams(options?.after);
		if (options?.noCompression) params.no_compression = "";
		return this.watch(
			`/api/v2/workspaceagents/${encodePathSegment(agentId)}/logs`,
			options,
			params,
		);
	};

	/** Follow individual provisioner log entries for the specified workspace build. */
	watchWorkspaceBuildLogs = (
		buildId: string,
		options?: LogWatchOptions<ProvisionerJobLog>,
	) =>
		this.watch(
			`/api/v2/workspacebuilds/${encodePathSegment(buildId)}/logs`,
			options,
			followParams(options?.after),
		);
}
