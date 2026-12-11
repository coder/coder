import type React from "react";
import { useEffect, useId, useState } from "react";
import { useQuery } from "react-query";
import { watchAppPreview } from "#/api/api";
import { previewAddress } from "#/api/queries/previews";
import {
	type AppPreviewSignInRequest,
	PreviewWatchUnavailableCloseCode,
} from "#/api/typesGenerated";
import { Switch } from "#/components/Switch/Switch";
import { useProxy } from "#/contexts/ProxyContext";
import { createReconnectingWebSocket } from "#/utils/reconnectingWebSocket";
import { PreviewFrame } from "./PreviewFrame";

type WatchedPreviewFrameProps = {
	workspaceId: string;
	preview: Omit<AppPreviewSignInRequest, "region_id">;
	title: string;
	visible: boolean;
	/** Changing it reloads the preview frame without resetting auto-refresh state. */
	reloadCount?: number;
};

/**
 * Renders a port or file preview via PreviewFrame and, when the preview is
 * watchable, streams on-disk revision updates while visible and enabled.
 */
export const WatchedPreviewFrame: React.FC<WatchedPreviewFrameProps> = ({
	workspaceId,
	preview,
	title,
	visible,
	reloadCount = 0,
}) => {
	const switchId = useId();
	const { proxy } = useProxy();
	const addressQuery = useQuery(
		previewAddress(workspaceId, { ...preview, region_id: proxy.proxy?.id }),
	);
	const watchable = Boolean(addressQuery.data?.watchable);
	const [autoRefresh, setAutoRefresh] = useState(true);
	const [watchState, setWatchState] = useState<{
		forReload?: number;
		initial?: string;
		current?: string;
		unavailable?: boolean;
		disconnected?: boolean;
		truncated?: boolean;
	}>({});
	// Clear 4004 unavailability when open_preview reloads the tab (e.g. after
	// an agent restart re-publishes the preview).
	const unavailable =
		Boolean(watchState.unavailable) && watchState.forReload === reloadCount;
	const canWatch = watchable && !unavailable;
	const shouldWatch = canWatch && visible && autoRefresh;

	useEffect(() => {
		if (!shouldWatch) {
			return;
		}
		const dispose = createReconnectingWebSocket({
			connect() {
				const socket = watchAppPreview(
					workspaceId,
					preview.agent_name,
					preview.preview_slug,
				);
				socket.addEventListener("message", (event) => {
					if (event.parseError) {
						return;
					}
					const { revision: next, truncated } = event.parsedMessage;
					if (!next) {
						return;
					}
					setWatchState((prev) => {
						if (prev.initial === undefined) {
							return { initial: next, current: next, truncated };
						}
						if (
							prev.current === next &&
							prev.truncated === truncated &&
							!prev.disconnected
						) {
							return prev;
						}
						return { initial: prev.initial, current: next, truncated };
					});
				});
				socket.addEventListener("close", (event) => {
					if (event.code === PreviewWatchUnavailableCloseCode) {
						dispose();
						setWatchState((prev) => ({
							...prev,
							forReload: reloadCount,
							unavailable: true,
							disconnected: false,
						}));
					}
				});
				return socket;
			},
			onOpen() {
				setWatchState((prev) =>
					prev.disconnected ? { ...prev, disconnected: false } : prev,
				);
			},
			onDisconnect() {
				setWatchState((prev) =>
					prev.disconnected ? prev : { ...prev, disconnected: true },
				);
			},
		});
		return dispose;
	}, [
		shouldWatch,
		workspaceId,
		preview.agent_name,
		preview.preview_slug,
		reloadCount,
	]);

	// Keep revision undefined while the disk matches the first snapshot so the
	// initial watch handshake does not remount the freshly loaded iframe.
	const watchRevision =
		watchState.current !== watchState.initial ? watchState.current : undefined;
	const revision = `${reloadCount}-${watchRevision ?? ""}`;

	let switchLabel = "Auto-refresh";
	let switchTitle: string | undefined;
	if (autoRefresh && watchState.disconnected) {
		switchLabel = "Auto-refresh (reconnecting)";
		switchTitle = "Preview file watcher disconnected; retrying";
	} else if (watchState.truncated) {
		switchLabel = "Auto-refresh (partial)";
		switchTitle =
			"Some subdirectories are excluded or exceed the watch limit and will not trigger auto-refresh";
	}

	return (
		<PreviewFrame
			workspaceId={workspaceId}
			preview={preview}
			title={title}
			revision={revision}
			toolbarActions={
				canWatch && (
					<label
						htmlFor={switchId}
						className="flex cursor-pointer items-center gap-1.5 px-1 text-xs text-content-secondary"
						title={switchTitle}
					>
						<span>{switchLabel}</span>
						<Switch
							id={switchId}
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
