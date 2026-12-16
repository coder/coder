import { useEffect, useRef, useState } from "react";
import { watchBuildLogsByBuildId } from "#/api/api";
import type { ProvisionerJobLog } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";

export const useWorkspaceBuildLogStream = (
	// buildId is optional because sometimes the build is not loaded yet
	buildId: string | undefined,
	enabled = true,
) => {
	const [stream, setStream] = useState<{
		buildId: string;
		logs?: ProvisionerJobLog[];
		status?: "closed" | "error";
	}>();
	const socket = useRef<WebSocket>(undefined);

	useEffect(() => {
		if (!buildId || !enabled) {
			socket.current?.close();
			return;
		}

		// Every time this hook is called reset the values
		setStream(undefined);
		let active = true;

		socket.current = watchBuildLogsByBuildId(buildId, {
			// Retrieve all the logs
			after: -1,
			onMessage: (log) => {
				if (!active) return;
				setStream((previous) => ({
					buildId,
					logs:
						previous?.buildId === buildId
							? [...(previous.logs ?? []), log]
							: [log],
				}));
			},
			onDone: () => {
				if (!active) return;
				setStream((previous) =>
					previous?.buildId === buildId
						? { ...previous, status: previous.status ?? "closed" }
						: { buildId, status: "closed" },
				);
			},
			onError: () => {
				if (!active) return;
				setStream((previous) => ({
					buildId,
					logs: previous?.buildId === buildId ? previous.logs : undefined,
					status: "error",
				}));
				toast.error(`Error on getting "${buildId}" build logs.`);
			},
		});

		return () => {
			active = false;
			socket.current?.close();
		};
	}, [buildId, enabled]);

	return stream?.buildId === buildId ? stream : undefined;
};

export const useWorkspaceBuildLogs = (
	buildId: string | undefined,
	enabled = true,
) => useWorkspaceBuildLogStream(buildId, enabled)?.logs;
