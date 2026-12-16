import { memo, useState } from "react";
import { useQuery } from "react-query";
import type { UrlTransform } from "streamdown";
import { preferenceSettings } from "#/api/queries/users";
import type * as TypesGen from "#/api/typesGenerated";
import type { ThinkingDisplayMode } from "#/api/typesGenerated";
import { ReadFilesTool } from "../ChatElements/tools/ReadFilesTool";
import {
	getReadFileToolData,
	ReadFileTool,
} from "../ChatElements/tools/ReadFileTool";
import type { SubagentVariant } from "../ChatElements/tools/subagentDescriptor";
import { Tool } from "../ChatElements/tools/Tool";
import { ToolCall } from "../ChatElements/tools/ToolCall";
import {
	AttachmentBlock,
	type PreviewTextAttachment,
} from "./AttachmentBlocks";
import { type BlockRow, prepareBlockRows } from "./blockRows";
import { ReasoningDisclosure, ResponseBlock } from "./MessageText";
import type { MergedTool, RenderBlock } from "./types";

const ReadFileTimelineBlock = memo<{
	tools: readonly [MergedTool, ...MergedTool[]];
}>(({ tools }) => {
	const [expanded, setExpanded] = useState(false);
	const [firstTool] = tools;
	if (tools.length === 1) {
		const readFile = getReadFileToolData(firstTool);
		return (
			<ToolCall.PolicyProvider hookRewritten={firstTool.hookRewritten ?? false}>
				<div data-tool-call="">
					<ReadFileTool
						{...readFile}
						status={firstTool.status}
						expanded={expanded}
						onExpandedChange={setExpanded}
					/>
				</div>
			</ToolCall.PolicyProvider>
		);
	}

	return (
		<ReadFilesTool
			tools={tools}
			expanded={expanded}
			onExpandedChange={setExpanded}
		/>
	);
});

/**
 * What a block row renders with besides its own content: the chat, its
 * callbacks, and the reader's display preferences.
 */
type BlockRowEnvironment = {
	organizationId: string;
	subagentTitles: Map<string, string>;
	subagentVariants: Map<string, SubagentVariant>;
	showDesktopPreviews?: boolean;
	subagentStatusOverrides?: Map<string, TypesGen.ChatStatus>;
	mcpServers: readonly TypesGen.MCPServerConfig[];
	onImageClick: (src: string, trigger: HTMLButtonElement) => void;
	onTextFileClick: (
		attachment: PreviewTextAttachment,
		trigger: HTMLButtonElement,
	) => void;
	onImplementPlan?: () => Promise<void> | void;
	onSendAskUserQuestionResponse?: (message: string) => Promise<void> | void;
	isChatCompleted?: boolean;
	latestAskUserQuestionToolId?: string;
	askUserQuestionResponseTextByToolId?: ReadonlyMap<string, string>;
	hasUserResponseAfterAskQuestion: boolean;
	urlTransform: UrlTransform;
	thinkingDisplayMode: ThinkingDisplayMode;
	shellToolDisplayMode: TypesGen.AgentDisplayMode;
	codeDiffDisplayMode: TypesGen.AgentDisplayMode;
};

const MergedToolRow: React.FC<{
	tool: MergedTool;
	environment: BlockRowEnvironment;
}> = ({ tool, environment }) => (
	<Tool
		organizationId={environment.organizationId}
		name={tool.name}
		args={tool.args}
		result={tool.result}
		reasoning={tool.reasoning}
		status={tool.status}
		isError={tool.isError}
		isMedia={tool.isMedia}
		killedBySignal={tool.killedBySignal}
		shellToolDisplayMode={environment.shellToolDisplayMode}
		codeDiffDisplayMode={environment.codeDiffDisplayMode}
		subagentTitles={environment.subagentTitles}
		subagentVariants={environment.subagentVariants}
		showDesktopPreviews={environment.showDesktopPreviews}
		subagentStatusOverrides={environment.subagentStatusOverrides}
		mcpServerConfigId={tool.mcpServerConfigId}
		mcpServers={environment.mcpServers}
		onImplementPlan={environment.onImplementPlan}
		onSendAskUserQuestionResponse={environment.onSendAskUserQuestionResponse}
		isChatCompleted={environment.isChatCompleted}
		isLatestAskUserQuestion={
			tool.id === environment.latestAskUserQuestionToolId &&
			!environment.hasUserResponseAfterAskQuestion
		}
		previousResponseText={
			tool.name === "ask_user_question"
				? environment.askUserQuestionResponseTextByToolId?.get(tool.id)
				: undefined
		}
		modelIntent={tool.modelIntent}
		parsedCommands={tool.parsedCommands}
		startedAt={tool.startedAt}
		hookRewritten={tool.hookRewritten}
		providerExecuted={tool.providerExecuted}
		foundPages={tool.foundPages}
	/>
);

type MessageBlockRowProps = {
	row: BlockRow;
	environment: BlockRowEnvironment;
};

const MessageBlockRow: React.FC<MessageBlockRowProps> = ({
	row,
	environment,
}) => {
	switch (row.type) {
		case "response":
			return (
				<ResponseBlock
					text={row.text}
					isStreaming={row.isStreaming}
					streamKey={row.key}
					urlTransform={environment.urlTransform}
				/>
			);
		case "thinking":
			return (
				<ReasoningDisclosure
					id={row.key}
					text={row.text}
					isStreaming={row.isStreaming}
					urlTransform={environment.urlTransform}
					thinkingDisplayMode={environment.thinkingDisplayMode}
				/>
			);
		case "file-reference":
			return (
				<div className="my-1 flex items-start gap-2 rounded-md border border-content-link/20 bg-content-link/5 px-2.5 py-1.5">
					<span className="shrink-0 text-xs text-content-link">
						{row.block.file_name}:
						{row.block.start_line === row.block.end_line
							? row.block.start_line
							: `${row.block.start_line}\u2013${row.block.end_line}`}
					</span>
				</div>
			);
		case "file":
			return (
				<AttachmentBlock
					block={row.block}
					onImageClick={environment.onImageClick}
					onTextFileClick={environment.onTextFileClick}
					framePreview
				/>
			);
		case "reads":
			return <ReadFileTimelineBlock tools={row.tools} />;
		case "tool":
			return <MergedToolRow tool={row.tool} environment={environment} />;
		default: {
			const _exhaustive: never = row;
			return _exhaustive;
		}
	}
};

export type BlockListProps = Omit<
	BlockRowEnvironment,
	"thinkingDisplayMode" | "shellToolDisplayMode" | "codeDiffDisplayMode"
> & {
	blocks: readonly RenderBlock[];
	tools: readonly MergedTool[];
	isStreaming: boolean;
};

// Shared block renderer for durable messages and the live assistant turn, so
// both render each block through the same row. PascalCase so the React
// Compiler auto-memoizes every element inside.
export const BlockList: React.FC<BlockListProps> = ({
	blocks,
	tools,
	isStreaming,
	subagentStatusOverrides,
	...environment
}) => {
	const prefQuery = useQuery(preferenceSettings());
	const rowEnvironment: BlockRowEnvironment = {
		...environment,
		subagentStatusOverrides: isStreaming ? subagentStatusOverrides : undefined,
		thinkingDisplayMode: prefQuery.data?.thinking_display_mode || "auto",
		shellToolDisplayMode:
			prefQuery.data?.shell_tool_display_mode || "always_collapsed",
		codeDiffDisplayMode: prefQuery.data?.code_diff_display_mode || "auto",
	};

	return (
		<>
			{prepareBlockRows(blocks, tools, { isStreaming }).map((row) => (
				<MessageBlockRow key={row.key} row={row} environment={rowEnvironment} />
			))}
		</>
	);
};
