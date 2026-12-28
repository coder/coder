import { useEffect, useEffectEvent, useRef } from "react";
import { useQueryClient } from "react-query";
import { API } from "#/api/api";
import { invalidateChatEntity } from "#/api/queries/chats";
import { workspaceBuildByIdKey } from "#/api/queries/workspaceBuilds";
import { workspaceByIdKey } from "#/api/queries/workspaces";
import type * as TypesGen from "#/api/typesGenerated";
import {
	isChatAgentBindingUnresolved,
	isWatchedWorkspaceViewUnchanged,
} from "./watchedWorkspace";

export function useWorkspaceWatch({
	workspaceId,
	agentId,
	chatAgentId,
}: {
	workspaceId: string | undefined;
	agentId: string;
	chatAgentId: string | undefined;
}): void {
	const queryClient = useQueryClient();
	const agentBindingRefetchKeyRef = useRef<string | undefined>(undefined);
	// Subscribe to live workspace updates so that agent status changes
	// (e.g. connected/disconnected) are reflected without a page refresh.
	const applyWatchedWorkspaceUpdate = useEffectEvent(
		(watchedWorkspaceId: string, next: TypesGen.Workspace) => {
			const previousBuild = queryClient.getQueryData<TypesGen.Workspace>(
				workspaceByIdKey(watchedWorkspaceId),
			)?.latest_build;
			if (previousBuild && previousBuild.id !== next.latest_build.id) {
				// Open tool calls still need the previous build after the workspace advances.
				queryClient.setQueryData(
					workspaceBuildByIdKey(previousBuild.id),
					previousBuild,
				);
			}
			queryClient.setQueryData<TypesGen.Workspace | undefined>(
				workspaceByIdKey(watchedWorkspaceId),
				(prev) => {
					// Return the same reference when nothing the UI
					// reads has changed. This prevents react-query
					// from notifying subscribers and avoids a full
					// AgentChatPage re-render on every heartbeat.
					if (
						prev &&
						isWatchedWorkspaceViewUnchanged(prev, next, chatAgentId)
					) {
						return prev;
					}
					return next;
				},
			);
			// Refetch once per chat/build/binding key for immediate repair
			// after a rebuild; the chat query's refetchInterval owns retries
			// when repair fails, so the latch never blocks recovery.
			if (!isChatAgentBindingUnresolved(next, chatAgentId)) {
				return;
			}
			const refetchKey = `${agentId}:${next.latest_build.id}:${chatAgentId ?? ""}`;
			if (agentBindingRefetchKeyRef.current === refetchKey) {
				return;
			}
			agentBindingRefetchKeyRef.current = refetchKey;
			void invalidateChatEntity(queryClient, agentId);
		},
	);
	useEffect(() => {
		if (!workspaceId) {
			return;
		}
		return API.streams.watchWorkspace(workspaceId, {
			onMessage(next) {
				// Each connection's full snapshot covers missed updates; an older
				// HTTP response must not replace it.
				void queryClient.cancelQueries({
					queryKey: workspaceByIdKey(workspaceId),
					exact: true,
				});
				applyWatchedWorkspaceUpdate(workspaceId, next);
			},
			onError(error) {
				console.warn("Ignored an invalid workspace update:", error);
			},
		}).dispose;
	}, [workspaceId, queryClient]);
}
