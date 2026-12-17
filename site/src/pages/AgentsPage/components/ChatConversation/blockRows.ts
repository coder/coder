import type * as TypesGen from "#/api/typesGenerated";
import { groupSequentialReadFileBlocks } from "./blockUtils";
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
 * One rendered row of a message. A row with an identity in the data is keyed
 * by it: tool rows and the streaming placeholder by their call, read groups
 * by their first call, stored files by their file. Other rows are keyed by
 * their ordinal among rows of their kind since the last tool block before
 * them. Keys are unique among the rows prepared together, and a row keeps its
 * key as the message streams and its calls resolve.
 */
export type BlockRow = (ContentRow | CallRow) & { key: string };

/** The blocks and tools of a message, or of one slice of it. */
export type BlockRowSource = {
	blocks: readonly RenderBlock[];
	tools: readonly MergedTool[];
	isStreaming: boolean;
};

/**
 * Keys rows. A call or file is its ID and how often that ID came before,
 * since providers may reuse a call ID in a later step. Other rows are their
 * kind and ordinal since the last tool block passed (a read group's last
 * member), or since the start. The text before a key's first colon names its
 * kind and occurrence and contains no ID, so no ID can make two keys equal.
 */
const createRowKeys = () => {
	const occurrences = new Map<string, number>();
	const identify = (kind: "call" | "file", id: string) => {
		const first = `${kind}:${id}`;
		const occurrence = occurrences.get(first) ?? 0;
		occurrences.set(first, occurrence + 1);
		return occurrence === 0 ? first : `${kind}#${occurrence}:${id}`;
	};
	let anchor = "";
	let ordinals = new Map<string, number>();
	return {
		toolBlock: (id: string) => {
			anchor = identify("call", id);
			ordinals = new Map();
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
 * renders as a running placeholder. `prepareSliceRows` passes `keys` to
 * continue its walk.
 */
export const prepareBlockRows = (
	blocks: readonly RenderBlock[],
	tools: readonly MergedTool[],
	{ isStreaming }: { isStreaming: boolean },
	keys = createRowKeys(),
): BlockRow[] => {
	const toolByID = new Map(tools.map((tool) => [tool.id, tool]));
	const displayBlocks = groupSequentialReadFileBlocks(blocks, tools);
	const rows: BlockRow[] = [];
	for (const [index, block] of displayBlocks.entries()) {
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
					isStreaming: isStreaming && index === displayBlocks.length - 1,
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
			case "tool-group": {
				const [key] = block.tools.map((tool) => keys.toolBlock(tool.id));
				rows.push({ type: "reads", key, tools: block.tools });
				break;
			}
			case "tool": {
				const key = keys.toolBlock(block.id);
				const tool = toolByID.get(block.id);
				if (tool) {
					rows.push(
						tool.name === "read_file"
							? { type: "reads", key, tools: [tool] }
							: { type: "tool", key, tool },
					);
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
	}

	const blockToolIDs = new Set(
		blocks.flatMap((block) => (block.type === "tool" ? [block.id] : [])),
	);
	rows.push(
		...tools
			.filter((tool) => !blockToolIDs.has(tool.id))
			.map(
				(tool): BlockRow => ({ type: "tool", key: keys.call(tool.id), tool }),
			),
	);
	return rows;
};

/**
 * Prepares consecutive sources, such as a working block's slices in order,
 * each as `prepareBlockRows` prepares it, in one walk whose keys continue
 * from each source into the next. Keys depend on the sequence of blocks, not
 * on where sources split, except inside a run of reads that would group. A
 * prepended source changes only the keys of rows before the first tool
 * block, and of calls and files whose IDs it reuses.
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
