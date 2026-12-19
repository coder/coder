import {
	type GetInboxNotificationResponse,
	type InboxNotification,
	type InboxNotificationAction,
	LogLevels,
	LogSources,
	type ProvisionerJobLog,
	type Workspace,
	type WorkspaceAgentLog,
	type WorkspaceAgentMetadata,
} from "./typesGenerated";

/** Recognize a JSON object, excluding null and arrays. */
export function isRecord(value: unknown): value is Record<string, unknown> {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

// Unlike isUUID, the Go API accepts all UUID versions and variants.
const canonicalUUID =
	/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

function matchesWorkspaceId(requested: string, actual: string) {
	if (requested === actual) return true;
	if (!canonicalUUID.test(actual)) return false;
	const id = requested.toLowerCase();
	return (
		id === actual ||
		id === actual.replaceAll("-", "") ||
		id === `{${actual}}` ||
		id === `urn:uuid:${actual}`
	);
}

/** Check the watched workspace identity and essential build fields, not the full API schema. */
export function isWorkspaceSnapshot(
	data: unknown,
	workspaceId: string,
): data is Workspace {
	if (
		!isRecord(data) ||
		typeof data.id !== "string" ||
		!matchesWorkspaceId(workspaceId, data.id)
	)
		return false;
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

function hasLogFields(value: unknown): value is Record<string, unknown> {
	return (
		isRecord(value) &&
		Number.isSafeInteger(value.id) &&
		typeof value.output === "string" &&
		typeof value.created_at === "string"
	);
}

/** Check the fields used to group and display a build log before advancing its cursor. */
export function isBuildLog(value: unknown): value is ProvisionerJobLog {
	return (
		hasLogFields(value) &&
		typeof value.stage === "string" &&
		LogLevels.some((level) => level === value.log_level) &&
		LogSources.some((source) => source === value.log_source)
	);
}

/** Check an agent log entry, including its source and severity. */
export function isAgentLog(value: unknown): value is WorkspaceAgentLog {
	return (
		hasLogFields(value) &&
		LogLevels.some((level) => level === value.level) &&
		typeof value.source_id === "string"
	);
}

function isInboxAction(value: unknown): value is InboxNotificationAction {
	return (
		isRecord(value) &&
		typeof value.label === "string" &&
		typeof value.url === "string"
	);
}

function hasNotificationFields(
	value: Record<string, unknown>,
): value is Record<string, unknown> &
	Omit<InboxNotification, "actions" | "targets"> {
	return (
		typeof value.id === "string" &&
		value.id.length > 0 &&
		typeof value.user_id === "string" &&
		typeof value.template_id === "string" &&
		typeof value.title === "string" &&
		typeof value.content === "string" &&
		typeof value.icon === "string" &&
		typeof value.created_at === "string" &&
		(value.read_at === null || typeof value.read_at === "string")
	);
}

/** Decode a live inbox event, normalizing Go nil slices to empty lists. */
export function decodeInboxEvent(
	data: unknown,
): GetInboxNotificationResponse | undefined {
	if (!isRecord(data) || !isRecord(data.notification)) return;
	const { notification, unread_count } = data;
	if (
		!Number.isSafeInteger(unread_count) ||
		typeof unread_count !== "number" ||
		unread_count < 0
	) {
		return;
	}
	if (!hasNotificationFields(notification)) return;
	const actions = notification.actions === null ? [] : notification.actions;
	const targets = notification.targets === null ? [] : notification.targets;
	if (!Array.isArray(actions) || !actions.every(isInboxAction)) return;
	if (
		!Array.isArray(targets) ||
		!targets.every((id: unknown) => typeof id === "string")
	)
		return;
	return { unread_count, notification: { ...notification, actions, targets } };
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
