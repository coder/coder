import type { ChatProjectMemory } from "#/api/typesGenerated";
import { DATE_FORMAT, formatDateTime, parseDate } from "#/utils/time";
import { Response } from "../Response";
import { ToolCall } from "./ToolCall";
import {
	asRecord,
	asString,
	getResultErrorMessage,
	parseArgs,
	parseArray,
	type ToolStatus,
} from "./utils";

type Memory = Pick<ChatProjectMemory, "name" | "description" | "body"> & {
	createdByUsername: string;
	createdAt: Date | undefined;
};

// Older results give deleted memories as bare names.
const parseMemory = (value: unknown): Memory | null => {
	const rec = typeof value === "string" ? { name: value } : asRecord(value);
	const name = asString(rec?.name).trim().toLowerCase();
	if (!rec || !name) {
		return null;
	}

	return {
		name,
		description: asString(rec.description).trim(),
		body: asString(rec.body).trim(),
		createdByUsername: asString(rec.created_by),
		createdAt: parseDate(asString(rec.created_at)),
	};
};

type MemoryDetailProps = {
	memory: Memory;
};

const MemoryDetail: React.FC<MemoryDetailProps> = ({ memory }) => {
	const { name, description, body, createdByUsername, createdAt } = memory;

	return (
		<ToolCall.Scrollable
			className="mt-1.5 rounded-md border"
			viewportClassName="max-h-64"
			ariaLabel={`Details of memory ${name}`}
		>
			<div className="space-y-2 px-3 py-2">
				<Response>{body || description}</Response>
				<p className="wrap-anywhere text-xs text-content-secondary">
					{name}
					{createdByUsername && `, saved by ${createdByUsername}`}
					{createdByUsername &&
						createdAt &&
						` on ${formatDateTime(createdAt, DATE_FORMAT.MEDIUM_DATE)}`}
				</p>
			</div>
		</ToolCall.Scrollable>
	);
};

const formatMemoryLabel = (action: string, memory: Memory | null) => {
	if (!memory) {
		return action;
	}
	return memory.description
		? `${action}: ${memory.description}`
		: `${action} ${memory.name}`;
};

type MemoryRowProps = {
	toolName: string;
	action: string;
	memory?: Memory | null;
	status: ToolStatus;
	isError: boolean;
	errorMessage?: string;
	children?: React.ReactNode;
};

const MemoryRow: React.FC<MemoryRowProps> = ({
	toolName,
	action,
	memory = null,
	status,
	isError,
	errorMessage,
	children,
}) => {
	const isRunning = status === "running";
	const fact = memory?.description;
	const labelText = formatMemoryLabel(action, memory);

	// ToolCall.Label shimmers only plain strings, so running rows pass one.
	let label: React.ReactNode = labelText;
	if (isRunning && !fact) {
		label = `${labelText}…`;
	} else if (!isRunning && !isError && fact) {
		label = (
			<>
				{action}: <span className="text-content-primary">{fact}</span>
			</>
		);
	}

	let content = children;
	if (isRunning) {
		content = null;
	} else if (isError) {
		content = errorMessage && (
			<ToolCall.ErrorDetail>{errorMessage}</ToolCall.ErrorDetail>
		);
	} else if (!children && memory && (memory.body || fact)) {
		content = <MemoryDetail memory={memory} />;
	}

	return (
		<ToolCall.Root
			className="w-full"
			status={status}
			isError={isError}
			errorMessage={errorMessage || action}
			hasContent={Boolean(content)}
		>
			<ToolCall.Header iconName={toolName} label={label} />
			<ToolCall.Content>{content}</ToolCall.Content>
		</ToolCall.Root>
	);
};

type MemoryToolProps = {
	name: string;
	status: ToolStatus;
	args: unknown;
	result: unknown;
	isError: boolean;
};

type VerbForms = { running: string; finished: string; base: string };

const memoryVerbs: Record<string, VerbForms> = {
	read_memory: { running: "Reading", finished: "Read", base: "read" },
	save_memory: { running: "Saving", finished: "Saved", base: "save" },
	delete_memory: { running: "Deleting", finished: "Deleted", base: "delete" },
};

/** Renders a `read_memory`, `save_memory`, or `delete_memory` call. */
export const MemoryTool: React.FC<MemoryToolProps> = ({
	name,
	status,
	args,
	result,
	isError,
}) => {
	const verb = memoryVerbs[name];
	let action = `${verb.finished} memory`;
	if (status === "running") {
		action = `${verb.running} memory`;
	} else if (isError) {
		action = `Failed to ${verb.base} memory`;
	}

	const input = parseArgs(args);
	const output = isError ? null : asRecord(result);
	// Read and delete calls carry only a name, so their fact comes from the
	// result. A save result has no memory content.
	const memory = parseMemory(
		name === "save_memory" ? input : (output?.deleted ?? output ?? input),
	);

	return (
		<MemoryRow
			toolName={name}
			action={action}
			memory={memory}
			status={status}
			isError={isError}
			errorMessage={getResultErrorMessage(result, true)}
		/>
	);
};

const formatMemoryCount = (count: number) =>
	`${count} ${count === 1 ? "memory" : "memories"}`;

const formatConsolidation = (savedCount: number, deletedCount: number) => {
	if (deletedCount === 0) {
		return `Saved ${formatMemoryCount(savedCount)}`;
	}
	if (savedCount === 0) {
		return `Deleted ${formatMemoryCount(deletedCount)}`;
	}

	const replaced = `Replaced ${formatMemoryCount(deletedCount)}`;
	return savedCount === 1 ? replaced : `${replaced} with ${savedCount}`;
};

/**
 * Renders a `consolidate_memory` call. Replacing a memory under the same name
 * gets one row; other changes list every saved and deleted memory.
 */
export const ConsolidateMemoryTool: React.FC<MemoryToolProps> = ({
	name,
	status,
	args,
	result,
	isError,
}) => {
	const rowProps = { toolName: name, status, isError };
	if (status === "running") {
		return <MemoryRow {...rowProps} action="Consolidating memories" />;
	}
	if (isError) {
		return (
			<MemoryRow
				{...rowProps}
				action="Failed to consolidate memories"
				errorMessage={getResultErrorMessage(result, true)}
			/>
		);
	}

	const saved = parseArray(parseArgs(args)?.save, parseMemory) ?? [];
	const deleted = parseArray(asRecord(result)?.deleted, parseMemory) ?? [];
	const savedMemory = saved.length === 1 ? saved[0] : undefined;

	if (deleted.length === 1 && deleted[0].name === savedMemory?.name) {
		return (
			<MemoryRow {...rowProps} action="Updated memory" memory={savedMemory} />
		);
	}

	return (
		<MemoryRow
			{...rowProps}
			action={formatConsolidation(saved.length, deleted.length)}
			memory={savedMemory}
		>
			<div className="space-y-1 py-0.5 pl-6">
				{saved.map((memory) => (
					<MemoryRow
						{...rowProps}
						key={`saved-${memory.name}`}
						toolName="save_memory"
						action="Saved memory"
						memory={memory}
					/>
				))}
				{deleted.map((memory) => (
					<MemoryRow
						{...rowProps}
						key={`deleted-${memory.name}`}
						toolName="delete_memory"
						action="Deleted memory"
						memory={memory}
					/>
				))}
			</div>
		</MemoryRow>
	);
};
