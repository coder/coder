import { useEffect, useRef, useState } from "react";
import { watchChatGit } from "#/api/browserStreams";
import type {
	WorkspaceAgentGitClientMessage,
	WorkspaceAgentGitServerMessage,
	WorkspaceAgentRepoChanges,
	WorkspaceAgentStatus,
} from "#/api/typesGenerated";
import { createReconnectingWebSocket } from "#/utils/reconnectingWebSocket";

// Compile-time guard: ensures the bailout comparison in setRepositories
// covers every data field. If WorkspaceAgentRepoChanges gains a new
// field, this will error until the comparison is updated.
type _ComparedRepoFields = Omit<
	WorkspaceAgentRepoChanges,
	"repo_root" | "removed"
>;
const _repoFieldGuard: Record<keyof _ComparedRepoFields, true> = {
	branch: true,
	remote_origin: true,
	unified_diff: true,
};

type UseGitWatcherOptions = {
	chatId: string;
	agentStatus: WorkspaceAgentStatus | undefined;
};

const emptyRepositories: ReadonlyMap<string, WorkspaceAgentRepoChanges> =
	new Map();

/** Repository snapshots and connection state for one chat. */
export type UseGitWatcherResult = {
	/** Last known roots while the agent or Git socket reconnects, even if a diff is cached. */
	staleRepoRoots?: readonly string[];
	/** Current repo state, keyed by repo root path. */
	repositories: ReadonlyMap<string, WorkspaceAgentRepoChanges>;
	/**
	 * Repo roots seen with a non-empty unified_diff during this chat.
	 * Survives reconnects; evicted on `removed: true`, cleared on
	 * chatId change. Consumers should intersect with `repositories`.
	 */
	everDirty: ReadonlySet<string>;
	/** Whether the WebSocket is currently connected. */
	isConnected: boolean;
	/** Whether the watcher has received repository state for this chat. */
	hasReceivedChanges: boolean;
	/** Send a refresh request. Returns true if sent, false if disconnected. */
	refresh: () => boolean;
};

export function useGitWatcher({
	chatId,
	agentStatus,
}: UseGitWatcherOptions): UseGitWatcherResult {
	const [repositories, setRepositories] = useState(emptyRepositories);
	const [lastRoots, setLastRoots] = useState<readonly string[]>();
	const [everDirty, setEverDirty] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	const [isConnected, setIsConnected] = useState(false);
	const [hasReceivedChanges, setHasReceivedChanges] = useState(false);

	const socketRef = useRef<WebSocket | null>(null);
	// Keep only roots, not diffs, when the agent goes away. A socket-only
	// reconnect keeps the open Git panel on the same diff until the next snapshot.
	// https://react.dev/reference/react/useState#storing-information-from-previous-renders
	const [lastChatId, setLastChatId] = useState(chatId);
	if (lastChatId !== chatId) {
		setLastChatId(chatId);
		setRepositories(emptyRepositories);
		setLastRoots(undefined);
		setEverDirty((prev) => (prev.size === 0 ? prev : new Set()));
	} else if (agentStatus !== "connected" && repositories.size > 0) {
		setLastRoots([...repositories.keys()]);
		setRepositories(emptyRepositories);
	}

	const sendMessage = (msg: WorkspaceAgentGitClientMessage): boolean => {
		const socket = socketRef.current;
		if (socket && socket.readyState === WebSocket.OPEN) {
			socket.send(JSON.stringify(msg));
			return true;
		}
		return false;
	};

	const refresh = (): boolean => {
		return sendMessage({ type: "refresh" });
	};

	useEffect(() => {
		if (agentStatus !== "connected") {
			return;
		}

		const dispose = createReconnectingWebSocket({
			connect() {
				const socket = watchChatGit(chatId);
				socketRef.current = socket;
				// The agent sends the full state as the first message of each
				// connection. It replaces whatever an earlier connection left
				// behind, such as repos deleted while disconnected.
				let isFirstChanges = true;

				socket.addEventListener("message", (event) => {
					// Ignore messages from superseded connections.
					if (socketRef.current !== socket) {
						return;
					}
					let data: WorkspaceAgentGitServerMessage;
					try {
						data = JSON.parse(
							String((event as MessageEvent).data),
						) as WorkspaceAgentGitServerMessage;
					} catch {
						// Ignore unparsable messages.
						return;
					}

					if (data.type === "changes") {
						setHasReceivedChanges(true);
						if (isFirstChanges) {
							isFirstChanges = false;
							setLastRoots(undefined);
							setRepositories((prev) => (prev.size === 0 ? prev : new Map()));
						}
						if (data.repositories) {
							setRepositories((prev) => {
								let changed = false;
								const next = new Map(prev);
								for (const repo of data.repositories!) {
									if (repo.removed) {
										if (next.has(repo.repo_root)) {
											next.delete(repo.repo_root);
											changed = true;
										}
									} else {
										const existing = next.get(repo.repo_root);
										if (
											!existing ||
											existing.branch !== repo.branch ||
											existing.remote_origin !== repo.remote_origin ||
											existing.unified_diff !== repo.unified_diff
										) {
											next.set(repo.repo_root, repo);
											changed = true;
										}
									}
								}
								return changed ? next : prev;
							});
							setEverDirty((prev) => {
								let changed = false;
								const next = new Set(prev);
								for (const repo of data.repositories!) {
									if (repo.removed) {
										if (next.delete(repo.repo_root)) {
											changed = true;
										}
									} else if (repo.unified_diff && !next.has(repo.repo_root)) {
										next.add(repo.repo_root);
										changed = true;
									}
								}
								return changed ? next : prev;
							});
						}
					} else if (data.type === "error") {
						console.warn("[useGitWatcher] server error:", data.message);
					}
				});

				return socket;
			},

			onOpen() {
				setIsConnected(true);
			},

			onDisconnect() {
				setIsConnected(false);
				setHasReceivedChanges(false);
				socketRef.current = null;
			},

			// 30s cap instead of the utility default 10s. The git
			// endpoint may be slow to respond after a workspace wakes.
			maxMs: 30_000,
		});

		return () => {
			dispose();
			setIsConnected(false);
			setHasReceivedChanges(false);
			socketRef.current = null;
		};
	}, [chatId, agentStatus]);

	return {
		repositories,
		staleRepoRoots:
			!hasReceivedChanges && repositories.size > 0
				? [...repositories.keys()]
				: lastRoots,
		everDirty,
		isConnected,
		hasReceivedChanges,
		refresh,
	};
}
