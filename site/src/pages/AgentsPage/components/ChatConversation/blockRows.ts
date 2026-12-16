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
 * One rendered row of a message. Keys are unique within a message and stay
 * the same when the live stream persists as a message or its tool calls
 * resolve, so rows stay mounted through both.
 */
export type BlockRow = (ContentRow | CallRow) & { key: string };

/**
 * Keys content rows by the nearest preceding tool block, whether or not that
 * block renders a row, plus the row's ordinal among rows of its type since
 * that block. One instance walked over consecutive block lists in order keeps
 * their keys distinct.
 */
const createRowKeys = () => {
	let anchor = "";
	let ordinals = new Map<ContentRow["type"], number>();
	return {
		passTool: (id: string) => {
			anchor = id;
			ordinals = new Map();
		},
		next: (type: ContentRow["type"]) => {
			const ordinal = ordinals.get(type) ?? 0;
			ordinals.set(type, ordinal + 1);
			return `${anchor}/${type}/${ordinal}`;
		},
	};
};

const pendingTool = (id: string): MergedTool => ({
	id,
	name: "Tool",
	status: "running",
	isError: false,
});

/**
 * Prepares a message's rows. Pass the full block list: a block that renders
 * no row still ends the reasoning before it streaming. While streaming, a
 * tool call whose tool has not resolved renders as a running placeholder.
 */
export const prepareBlockRows = (
	blocks: readonly RenderBlock[],
	tools: readonly MergedTool[],
	{ isStreaming }: { isStreaming: boolean },
): BlockRow[] => {
	const toolByID = new Map(tools.map((tool) => [tool.id, tool]));
	const displayBlocks = groupSequentialReadFileBlocks(blocks, tools);
	const keys = createRowKeys();
	const rows: BlockRow[] = [];
	const pushContent = (row: ContentRow) =>
		rows.push({ ...row, key: keys.next(row.type) });
	for (const [index, block] of displayBlocks.entries()) {
		switch (block.type) {
			case "response":
				pushContent({ type: block.type, text: block.text, isStreaming });
				break;
			case "thinking":
				pushContent({
					type: block.type,
					text: block.text,
					isStreaming: isStreaming && index === displayBlocks.length - 1,
				});
				break;
			case "file-reference":
				pushContent({ type: block.type, block });
				break;
			case "file":
				pushContent({ type: block.type, block });
				break;
			case "tool-group": {
				const [first, ...rest] = block.ids.flatMap(
					(id) => toolByID.get(id) ?? [],
				);
				rows.push({ type: "reads", key: first.id, tools: [first, ...rest] });
				keys.passTool(block.ids[block.ids.length - 1]);
				break;
			}
			case "tool": {
				keys.passTool(block.id);
				const tool = toolByID.get(block.id);
				if (tool) {
					rows.push(
						tool.name === "read_file"
							? { type: "reads", key: tool.id, tools: [tool] }
							: { type: "tool", key: tool.id, tool },
					);
				} else if (isStreaming) {
					rows.push({
						type: "tool",
						key: block.id,
						tool: pendingTool(block.id),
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
			.map((tool): BlockRow => ({ type: "tool", key: tool.id, tool })),
	);
	return rows;
};
