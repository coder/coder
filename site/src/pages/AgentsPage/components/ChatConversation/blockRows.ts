import type * as TypesGen from "#/api/typesGenerated";
import { groupSequentialReadFileBlocks } from "./blockUtils";
import type { MergedTool, RenderBlock } from "./types";

type BlockRowContent =
	| { type: "response"; text: string; isStreaming: boolean }
	| { type: "thinking"; text: string; isStreaming: boolean }
	| { type: "file-reference"; block: TypesGen.ChatFileReferencePart }
	| { type: "file"; block: TypesGen.ChatFilePart }
	| { type: "reads"; tools: readonly [MergedTool, ...MergedTool[]] }
	| { type: "tool"; tool: MergedTool };

/**
 * One rendered row of a message. Rows that come from tool calls (`reads` and
 * `tool`) are keyed by a call ID. Every other row is keyed by the tool row
 * before it, its type, and its ordinal among rows of that type since that
 * tool row. Neither part depends on the message's identity or on block
 * indices, so a row keeps its key when a live stream persists as a message.
 */
export type BlockRow = BlockRowContent & { key: string };

const keyRows = (rows: readonly BlockRowContent[]): BlockRow[] => {
	let anchor = "";
	let ordinals = new Map<BlockRow["type"], number>();
	return rows.map((row) => {
		if (row.type === "tool" || row.type === "reads") {
			anchor = row.type === "tool" ? row.tool.id : row.tools[0].id;
			ordinals = new Map();
			return { ...row, key: anchor };
		}
		const ordinal = ordinals.get(row.type) ?? 0;
		ordinals.set(row.type, ordinal + 1);
		return { ...row, key: `${anchor}/${row.type}/${ordinal}` };
	});
};

const pendingTool = (id: string): MergedTool => ({
	id,
	name: "Tool",
	status: "running",
	isError: false,
});

/**
 * Prepares a message's rows from its full block list. `read_file` calls
 * render as read groups, an unresolved tool renders as a running placeholder
 * while streaming and as nothing otherwise, and tools without a block follow
 * the blocks. Reasoning streams only while it is the message's last block, so
 * any later block ends it, even one that renders no row.
 */
export const prepareBlockRows = (
	blocks: readonly RenderBlock[],
	tools: readonly MergedTool[],
	{ isStreaming }: { isStreaming: boolean },
): BlockRow[] => {
	const toolByID = new Map(tools.map((tool) => [tool.id, tool]));
	const displayBlocks = groupSequentialReadFileBlocks(blocks, tools);
	const rows: BlockRowContent[] = [];
	for (const [index, block] of displayBlocks.entries()) {
		switch (block.type) {
			case "response":
				rows.push({ type: block.type, text: block.text, isStreaming });
				break;
			case "thinking":
				rows.push({
					type: block.type,
					text: block.text,
					isStreaming: isStreaming && index === displayBlocks.length - 1,
				});
				break;
			case "file-reference":
				rows.push({ type: block.type, block });
				break;
			case "file":
				rows.push({ type: block.type, block });
				break;
			case "tool-group": {
				const [first, ...rest] = block.ids.flatMap(
					(id) => toolByID.get(id) ?? [],
				);
				rows.push({ type: "reads", tools: [first, ...rest] });
				break;
			}
			case "tool": {
				const tool = toolByID.get(block.id);
				if (tool) {
					rows.push(
						tool.name === "read_file"
							? { type: "reads", tools: [tool] }
							: { type: "tool", tool },
					);
				} else if (isStreaming) {
					rows.push({ type: "tool", tool: pendingTool(block.id) });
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
	const blocklessToolRows = tools
		.filter((tool) => !blockToolIDs.has(tool.id))
		.map((tool): BlockRowContent => ({ type: "tool", tool }));
	return keyRows([...rows, ...blocklessToolRows]);
};
