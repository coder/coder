import { useEffect, useEffectEvent, useRef, useState } from "react";
import { useMutation } from "react-query";
import { connectMCPServerOAuth2 } from "#/api/queries/chats";
import type { MCPServerConfig } from "#/api/typesGenerated";

type UseMCPOAuthFlowOptions = {
	organizationId?: string;
	// The user the sign-in is saved for.
	userId: string;
	// Called for every same-origin completion message, regardless of
	// which flow (if any) produced it, so callers can refresh server
	// state.
	onAuthComplete?: (serverId: string) => void;
	// Called only for a completion posted by the initiating popup for
	// the initiating server.
	onFlowSuccess: (server: MCPServerConfig) => void;
	onStartError: (server: MCPServerConfig, error: unknown) => void;
};

type MCPOAuthFlow = {
	connectingServerId: string | null;
	connect: (server: MCPServerConfig) => void;
};

/**
 * Runs the MCP server OAuth2 popup flow: opens the consent popup,
 * listens for the completion message coderd's callback page posts to
 * the opener, and reports success only for the initiating popup and
 * server.
 */
export const useMCPOAuthFlow = ({
	organizationId,
	userId,
	onAuthComplete,
	onFlowSuccess,
	onStartError,
}: UseMCPOAuthFlowOptions): MCPOAuthFlow => {
	const connectMutation = useMutation(connectMCPServerOAuth2());
	const [connectingServerId, setConnectingServerId] = useState<string | null>(
		null,
	);
	// Correlates a completion message with the initiating flow.
	// Retained after popup close: the callback page posts before
	// closing, and the close poll can run before the queued message is
	// dispatched.
	const flowRef = useRef<{ popup: Window; server: MCPServerConfig } | null>(
		null,
	);

	const handleAuthComplete = useEffectEvent(
		(serverID: string, source: MessageEventSource | null) => {
			onAuthComplete?.(serverID);
			// Only a message from the initiating popup for the initiating
			// server counts as flow success.
			const flow = flowRef.current;
			if (!flow || source !== flow.popup || serverID !== flow.server.id) {
				return;
			}
			flowRef.current = null;
			setConnectingServerId(null);
			onFlowSuccess(flow.server);
		},
	);

	useEffect(() => {
		const handler = (event: MessageEvent) => {
			if (event.origin !== location.origin) return;
			if (
				event.data?.type === "mcp-oauth2-complete" &&
				typeof event.data.serverID === "string"
			) {
				handleAuthComplete(event.data.serverID, event.source);
			}
		};
		window.addEventListener("message", handler);
		return () => window.removeEventListener("message", handler);
	}, []);

	// Clear only the connecting indicator when the popup closes; the
	// flow ref stays so a completion message posted before close still
	// correlates.
	useEffect(() => {
		if (!connectingServerId || !flowRef.current) return;
		const interval = setInterval(() => {
			if (flowRef.current?.popup.closed) {
				setConnectingServerId(null);
			}
		}, 500);
		return () => {
			clearInterval(interval);
			const popup = flowRef.current?.popup;
			if (popup && !popup.closed) {
				popup.close();
				flowRef.current = null;
			}
		};
	}, [connectingServerId]);

	const connect = (server: MCPServerConfig) => {
		if (!organizationId) {
			return;
		}
		// The popup opens inside the click: after the request, the click's
		// activation may have expired and the browser blocks the popup.
		const popup = window.open("about:blank", "_blank", "width=900,height=600");
		// A blocked popup (window.open returns null) must not enter the
		// connecting state; nothing would ever clear it.
		if (!popup) {
			flowRef.current = null;
			setConnectingServerId(null);
			return;
		}
		flowRef.current = { popup, server };
		setConnectingServerId(server.id);
		connectMutation.mutate(
			{ organizationId, serverId: server.id, userId },
			{
				onSuccess: ({ url }) => {
					popup.location.href = url;
				},
				onError: (error) => {
					popup.close();
					flowRef.current = null;
					setConnectingServerId(null);
					onStartError(server, error);
				},
			},
		);
	};

	return { connectingServerId, connect };
};
