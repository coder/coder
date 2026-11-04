import { useEffect, useEffectEvent, useState } from "react";
import { useQueryClient } from "react-query";
import { watchFoundationBuildLogs } from "#/api/api";
import { invalidateFinishedFoundationBuild } from "#/api/queries/foundations";
import type { FoundationBuild, ProvisionerJobLog } from "#/api/typesGenerated";
import { isFoundationBuildActive } from "#/modules/foundations/builds";

type FoundationBuildLogs = {
	/** Undefined until the first log arrives or the stream closes empty. */
	logs: ProvisionerJobLog[] | undefined;
	streamFailed: boolean;
};

/**
 * Streams a foundation build's logs. The server replays stored logs first and
 * closes the stream once the build finishes, which refreshes what the build
 * changed.
 */
export const useFoundationBuildLogs = (
	build: FoundationBuild | undefined,
): FoundationBuildLogs => {
	const queryClient = useQueryClient();
	const [logs, setLogs] = useState<ProvisionerJobLog[]>();
	const [streamFailed, setStreamFailed] = useState(false);
	const foundationId = build?.foundation_id;
	const buildId = build?.id;
	const [streamedBuildId, setStreamedBuildId] = useState(buildId);
	if (streamedBuildId !== buildId) {
		setStreamedBuildId(buildId);
		setLogs(undefined);
		setStreamFailed(false);
	}

	const readBuild = useEffectEvent(() => build);

	useEffect(() => {
		const streamedBuild = readBuild();
		if (!foundationId || !buildId || !streamedBuild) {
			return;
		}
		// Polling can see the build finish before its stream closes, so whether
		// the close means the build finished is decided when the stream opens.
		const wasActive = isFoundationBuildActive(streamedBuild);
		let isDisposed = false;
		const socket = watchFoundationBuildLogs(foundationId, buildId, {
			onMessage: (log) => setLogs((current) => [...(current ?? []), log]),
			onDone: () => {
				if (isDisposed) {
					return;
				}
				setLogs((current) => current ?? []);
				if (wasActive) {
					void invalidateFinishedFoundationBuild(queryClient, streamedBuild);
				}
			},
			onError: () => setStreamFailed(true),
		});
		return () => {
			isDisposed = true;
			socket.close();
		};
	}, [foundationId, buildId, queryClient]);

	return { logs, streamFailed };
};
