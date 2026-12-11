import type React from "react";
import { useEffect, useEffectEvent, useId, useState } from "react";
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

	const handleWatchMessage = useEffectEvent(
		(next: string, truncated: boolean | undefined, isInitial: boolean) => {
			setWatchState((prev) => {
				const rebaseline =
					prev.initial === undefined ||
					(isInitial && prev.forReload !== reloadCount);
				if (rebaseline) {
					return {
						forReload: reloadCount,
						initial: next,
						current: next,
						truncated,
					};
				}
				if (
					prev.forReload === reloadCount &&
					prev.current === next &&
					prev.truncated === truncated &&
					!prev.disconnected
				) {
					return prev;
				}
				return {
					forReload: reloadCount,
					initial: prev.forReload === reloadCount ? prev.initial : prev.current,
					current: next,
					truncated,
				};
			});
		},
	);

	const handleWatchUnavailable = useEffectEvent(() => {
		setWatchState((prev) => ({
			...prev,
			forReload: reloadCount,
			unavailable: true,
			disconnected: false,
		}));
	});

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
				let receivedInitial = false;
				socket.addEventListener("message", (event) => {
					if (event.parseError || !event.parsedMessage.revision) {
						return;
					}
					const isInitial = !receivedInitial;
					receivedInitial = true;
					handleWatchMessage(
						event.parsedMessage.revision,
						event.parsedMessage.truncated,
						isInitial,
					);
				});
				socket.addEventListener("close", (event) => {
					if (event.code === PreviewWatchUnavailableCloseCode) {
						dispose();
						handleWatchUnavailable();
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
	}, [shouldWatch, workspaceId, preview.agent_name, preview.preview_slug]);

	// Keep revision undefined while the disk matches the first snapshot for the
	// current reloadCount so initial handshakes and reloadCount bumps don't double-remount.
	const watchRevision =
		watchState.forReload === reloadCount &&
		watchState.current !== watchState.initial
			? watchState.current
			: undefined;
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
