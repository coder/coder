import { useEffect, useEffectEvent, useState } from "react";
import { watchAppPreview } from "#/api/api";
import {
	type AppPreviewSignInRequest,
	type AppPreviewWatchEvent,
	PreviewWatchUnavailableCloseCode,
} from "#/api/typesGenerated";
import { Switch } from "#/components/Switch/Switch";
import { createReconnectingWebSocket } from "#/utils/reconnectingWebSocket";
import { PreviewFrame } from "./PreviewFrame";

type WatchedPreviewFrameProps = {
	workspaceId: string;
	preview: Omit<AppPreviewSignInRequest, "region_id">;
	title: string;
	visible: boolean;
	/** Changing it reloads the preview frame without resetting auto-refresh state. */
	reloadCount: number;
};

type WatchState = {
	/** A connection's first revision after a reload is the new baseline. */
	reloadCount?: number;
	revision?: string;
	changes: number;
	truncated?: boolean;
	status?: "reconnecting" | "unavailable";
};

/** Renders PreviewFrame, reloading it when the preview changes on disk. */
export const WatchedPreviewFrame: React.FC<WatchedPreviewFrameProps> = ({
	workspaceId,
	preview,
	title,
	visible,
	reloadCount,
}) => {
	const { agent_name: agentName, preview_slug: previewSlug } = preview;
	const [autoRefresh, setAutoRefresh] = useState(true);
	const [watch, setWatch] = useState<WatchState>({ changes: 0 });
	const unavailable =
		watch.status === "unavailable" && watch.reloadCount === reloadCount;
	const shouldWatch = visible && autoRefresh && !unavailable;

	const handleRevision = useEffectEvent(
		({ revision, truncated }: AppPreviewWatchEvent, isInitial: boolean) => {
			setWatch((prev) => {
				const isBaseline = isInitial && prev.reloadCount !== reloadCount;
				const changed = !isBaseline && revision !== prev.revision;
				const changes = changed ? prev.changes + 1 : prev.changes;
				return { reloadCount, revision, truncated, changes };
			});
		},
	);

	const handleUnavailable = useEffectEvent(() => {
		setWatch(({ changes }) => ({
			reloadCount,
			changes,
			status: "unavailable",
		}));
	});

	useEffect(() => {
		if (!shouldWatch) {
			return;
		}
		const dispose = createReconnectingWebSocket({
			connect() {
				const socket = watchAppPreview(workspaceId, agentName, previewSlug);
				let isInitial = true;
				socket.addEventListener("message", (event) => {
					if (!event.parseError && event.parsedMessage.revision) {
						handleRevision(event.parsedMessage, isInitial);
						isInitial = false;
					}
				});
				socket.addEventListener("close", (event) => {
					if (event.code === PreviewWatchUnavailableCloseCode) {
						dispose();
						handleUnavailable();
					}
				});
				return socket;
			},
			onOpen() {
				setWatch((prev) =>
					prev.status === "reconnecting"
						? { ...prev, status: undefined }
						: prev,
				);
			},
			onDisconnect() {
				setWatch((prev) => ({ ...prev, status: "reconnecting" }));
			},
		});
		return dispose;
	}, [shouldWatch, workspaceId, agentName, previewSlug]);

	let switchLabel = "Auto-refresh";
	let switchTitle: string | undefined;
	if (autoRefresh && watch.status === "reconnecting") {
		switchLabel = "Auto-refresh (reconnecting)";
		switchTitle = "Preview file watcher disconnected; retrying";
	} else if (watch.truncated) {
		switchLabel = "Auto-refresh (partial)";
		switchTitle =
			"Some subdirectories are excluded or exceed the watch limit and will not trigger auto-refresh";
	}

	return (
		<PreviewFrame
			key={reloadCount}
			workspaceId={workspaceId}
			preview={preview}
			title={title}
			revision={watch.changes}
			toolbarActions={
				watch.revision !== undefined && (
					<label
						className="flex cursor-pointer items-center gap-1.5 px-1 text-xs text-content-secondary"
						title={switchTitle}
					>
						{switchLabel}
						<Switch
							size="sm"
							checked={autoRefresh}
							onCheckedChange={setAutoRefresh}
						/>
					</label>
				)
			}
		/>
	);
};
