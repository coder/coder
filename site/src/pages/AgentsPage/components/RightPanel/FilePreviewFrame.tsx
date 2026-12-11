import type React from "react";
import { useEffect, useId, useState } from "react";
import { useQuery } from "react-query";
import { watchAppPreview } from "#/api/api";
import { previewAddress } from "#/api/queries/previews";
import type { AppPreviewSignInRequest } from "#/api/typesGenerated";
import { Switch } from "#/components/Switch/Switch";
import { useProxy } from "#/contexts/ProxyContext";
import { createReconnectingWebSocket } from "#/utils/reconnectingWebSocket";
import { PreviewFrame } from "./PreviewFrame";

// Close code from coderd/apppreviews.go when the preview is unpublished or the
// workspace agent does not support watching.
const previewWatchUnavailableCloseCode = 4004;

type FilePreviewFrameProps = {
	workspaceId: string;
	preview: Omit<AppPreviewSignInRequest, "region_id">;
	title: string;
	visible: boolean;
};

/**
 * Watches a watchable preview for on-disk revision changes while visible and
 * auto-refresh is enabled, passing the server revision and switch into
 * PreviewFrame.
 */
export const FilePreviewFrame: React.FC<FilePreviewFrameProps> = ({
	workspaceId,
	preview,
	title,
	visible,
}) => {
	const switchId = useId();
	const { proxy } = useProxy();
	const addressQuery = useQuery(
		previewAddress(workspaceId, { ...preview, region_id: proxy.proxy?.id }),
	);
	const watchable = Boolean(addressQuery.data?.watchable);
	const [autoRefresh, setAutoRefresh] = useState(true);
	const [watchState, setWatchState] = useState<{
		initial?: string;
		current?: string;
	}>({});
	const shouldWatch = watchable && visible && autoRefresh;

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
					const next = event.parseError
						? undefined
						: event.parsedMessage.revision;
					if (!next) {
						return;
					}
					setWatchState((prev) => {
						if (prev.initial === undefined) {
							return { initial: next, current: next };
						}
						if (prev.current === next) {
							return prev;
						}
						return { initial: prev.initial, current: next };
					});
				});
				socket.addEventListener("close", (event) => {
					if (event.code === previewWatchUnavailableCloseCode) {
						dispose();
					}
				});
				return socket;
			},
		});
		return dispose;
	}, [shouldWatch, workspaceId, preview.agent_name, preview.preview_slug]);

	// Keep revision undefined while the disk matches the first snapshot so the
	// initial watch handshake does not remount the freshly loaded iframe.
	const revision =
		watchState.current !== watchState.initial ? watchState.current : undefined;

	return (
		<PreviewFrame
			workspaceId={workspaceId}
			preview={preview}
			title={title}
			revision={revision}
			toolbarActions={
				watchable && (
					<label
						htmlFor={switchId}
						className="flex cursor-pointer items-center gap-1.5 px-1 text-xs text-content-secondary"
					>
						<span>Auto-refresh</span>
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
