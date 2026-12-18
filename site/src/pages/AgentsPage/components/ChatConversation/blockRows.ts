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
 * One rendered row of a message. A row with an identity in the data is keyed
 * by it: tool rows and the streaming placeholder by their call ID, read groups
 * by their first call ID, stored files by their file ID. Other rows are keyed
 * by their ordinal among rows of their kind. Each kind of key has its own
 * prefix, so keys are unique within a message whenever its call and file IDs
 * are, and a row keeps its key as the message streams and its calls resolve.
 */
export type BlockRow = (ContentRow | CallRow) & { key: string };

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
): BlockRow[] => {
	const toolByID = new Map(tools.map((tool) => [tool.id, tool]));
	const blockToolIDs = new Set<string>();
	const rows: BlockRow[] = [];
	const ordinals = new Map<string, number>();
	const ordinalKey = (kind: string) => {
		const ordinal = ordinals.get(kind) ?? 0;
		ordinals.set(kind, ordinal + 1);
		return `${kind}:${ordinal}`;
	};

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
					key: ordinalKey(block.type),
					text: block.text,
					isStreaming,
				});
				break;
			case "thinking":
				rows.push({
					type: block.type,
					key: ordinalKey(block.type),
					text: block.text,
					isStreaming: isStreaming && index === blocks.length - 1,
				});
				break;
			case "file-reference":
				rows.push({ type: block.type, key: ordinalKey(block.type), block });
				break;
			case "file":
				rows.push({
					type: block.type,
					key: block.file_id
						? `file:${block.file_id}`
						: ordinalKey("inline-file"),
					block,
				});
				break;
			case "tool": {
				blockToolIDs.add(block.id);
				const key = `call:${block.id}`;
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
		rows.push({ type: "tool", key: `call:${tool.id}`, tool });
	}
	return rows;
};
