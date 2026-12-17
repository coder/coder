import { useEffect, useEffectEvent, useState } from "react";
import { API } from "#/api/api";
import type { FoundationBuild, ProvisionerJobLog } from "#/api/typesGenerated";
import { isActiveFoundationBuild } from "./foundationBuildStatus";

const reconnectDelay = 1_000;
const maxQuietReconnects = 5;

/** The logs held for a build, and its stream of them. */
type BuildLogs = {
	buildId: string;
	logs: ProvisionerJobLog[];
	hasFailed: boolean;
	stream: LogStream;
};

/** A build's logs as the page shows them. */
type FoundationBuildLogs = {
	/** Undefined until the first log arrives or the stream closes. */
	logs: ProvisionerJobLog[] | undefined;
	/** Whether the stream failed since the last log it received. */
	hasFailed: boolean;
};

/**
 * A stream of a build's logs. A new object on every reconnect, so that the
 * effect opens the stream again.
 */
type LogStream = {
	/** The streams in a row that closed without a new log. */
	quietCloses: number;
};

const firstStream: LogStream = { quietCloses: 0 };

/**
 * Follows a build's logs from its first log. Each stream starts after the last
 * log held for the build. While the build is active, a stream that closes is
 * opened again, with a longer wait each time it closed without a new log.
 *
 * @param build The live read of the build; undefined until it is read
 */
export const useFoundationBuildLogs = (
	organization: string,
	foundation: string,
	build: FoundationBuild | undefined,
): FoundationBuildLogs => {
	const buildId = build?.id;
	const isActive = build !== undefined && isActiveFoundationBuild(build);
	const [buildLogs, setBuildLogs] = useState<BuildLogs>();
	const shown = buildLogs?.buildId === buildId ? buildLogs : undefined;
	const stream = shown?.stream ?? firstStream;
	const isBuildActive = useEffectEvent(() => isActive);
	const lastHeldLogId = useEffectEvent(() => shown?.logs.at(-1)?.id ?? -1);

	useEffect(() => {
		if (!buildId) {
			return;
		}
		let hasNewLog = false;
		let isDisposed = false;
		let reconnect: ReturnType<typeof setTimeout> | undefined;
		const update = (change: (previous: BuildLogs) => BuildLogs) => {
			setBuildLogs((previous) =>
				change(
					previous?.buildId === buildId
						? previous
						: { buildId, logs: [], hasFailed: false, stream },
				),
			);
		};
		/** Holds an empty list for the build while it holds no logs. */
		const seedHeldLogs = () => update((previous) => previous);
		const socket = API.experimental.watchFoundationBuildLogs(
			organization,
			foundation,
			buildId,
			{ after: lastHeldLogId() },
		);
		socket.addEventListener("message", ({ parsedMessage: log }) => {
			if (isDisposed || !log) {
				return;
			}
			hasNewLog = true;
			update((previous) => ({
				...previous,
				logs: [...previous.logs, log],
				hasFailed: false,
			}));
		});
		socket.addEventListener("error", () => {
			if (isDisposed) {
				return;
			}
			update((previous) => ({ ...previous, hasFailed: true }));
		});
		socket.addEventListener("close", () => {
			if (isDisposed) {
				return;
			}
			seedHeldLogs();
			const quietCloses = hasNewLog ? 0 : stream.quietCloses + 1;
			if (isBuildActive() && quietCloses <= maxQuietReconnects) {
				reconnect = setTimeout(
					() =>
						update((previous) => ({
							...previous,
							stream: { quietCloses },
						})),
					reconnectDelay * 2 ** Math.max(quietCloses - 1, 0),
				);
			}
		});

		return () => {
			isDisposed = true;
			clearTimeout(reconnect);
			socket.close();
		};
	}, [organization, foundation, buildId, stream]);

	return shown
		? { logs: shown.logs, hasFailed: shown.hasFailed }
		: { logs: undefined, hasFailed: false };
};
