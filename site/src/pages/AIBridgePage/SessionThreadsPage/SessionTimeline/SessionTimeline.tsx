import { cn } from "cn";
import { ChevronRightIcon, InfoIcon, LoaderIcon } from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import type {
	AgentFirewallLog,
	AIBridgeAgenticAction,
	AIBridgeSessionNetworkCallSummary,
	AIBridgeThread,
	MinimalUser,
} from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { Spinner } from "#/components/Spinner/Spinner";
import { StatusIndicatorDot } from "#/components/StatusIndicator/StatusIndicator";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { docs } from "#/utils/docs";
import { clampContent } from "#/utils/text";
import { JsonPrettyPrinter } from "../../JsonPrettyPrinter";
import { AgenticLoopTable } from "./AgenticLoopTable";
import { HighlightText } from "./HighlightText";
import { NetworkCallsTable } from "./NetworkCallsTable";
import { PromptTable } from "./PromptTable";
import {
	classifyThreadSearch,
	matchesNetworkCallSearch,
} from "./sessionSearch";
import { ToolCallTable } from "./ToolCallTable";

// Threads repeat the same toggles, so each toggle's name ends with the start of
// the text it belongs to.
const TOGGLE_CONTEXT_MAX_CHARS = 40;

type ExpandableTextProps = {
	maxHeight: number;
	text: string;
	className?: string;
	/** Matches render in bold. */
	highlight?: string;
	/**
	 * True when the query matched this text. A match reveals the full text so
	 * the reason it surfaced is visible. Explicit user toggles still win.
	 */
	expandToMatch?: boolean;
};

const ExpandableText: React.FC<ExpandableTextProps> = ({
	maxHeight,
	text,
	className,
	highlight,
	expandToMatch = false,
}) => {
	const contentRef = useRef<HTMLQuoteElement>(null);
	// Only user toggles are stored, so expansion follows the search.
	const [userToggled, setUserToggled] = useState<boolean | null>(null);
	const isExpanded = userToggled ?? expandToMatch;

	// The quote always renders its full text, so one scrollHeight
	// measurement suffices for the collapse toggle.
	const [fullHeight, setFullHeight] = useState(0);
	useEffect(() => {
		const el = contentRef.current;
		if (!el) return;

		const measure = () => setFullHeight(el.scrollHeight);
		// oxlint-disable-next-line react-you-might-not-need-an-effect/no-initialize-state -- The ref is null during render, so the height can only be measured after mount.
		measure();

		const observer = new ResizeObserver(measure);
		observer.observe(el);

		return () => observer.disconnect();
	}, []);

	const isExpandable = fullHeight > maxHeight;
	const toggleLabel = isExpanded ? "Collapse" : "Show more";

	return (
		<div className="relative">
			{/* Prompt and thinking text is verbatim user or model output, so it is
				quoted as written instead of parsed into lists or headings. */}
			<blockquote
				ref={contentRef}
				style={
					isExpandable && !isExpanded
						? {
								maxHeight,
							}
						: undefined
				}
				className={cn(className, "overflow-hidden", isExpanded && "pb-9")}
			>
				<HighlightText text={text} highlight={highlight ?? ""} />
			</blockquote>
			{isExpandable && (
				<div
					className={cn(
						"flex justify-end mt-1 absolute bottom-0 right-0 left-0",
						!isExpanded && "bg-linear-to-t from-surface-primary to-transparent",
					)}
				>
					<Button
						size="sm"
						variant="outline"
						className="bg-surface-primary shadow-xs"
						aria-label={`${toggleLabel}: ${clampContent(text, TOGGLE_CONTEXT_MAX_CHARS)}`}
						aria-expanded={isExpanded}
						onClick={() => setUserToggled((prev) => !(prev ?? expandToMatch))}
					>
						{toggleLabel}
					</Button>
				</div>
			)}
		</div>
	);
};

type CollapseButtonProps = {
	isOpen: boolean;
	/** Heading level tells screen readers how deep the toggle is nested. */
	heading: "h3" | "h4";
	panelId: string;
	accessibleNameSuffix?: string;
	onClick: () => void;
	children: React.ReactNode;
	className?: string;
};

const CollapseButton: React.FC<CollapseButtonProps> = ({
	isOpen,
	heading: Heading,
	panelId,
	accessibleNameSuffix,
	onClick,
	children,
}) => (
	<Heading className="m-0">
		<Button
			type="button"
			variant="subtle"
			onClick={onClick}
			aria-expanded={isOpen}
			aria-controls={isOpen ? panelId : undefined}
			className="border-none bg-transparent text-content-secondary flex items-center"
			size="sm"
		>
			<ChevronRightIcon
				className={cn(
					"mr-4 transition-transform size-3.5",
					isOpen && "rotate-90",
				)}
			/>
			{children}
			{accessibleNameSuffix && (
				<span className="sr-only">{accessibleNameSuffix}</span>
			)}
		</Button>
	</Heading>
);

// Wraps content with a visual left-bracket connector: two rounded corner lines
// that flank the content row, creating an indented visual grouping.
type BracketConnectorProps = {
	children: React.ReactNode;
	contentClassName?: string;
	firstRowHeight?: "2rem" | "60px";
	hideBottomLine?: boolean;
};

const BracketConnector: React.FC<BracketConnectorProps> = ({
	children,
	contentClassName,
	firstRowHeight = "2rem",
	hideBottomLine = false,
}) => (
	<div
		className={cn(
			"grid grid-cols-[1rem_1rem_1fr]",
			firstRowHeight === "60px"
				? "grid-rows-[60px_auto]"
				: "grid-rows-[2rem_auto]",
		)}
	>
		<div className="row-start-1 col-start-2 border-b border-l border-border-control rounded-bl-lg">
			{/* top rounded line */}
		</div>
		{!hideBottomLine && (
			<div className="row-start-2 col-start-2 border-t border-l border-border-control rounded-tl-lg -mt-px">
				{/* bottom rounded line */}
			</div>
		)}
		<div className={cn("row-start-1 col-start-3 row-span-2", contentClassName)}>
			{children}
		</div>
	</div>
);

type ThinkingBlockProps = {
	text: string;
};

const ThinkingBlock: React.FC<ThinkingBlockProps> = ({ text }) => (
	<BracketConnector contentClassName="mt-5 pl-2 pr-4 text-sm text-content-secondary">
		<div className="flex items-center">
			<LoaderIcon className="size-icon-xs text-content-secondary" />
			<span className="font-mono ml-2 text-xs">Thinking...</span>
		</div>
		<ExpandableText
			maxHeight={50}
			text={text}
			className="text-sm text-pretty font-normal m-0"
		/>
	</BracketConnector>
);

type ToolCallBlockProps = {
	tool: string;
	serverURL: string;
	input: string;
	timestamp: Date;
	expandedByDefault?: boolean;
	/** The active query, used to bold matches in the tool name and input. */
	highlight: string;
	/** 1-based number among the loop's tool calls, which names the toggle. */
	number: number;
};

const ToolCallBlock: React.FC<ToolCallBlockProps> = ({
	tool,
	serverURL,
	input,
	timestamp,
	expandedByDefault = false,
	highlight,
	number,
}) => {
	// Only user toggles are stored, so a later search match still reveals it.
	const [userToggled, setUserToggled] = useState<boolean | null>(null);
	const isOpen = userToggled ?? expandedByDefault;
	const panelId = useId();

	return (
		<BracketConnector contentClassName="mt-2 mr-4 border border-border-control rounded-md overflow-x-auto">
			<div className="flex items-center">
				<CollapseButton
					isOpen={isOpen}
					heading="h4"
					panelId={panelId}
					accessibleNameSuffix={String(number)}
					onClick={() => setUserToggled((prev) => !(prev ?? expandedByDefault))}
				>
					<span className="text-sm font-normal">Tool call</span>
					<Badge size="sm" className="font-mono ml-1">
						<HighlightText text={tool} highlight={highlight} />
					</Badge>
				</CollapseButton>
			</div>
			{isOpen && (
				<div id={panelId}>
					<ToolCallTable
						className="mt-2 ml-5 mr-4 lg:w-1/2 overflow-x-auto"
						timestamp={timestamp}
						serverURL={serverURL}
					/>
					<pre
						// oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- keyboard users scroll long input from here.
						tabIndex={0}
						role="region"
						aria-label={`${tool} input`}
						className="flex gap-4 bg-surface-secondary rounded-md m-4 p-4 text-sm font-mono text-content-primary overflow-x-auto focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
					>
						<span>
							<HighlightText text={tool} highlight={highlight} />
						</span>
						<span>
							<JsonPrettyPrinter input={input} />
						</span>
					</pre>
				</div>
			)}
		</BracketConnector>
	);
};

type AgenticActionItemProps = {
	action: AIBridgeAgenticAction;
	/**
	 * When set with entries, only these tool calls render, and they start
	 * expanded. A search that matched a tool name or input hides the others
	 * and reveals these. An empty set means the search matched elsewhere, so
	 * all tool calls render unchanged.
	 */
	matchedToolCallIds?: Set<string>;
	/** The active query, used to bold matches in the tool calls. */
	highlight: string;
	/** Each tool call's 1-based number in the whole loop, by ID. */
	toolCallNumbers: Map<string, number>;
};

const AgenticActionItem: React.FC<AgenticActionItemProps> = ({
	action,
	matchedToolCallIds,
	highlight,
	toolCallNumbers,
}) => {
	const visibleToolCalls = matchedToolCallIds?.size
		? action.tool_calls.filter((tool_call) =>
				matchedToolCallIds.has(tool_call.id),
			)
		: action.tool_calls;

	return (
		<>
			{/* thinking blocks */}
			{action.thinking.map((t) => (
				<ThinkingBlock key={t.text} text={t.text} />
			))}

			{/* tool call blocks */}
			{visibleToolCalls.map((tool_call) => (
				<ToolCallBlock
					key={tool_call.id}
					tool={tool_call.tool}
					serverURL={tool_call.server_url}
					input={tool_call.input}
					timestamp={new Date(tool_call.created_at)}
					expandedByDefault={(matchedToolCallIds?.size ?? 0) > 0}
					highlight={highlight}
					number={toolCallNumbers.get(tool_call.id) ?? 0}
				/>
			))}
		</>
	);
};

type ThreadItemProps = {
	thread: AIBridgeThread;
	initiator: MinimalUser;
	/**
	 * True when the query matched this thread's prompt.
	 */
	searchPromptMatch: boolean;
	/**
	 * True when the query matched a tool name or input in this thread.
	 */
	searchToolMatch: boolean;
	/**
	 * The tool calls that matched the query. Empty when the search matched
	 * something other than a tool call, so all tool calls render.
	 */
	matchedToolCallIds?: Set<string>;
	/** The active query, used to bold matching prompt and tool text. */
	highlight: string;
};

const ThreadItem: React.FC<ThreadItemProps> = ({
	thread,
	initiator,
	searchPromptMatch,
	searchToolMatch,
	matchedToolCallIds,
	highlight,
}) => {
	// Only user toggles are stored, so the loop follows the search.
	const [userToggled, setUserToggled] = useState<boolean | null>(null);
	const agenticLoopOpen = userToggled ?? searchToolMatch;
	const agenticLoopPanelId = useId();

	const toggleAgenticLoop = () =>
		setUserToggled((prev) => !(prev ?? searchToolMatch));

	const durationInMs =
		new Date(thread.ended_at ?? Date.now()).getTime() -
		new Date(thread.started_at).getTime();

	const hasAgenticLoop = thread.agentic_actions.length > 0;

	const toolCalls = thread.agentic_actions.reduce(
		(count, action) => count + action.tool_calls.length,
		0,
	);
	const toolCallNumbers = new Map(
		thread.agentic_actions
			.flatMap((action) => action.tool_calls)
			.map((toolCall, i) => [toolCall.id, i + 1] as const),
	);

	return (
		<li>
			<div className="border border-border-control rounded-md flex flex-col items-start w-full lg:w-auto lg:flex-row gap-6 p-2">
				<div className="flex flex-col gap-1 mb-2 min-w-0 flex-1 w-full">
					{thread.prompt && (
						<>
							<div className="text-sm text-content-secondary font-normal my-1 flex items-center gap-1">
								Prompt
								<Tooltip interactive>
									<TooltipTrigger aria-label="About prompt attribution">
										<InfoIcon className="size-icon-xs p-0.5 text-content-secondary" />
									</TooltipTrigger>
									<TooltipContent
										className="max-w-[min(24rem,var(--radix-popper-available-width))] text-sm font-normal"
										align="start"
										side="top"
									>
										<p className="text-content-secondary m-0 mb-1">
											Prompt origin cannot be reliably determined. This may have
											been authored by a human or generated by an agent.{" "}
										</p>
										<Link
											href={docs(
												"/ai-governance/capture/ai-sessions#human-vs-agent-attribution",
											)}
											target="_blank"
											className="text-sm"
										>
											Learn about human vs. agent attribution
										</Link>
									</TooltipContent>
								</Tooltip>
							</div>
							<ExpandableText
								maxHeight={200}
								text={thread.prompt}
								highlight={highlight}
								expandToMatch={searchPromptMatch}
								className="text-sm text-content-secondary font-normal bg-surface-secondary leading-relaxed rounded-md p-3 m-0 text-pretty"
							/>
						</>
					)}
				</div>
				<div className="flex flex-col gap-1 lg:max-w-64 min-w-0 shrink-0 w-full lg:w-auto">
					<div className="flex items-center gap-1">
						<Avatar
							src={initiator.avatar_url}
							fallback={initiator.name ?? initiator.username}
							size="sm"
							className="shrink-0"
						/>
						<span className="min-w-0 break-all text-sm text-content-secondary font-normal py-1">
							{initiator.username}
						</span>
					</div>
					<PromptTable
						timestamp={new Date(thread.started_at)}
						model={thread.model}
						pricedModel={thread.priced_model}
						inputTokens={thread.token_usage.input_tokens}
						outputTokens={thread.token_usage.output_tokens}
						cacheReadTokens={thread.token_usage.cache_read_input_tokens}
						cacheWriteTokens={thread.token_usage.cache_write_input_tokens}
						costMicros={thread.token_usage.cost_micros}
						hasUnpricedUsage={thread.token_usage.has_unpriced_usage}
						tokenUsageMetadata={thread.token_usage.metadata}
					/>
				</div>
			</div>

			{hasAgenticLoop ? (
				<BracketConnector
					firstRowHeight="60px"
					contentClassName="border border-dashed border-border-control rounded-md my-4"
				>
					{/* Agentic loop */}
					<div className="flex flex-col lg:flex-row lg:items-center justify-between">
						<div>
							<CollapseButton
								isOpen={agenticLoopOpen}
								heading="h3"
								panelId={agenticLoopPanelId}
								accessibleNameSuffix={
									thread.prompt &&
									`for prompt: ${clampContent(thread.prompt, TOGGLE_CONTEXT_MAX_CHARS)}`
								}
								onClick={toggleAgenticLoop}
							>
								<span className="text-sm font-normal">Agentic loop</span>
							</CollapseButton>
						</div>

						<AgenticLoopTable
							className="lg:max-w-64 flex-1 my-3 mx-2"
							duration={durationInMs}
							toolCalls={
								matchedToolCallIds?.size ? matchedToolCallIds.size : toolCalls
							}
						/>
					</div>

					{agenticLoopOpen && (
						<div id={agenticLoopPanelId}>
							{/* the little top rounded line above the thinking block */}
							<div className="border-t border-r border-border-control rounded-tr-lg w-4.25 h-5">
								{/* we need the 1px extra to line up with the left border on the other lines */}
							</div>

							{/* Agentic actions */}
							{thread.agentic_actions?.map((action, i) => (
								<AgenticActionItem
									key={`${thread.id}-${i}`}
									action={action}
									matchedToolCallIds={matchedToolCallIds}
									highlight={highlight}
									toolCallNumbers={toolCallNumbers}
								/>
							))}

							{/* Agentic loop completed */}
							<BracketConnector contentClassName="py-4 -my-px" hideBottomLine>
								<div className="flex items-center ml-2">
									<StatusIndicatorDot variant="success" />
									<span className="text-content-success font-normal ml-2 text-sm py-1">
										Agentic loop completed
									</span>
								</div>
							</BracketConnector>
						</div>
					)}
				</BracketConnector>
			) : (
				// Spacer to create visual gap between threads. Hidden on the
				// last thread via the list's :last-child selector.
				<div className="h-4 thread-gap" />
			)}
		</li>
	);
};

type SessionTimelineProps = {
	initiator: MinimalUser;
	threads: readonly AIBridgeThread[];
	/**
	 * Undefined when the session did not pass through Agent Firewall, in which
	 * case the network calls panel is not rendered.
	 */
	networkCallSummary?: AIBridgeSessionNetworkCallSummary;
	networkCalls: readonly AgentFirewallLog[];
	/**
	 * Filters threads (prompt text, tool names, tool inputs) and network
	 * calls (destination) to matches. See sessionSearch.ts.
	 */
	searchQuery: string;
	hasNextPage: boolean;
	isFetchingNextPage: boolean;
	onFetchNextPage: () => void;
};

export const SessionTimeline: React.FC<SessionTimelineProps> = ({
	initiator,
	threads,
	networkCallSummary,
	networkCalls,
	searchQuery,
	hasNextPage,
	isFetchingNextPage,
	onFetchNextPage,
}) => {
	const sentinelRef = useRef<HTMLDivElement>(null);
	const threadsHeadingId = useId();

	const isSearching = searchQuery.trim() !== "";

	// One walk per thread feeds filtering and search-driven expansion.
	const threadItems = threads
		.map((thread) => ({
			thread,
			classification: classifyThreadSearch(thread, searchQuery),
		}))
		.filter(
			({ classification }) =>
				classification.promptMatch || classification.toolCallIds.size > 0,
		);

	const filteredNetworkCalls = networkCalls.filter((call) =>
		matchesNetworkCallSearch(call, searchQuery),
	);

	const hasAnyMatches =
		threadItems.length > 0 || filteredNetworkCalls.length > 0;

	useEffect(() => {
		const sentinel = sentinelRef.current;

		// A client-only search cannot be satisfied by fetching more pages, and an
		// empty filtered list would keep the sentinel intersecting and cascade
		// page loads. Stop paginating while a search is active.
		if (!sentinel || !hasNextPage || isSearching) {
			return;
		}

		const observer = new IntersectionObserver(
			([div]) => {
				if (div.isIntersecting && hasNextPage && !isFetchingNextPage) {
					onFetchNextPage();
				}
			},
			{ rootMargin: "200px" },
		);

		observer.observe(sentinel);

		return () => {
			observer.disconnect();
		};
	}, [hasNextPage, isFetchingNextPage, isSearching, onFetchNextPage]);

	return (
		<div className="relative">
			<div className="grid grid-cols-[16px_1rem_1px_1fr_auto_16px]">
				{/* row 1: session start */}
				<div className="row-start-1 col-start-2 relative h-10 py-1">
					<StatusIndicatorDot
						variant="inactive"
						className="absolute right-0 translate-x-1/2 translate-y-1/2"
					/>
				</div>
				<div className="row-start-1 col-start-4 col-span-2 flex items-center h-10">
					<span className="text-content-secondary font-normal ml-4 py-1 text-sm">
						Session started
					</span>
				</div>

				{/* row 2: vertical line */}
				<div className="row-start-2 col-start-3 border-l border-border-control">
					{/* vertical line */}
				</div>

				{/* row 3: sized intentionally to create the visual space above the timeline border */}
				<div className="row-start-3 col-start-3 border-l border-t border-border-control h-6">
					{/* vertical line */}
				</div>

				{/* row 3/4: AI Governance tooltip */}
				<div className="row-start-3 col-start-5 row-span-2 flex items-center text-sm text-content-secondary font-normal px-2 pt-1">
					AI Governance
					<Tooltip interactive>
						<TooltipTrigger aria-label="About AI Governance">
							<InfoIcon className="size-icon-sm p-0.5 ml-1" />
						</TooltipTrigger>
						<TooltipContent
							className="max-w-[min(20rem,var(--radix-popper-available-width))] text-sm font-normal"
							align="end"
							side="top"
						>
							<div className="text-content-secondary mb-1">
								Controls and logs AI tooling so AI use stays secure, compliant,
								and visible.
							</div>
							<div>
								<Link
									href={docs("/ai-governance")}
									target="_blank"
									className="text-sm"
								>
									More about AI Governance
								</Link>
							</div>
						</TooltipContent>
					</Tooltip>
				</div>

				{/* row 4:  */}
				<div className="row-start-4 col-start-1 border-l border-t border-dashed border-surface-green rounded-tl-lg size-4">
					{/* top left rounded corner */}
				</div>
				<div className="row-start-4 col-start-2 border-t border-dashed border-surface-green">
					{/* horizontal border */}
				</div>
				<div className="row-start-4 col-start-3 border-l border-border-control">
					{/* vertical line */}
				</div>
				<div className="row-start-4 col-start-4 border-t border-dashed border-surface-green">
					{/* horizontal border */}
				</div>
				<div className="row-start-4 col-start-6 border-r border-t border-dashed border-surface-green rounded-tr-lg size-4">
					{/* top right rounded corner */}
				</div>

				{/* row 5: threads */}
				<div className="row-start-5 col-start-1 border-l border-dashed border-surface-green">
					{/* left vertical line */}
				</div>
				<div className="row-start-5 col-start-2 col-span-4">
					{networkCallSummary && (
						<div className="mb-4">
							<NetworkCallsTable
								summary={networkCallSummary}
								calls={filteredNetworkCalls}
								search={
									isSearching
										? { loaded: networkCalls.length, query: searchQuery }
										: undefined
								}
							/>
						</div>
					)}
					{/* Gives the loop and tool call headings a parent section in the
					    page outline. */}
					<h2 id={threadsHeadingId} className="sr-only">
						Threads
					</h2>
					<ol
						aria-labelledby={threadsHeadingId}
						className="list-none m-0 p-0 [&>li:last-child>.thread-gap]:hidden"
					>
						{threadItems.map(({ thread, classification }) => (
							<ThreadItem
								key={thread.id}
								thread={thread}
								initiator={initiator}
								searchPromptMatch={isSearching && classification.promptMatch}
								searchToolMatch={classification.toolCallIds.size > 0}
								matchedToolCallIds={classification.toolCallIds}
								highlight={searchQuery}
							/>
						))}
					</ol>
					{isSearching && !hasAnyMatches ? (
						<p
							className="m-0 py-4 text-sm font-normal text-content-secondary"
							role="status"
						>
							No events match your search in the loaded events.
							{hasNextPage &&
								" More matches may exist; clear the search to load more."}
						</p>
					) : (
						isSearching &&
						hasNextPage && (
							<p
								className="m-0 py-2 text-xs font-normal text-content-secondary"
								role="status"
							>
								Search covers only the loaded threads. More matches may exist;
								clear the search to load more.
							</p>
						)
					)}
					{/* infinite scroll sentinel. Sits 200px below the last thread. */}
					<div ref={sentinelRef} />
					{isFetchingNextPage && (
						<div className="flex items-center justify-center py-4 text-sm text-content-secondary">
							<Spinner loading size="sm" />
						</div>
					)}
				</div>
				<div className="row-start-5 col-start-6 border-r border-dashed border-surface-green">
					{/* right vertical line */}
				</div>

				{/* row 6: more design and session end */}
				<div className="row-start-6 col-start-1 border-l border-b border-dashed border-surface-green rounded-bl-lg size-4">
					{/* bottom left rounded corner */}
				</div>
				<div className="row-start-6 col-start-2 border-b border-dashed border-surface-green">
					{/* horizontal line */}
				</div>
				<div className="row-start-6 col-start-3 border-l border-border-control">
					{/* vertical line */}
				</div>
				<div className="row-start-6 col-start-4 col-span-2 border-b border-dashed border-surface-green">
					{/* horizontal line */}
				</div>
				<div className="row-start-6 col-start-6 border-r border-b border-dashed border-surface-green rounded-br-lg size-4">
					{/* bottom right rounded corner */}
				</div>

				{/* rows 7-8: session end marker. Only rendered once every thread
				    has loaded so "Session completed" cannot appear below
				    still-loading threads and be mistaken for the end of the
				    session. */}
				{!hasNextPage && !isFetchingNextPage && (
					<>
						{/* row 7: sized intentionally to create the visual space below the timeline border */}
						<div className="row-start-7 col-start-3 border-l border-t border-border-control h-4">
							{/* vertical line */}
						</div>

						{/* row 8: session completed */}
						<div className="row-start-8 col-start-2 relative">
							<StatusIndicatorDot
								variant="success"
								className="absolute right-0 translate-x-1/2 translate-y-1/2"
							/>
						</div>
						<div className="row-start-8 col-start-4 flex items-center">
							<span className="text-content-success font-normal ml-4 text-sm py-1">
								Session completed
							</span>
						</div>
					</>
				)}
			</div>
		</div>
	);
};
