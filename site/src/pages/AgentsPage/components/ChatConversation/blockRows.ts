import type * as TypesGen from "#/api/typesGenerated";
import type { MergedTool, RenderBlock } from "./types";

type ContentRow =
	| { type: "response"; text: string; isStreaming: boolean }
	| { type: "thinking"; text: string; isStreaming: boolean }
	| { type: "file-reference"; block: TypesGen.ChatFileReferencePart }
	| { type: "file"; block: TypesGen.ChatFilePart };

type CallRow =
	| { type: "reads"; tools: readonly [MergedTool, ...MergedTool[]] }
	| { type: "tool"; tool: MergedTool };

/**
 * One rendered row of a message. Keys are unique among the rows prepared
 * together, and a row keeps its key as the message streams and its calls
 * resolve.
 */
export type BlockRow = (ContentRow | CallRow) & { key: string };

/** A reasoning, read, or tool row: a step of the agent's work. */
export type StepBlockRow = Extract<
	BlockRow,
	{ type: "thinking" | "reads" | "tool" }
>;

export const isStepRow = (row: BlockRow): row is StepBlockRow =>
	row.type === "thinking" || row.type === "reads" || row.type === "tool";

/** The blocks and tools of a message, or of one slice of it. */
export type BlockRowSource = {
	blocks: readonly RenderBlock[];
	tools: readonly MergedTool[];
	isStreaming: boolean;
};

/**
 * Share one key sequence across a working block's slices in display order.
 * Repeated call and file IDs get distinct keys. A read group uses its first
 * call's key, but the rows that follow are anchored to its last call.
 */
export const createRowKeys = () => {
	const occurrences = new Map<string, number>();
	const identify = (kind: "call" | "file", id: string) => {
		const first = `${kind}:${id}`;
		const occurrence = occurrences.get(first) ?? 0;
		occurrences.set(first, occurrence + 1);
		return occurrence === 0 ? first : `${kind}#${occurrence}:${id}`;
	};
	let anchor = "";
	const ordinals = new Map<string, number>();
	return {
		toolBlock: (id: string) => {
			anchor = identify("call", id);
			ordinals.clear();
			return anchor;
		},
		call: (id: string) => identify("call", id),
		file: (id: string) => identify("file", id),
		ordinal: (kind: string) => {
			const ordinal = ordinals.get(kind) ?? 0;
			ordinals.set(kind, ordinal + 1);
			return anchor ? `${kind}:${ordinal}:${anchor}` : `${kind}:${ordinal}`;
		},
	};
};

/**
 * Prepares a message's rows. Pass the full block list: reasoning streams only
 * while it is the last block, and any later block ends it, even one that
 * renders no row. While streaming, a tool call whose tool has not resolved
 * renders as a running placeholder.
 */
export const prepareBlockRows = (
	blocks: readonly RenderBlock[],
	tools: readonly MergedTool[],
	{ isStreaming }: { isStreaming: boolean },
	keys = createRowKeys(),
): BlockRow[] => {
	const toolByID = new Map(tools.map((tool) => [tool.id, tool]));
	const blockToolIDs = new Set<string>();
	const rows: BlockRow[] = [];

	let reads: [MergedTool, ...MergedTool[]] | undefined;
	const appendRead = (key: string, tool: MergedTool) => {
		if (reads) {
			reads.push(tool);
		} else {
			reads = [tool];
			rows.push({ type: "reads", key, tools: reads });
		}
	};

	for (const [index, block] of blocks.entries()) {
		switch (block.type) {
			case "response":
				rows.push({
					type: block.type,
					key: keys.ordinal(block.type),
					text: block.text,
					isStreaming,
				});
				break;
			case "thinking":
				rows.push({
					type: block.type,
					key: keys.ordinal(block.type),
					text: block.text,
					isStreaming: isStreaming && index === blocks.length - 1,
				});
				break;
			case "file-reference":
				rows.push({ type: block.type, key: keys.ordinal(block.type), block });
				break;
			case "file":
				rows.push({
					type: block.type,
					key: block.file_id
						? keys.file(block.file_id)
						: keys.ordinal("inline-file"),
					block,
				});
				break;
			case "tool": {
				blockToolIDs.add(block.id);
				const key = keys.toolBlock(block.id);
				const tool = toolByID.get(block.id);
				if (tool?.name === "read_file") {
					appendRead(key, tool);
					continue;
				}
				if (tool) {
					rows.push({ type: "tool", key, tool });
				} else if (isStreaming) {
					rows.push({
						type: "tool",
						key,
						tool: {
							id: block.id,
							name: "Tool",
							status: "running",
							isError: false,
						},
					});
				}
				break;
			}
			case "sources":
			// These render through the user message display state instead.
			case "workspace-file-reference":
			case "skill-invocation":
				break;
			default: {
				const _exhaustive: never = block;
				return _exhaustive;
			}
		}
		// Even a block with no visible row separates runs of reads.
		reads = undefined;
	}

	for (const tool of tools.filter((tool) => !blockToolIDs.has(tool.id))) {
		rows.push({ type: "tool", key: keys.call(tool.id), tool });
	}
	return rows;
};

/**
 * Prepares consecutive sources, such as a working block's slices in order,
 * each with its own streaming flag, in one walk. Keys depend on the sequence
 * of blocks, not on where sources split, except inside a run of reads that
 * would group. Prepending a source changes only the keys of rows before the
 * first tool block, and of calls, files and rows after calls whose IDs it
 * reuses.
 */
export const prepareSliceRows = <Source extends BlockRowSource>(
	sources: readonly Source[],
): { source: Source; row: BlockRow }[] => {
	const keys = createRowKeys();
	return sources.flatMap((source) =>
		prepareBlockRows(source.blocks, source.tools, source, keys).map((row) => ({
			source,
			row,
		})),
	);
};
