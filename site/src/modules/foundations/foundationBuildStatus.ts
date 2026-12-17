import type { FoundationBuild } from "#/api/typesGenerated";
import { timeFrom } from "#/utils/time";

/** Whether a build's job is pending, running or canceling. */
export const isActiveFoundationBuild = (
	build: Pick<FoundationBuild, "job">,
): boolean => {
	const { status } = build.job;
	return status === "pending" || status === "running" || status === "canceling";
};

/** Says where a build's job stands, such as "Waiting for a provisioner." */
export const foundationBuildStatusText = (
	build: FoundationBuild,
	now: Date,
): string => {
	switch (build.job.status) {
		case "pending":
			return build.action === "destroy"
				? "Waiting for a provisioner. Workspace starts get no outputs from the moment it was created."
				: "Waiting for a provisioner.";
		case "running":
			return build.job.worker_id && build.last_heartbeat_at
				? `Running. Provisioner last heard from ${timeFrom(build.last_heartbeat_at, now)}.`
				: "Running.";
		case "canceling":
			return "Cancel requested.";
		case "succeeded":
			return "Succeeded.";
		case "failed":
			return "Failed.";
		case "canceled":
			return "Canceled.";
		case "unknown":
			return "Status unknown.";
	}
};

/** When a build finished, or when it last changed while it runs. */
export const foundationBuildFinishedAt = (build: FoundationBuild): string => {
	return build.job.completed_at ?? build.updated_at;
};
