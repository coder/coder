import type { Workspace, WorkspaceAgentMetadata } from "./typesGenerated";

/** Recognize a JSON object, excluding null and arrays. */
export function isRecord(value: unknown): value is Record<string, unknown> {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** Validates workspace identity and essential build fields, not the full API schema. */
export function isWorkspaceSnapshot(data: unknown): data is Workspace {
	if (!isRecord(data) || typeof data.id !== "string") return false;
	const build = data.latest_build;
	return (
		isRecord(build) &&
		typeof build.id === "string" &&
		typeof build.status === "string" &&
		isRecord(build.job) &&
		typeof build.job.status === "string" &&
		Array.isArray(build.resources)
	);
}

function isMetadataDescription(value: unknown) {
	return (
		isRecord(value) &&
		typeof value.key === "string" &&
		typeof value.display_name === "string" &&
		typeof value.interval === "number" &&
		typeof value.timeout === "number"
	);
}

function isMetadataResult(value: unknown) {
	return (
		isRecord(value) &&
		typeof value.age === "number" &&
		typeof value.collected_at === "string" &&
		typeof value.value === "string" &&
		typeof value.error === "string"
	);
}

/** An empty snapshot is valid, but one incomplete reading invalidates the entire batch. */
export function isMetadataSnapshot(
	data: unknown,
): data is WorkspaceAgentMetadata[] {
	return (
		Array.isArray(data) &&
		data.every(
			(item: unknown) =>
				isRecord(item) &&
				isMetadataDescription(item.description) &&
				isMetadataResult(item.result),
		)
	);
}
