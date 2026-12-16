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
 * the same as the message streams and its tool calls resolve, including when
 * a placeholder goes away or a read joins the group before it.
 */
export type BlockRow = (ContentRow | CallRow) & { key: string };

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
	const rows: BlockRow[] = [];
	const ordinals = new Map<ContentRow["type"], number>();
	const pushContent = (row: ContentRow) => {
		const ordinal = ordinals.get(row.type) ?? 0;
		ordinals.set(row.type, ordinal + 1);
		rows.push({ ...row, key: `${row.type}/${ordinal}` });
	};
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
				break;
			}
			case "tool": {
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
