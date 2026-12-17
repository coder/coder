import { asString } from "../ChatElements/runtimeTypeUtils";
import type { MergedTool, RenderBlock } from "./types";

export const asNonEmptyString = (value: unknown): string | undefined => {
	const next = asString(value).trim();
	return next.length > 0 ? next : undefined;
};

const textBlock = (
	type: "response" | "thinking",
	text: string,
	narration: boolean,
): RenderBlock =>
	type === "response" && narration ? { type, text, narration } : { type, text };

/**
 * Append a text or thinking block to a render block list, merging
 * with the previous block when the types match. Text never merges
 * across a provider-executed call or between narration and an answer.
 * Whitespace-only text extends a matching block but never starts one:
 * models stream paragraph breaks as separate "\n\n" deltas, and
 * dropping them joins the paragraphs. Returns `blocks` unchanged when
 * nothing is appended.
 */
export const appendTextBlock = (
	blocks: RenderBlock[],
	type: "response" | "thinking",
	text: string,
	narration = false,
): RenderBlock[] => {
	const last = blocks[blocks.length - 1];
	const keepsApart =
		last?.type === "response" &&
		(last.beforeProviderTool || (last.narration ?? false) !== narration);
	if (last && last.type === type && !keepsApart) {
		if (!text) {
			return blocks;
		}
		const nextBlocks = [...blocks];
		nextBlocks[nextBlocks.length - 1] = textBlock(
			type,
			`${last.text}${text}`,
			narration,
		);
		return nextBlocks;
	}
	if (!text.trim()) {
		return blocks;
	}
	return [...blocks, textBlock(type, text, narration)];
};

/**
 * Appends answer text before a trailing block of citations, so citations
 * follow the text they cite. They arrive while that text streams: persisted
 * messages store them before it, and a live stream splits it around them.
 * Returns `blocks` unchanged when nothing is appended.
 */
export const appendResponseText = (
	blocks: RenderBlock[],
	text: string,
	narration = false,
): RenderBlock[] => {
	const last = blocks[blocks.length - 1];
	if (last?.type !== "sources") {
		return appendTextBlock(blocks, "response", text, narration);
	}
	const head = blocks.slice(0, -1);
	const appended = appendTextBlock(head, "response", text, narration);
	return appended === head ? blocks : [...appended, last];
};

type ToolGroupRenderBlock = {
	type: "tool-group";
	tools: readonly [MergedTool, ...MergedTool[]];
};

type TimelineRenderBlock = RenderBlock | ToolGroupRenderBlock;

/**
 * Folds runs of two or more consecutive resolved `read_file` blocks into one
 * group that carries their tools. A lone read stays a tool block.
 */
export const groupSequentialReadFileBlocks = (
	blocks: readonly RenderBlock[],
	tools: readonly MergedTool[],
): TimelineRenderBlock[] => {
	const toolByID = new Map(tools.map((tool) => [tool.id, tool]));
	const grouped: TimelineRenderBlock[] = [];
	let reads: [MergedTool, ...MergedTool[]] | undefined;

	const flushReads = () => {
		if (!reads) {
			return;
		}
		grouped.push(
			reads.length === 1
				? { type: "tool", id: reads[0].id }
				: { type: "tool-group", tools: reads },
		);
		reads = undefined;
	};

	for (const block of blocks) {
		if (block.type === "tool") {
			const tool = toolByID.get(block.id);
			if (tool?.name === "read_file") {
				if (reads) {
					reads.push(tool);
				} else {
					reads = [tool];
				}
				continue;
			}
		}

		flushReads();
		grouped.push(block);
	}

	flushReads();
	return grouped;
};
