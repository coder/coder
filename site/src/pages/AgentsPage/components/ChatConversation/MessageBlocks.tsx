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
import {
	type BlockRow,
	isStepRow,
	prepareBlockRows,
	type StepBlockRow,
} from "./blockRows";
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

/** What a step row renders with besides its own content. */
export type StepRowEnvironment = {
	organizationId: string;
	subagentTitles: Map<string, string>;
	subagentVariants: Map<string, SubagentVariant>;
	showDesktopPreviews?: boolean;
	subagentStatusOverrides?: Map<string, TypesGen.ChatStatus>;
	mcpServers: readonly TypesGen.MCPServerConfig[];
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

type BlockRowEnvironment = StepRowEnvironment & {
	onImageClick: (src: string, trigger: HTMLButtonElement) => void;
	onTextFileClick: (
		attachment: PreviewTextAttachment,
		trigger: HTMLButtonElement,
	) => void;
};

type StepRowProps = {
	row: StepBlockRow;
	environment: StepRowEnvironment;
};

/** Renders a reasoning, read, or tool row. */
export const StepRow: React.FC<StepRowProps> = ({ row, environment }) => {
	switch (row.type) {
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
		case "reads":
			return <ReadFileTimelineBlock tools={row.tools} />;
		case "tool": {
			const { tool } = row;
			return (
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
					onSendAskUserQuestionResponse={
						environment.onSendAskUserQuestionResponse
					}
					isChatCompleted={environment.isChatCompleted}
					isLatestAskUserQuestion={
						tool.id === environment.latestAskUserQuestionToolId &&
						!environment.hasUserResponseAfterAskQuestion
					}
					previousResponseText={environment.askUserQuestionResponseTextByToolId?.get(
						tool.id,
					)}
					modelIntent={tool.modelIntent}
					parsedCommands={tool.parsedCommands}
					startedAt={tool.startedAt}
					hookRewritten={tool.hookRewritten}
					providerExecuted={tool.providerExecuted}
					foundPages={tool.foundPages}
				/>
			);
		}
		default: {
			const _exhaustive: never = row;
			return _exhaustive;
		}
	}
};

type MessageBlockRowProps = {
	row: BlockRow;
	environment: BlockRowEnvironment;
};

const MessageBlockRow: React.FC<MessageBlockRowProps> = ({
	row,
	environment,
}) => {
	if (isStepRow(row)) {
		return <StepRow row={row} environment={environment} />;
	}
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
		default: {
			const _exhaustive: never = row;
			return _exhaustive;
		}
	}
};

type DisplayModeKey =
	| "thinkingDisplayMode"
	| "shellToolDisplayMode"
	| "codeDiffDisplayMode";

/** A {@link StepRowEnvironment} before the reader's display preferences. */
export type StepListEnvironment = Omit<StepRowEnvironment, DisplayModeKey>;

/**
 * Adds the reader's display preferences to what a source's rows render with,
 * and keeps subagent status overrides only while the source streams.
 */
export const getBlockRowEnvironment = <Environment extends StepListEnvironment>(
	{ subagentStatusOverrides, ...environment }: Environment,
	isStreaming: boolean,
	preferences: TypesGen.UserPreferenceSettings | undefined,
) => ({
	...environment,
	subagentStatusOverrides: isStreaming ? subagentStatusOverrides : undefined,
	thinkingDisplayMode: preferences?.thinking_display_mode || "auto",
	shellToolDisplayMode:
		preferences?.shell_tool_display_mode || "always_collapsed",
	codeDiffDisplayMode: preferences?.code_diff_display_mode || "auto",
});

/** A message's blocks and tools, with what their rows render with. */
export type BlockListProps = Omit<BlockRowEnvironment, DisplayModeKey> & {
	blocks: readonly RenderBlock[];
	tools: readonly MergedTool[];
	isStreaming: boolean;
};

/**
 * Renders a message's blocks as prepared rows, for durable messages and the
 * live assistant turn alike, so both stay in sync.
 */
export const BlockList: React.FC<BlockListProps> = ({
	blocks,
	tools,
	isStreaming,
	...environment
}) => {
	const preferences = useQuery(preferenceSettings()).data;
	const rowEnvironment = getBlockRowEnvironment(
		environment,
		isStreaming,
		preferences,
	);

	return (
		<>
			{prepareBlockRows(blocks, tools, { isStreaming }).map((row) => (
				<MessageBlockRow key={row.key} row={row} environment={rowEnvironment} />
			))}
		</>
	);
};
