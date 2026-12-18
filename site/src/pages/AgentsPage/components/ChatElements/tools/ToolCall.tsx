import { cn } from "cn";
import {
	ChevronDownIcon,
	LoaderIcon,
	ShieldIcon,
	TriangleAlertIcon,
} from "lucide-react";
import {
	createContext,
	useContext,
	useId,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useMessageScrollerUserLayoutIntent } from "#/vendor/message-scroller";
import { Shimmer } from "../Shimmer";
import { TranscriptRow } from "../TranscriptRow";
import { ToolIcon } from "./ToolIcon";
import { followLogEnd, type ToolStatus } from "./utils";

/**
 * Shared display states for tool call rows.
 *
 * `preview` is an initial or externally controlled display state for
 * renderers that want content visible without treating the row as fully
 * expanded. The built-in header toggle only switches between
 * `collapsed` and `expanded`, so toggle callbacks never emit `preview`.
 */
export type ToolCallView = "collapsed" | "preview" | "expanded";

type ToolCallAriaLabel = string | ((expanded: boolean) => string);

type ToolCallContextValue = {
	active: boolean;
	ariaLabel?: ToolCallAriaLabel;
	collapsible: boolean;
	errorMessage?: string;
	expanded: boolean;
	failed: boolean;
	onToggle: (event: React.MouseEvent<HTMLElement>) => void;
	status: ToolStatus;
	view: ToolCallView;
};

const ToolCallContext = createContext<ToolCallContextValue | null>(null);

const ToolPolicyContext = createContext<{ hookRewritten: boolean }>({
	hookRewritten: false,
});

const OneLineContext = createContext(false);

// Some renderer branches render no `ToolCall.Header`, so emitting the
// badge here rather than in the header keeps attribution on those cards.
// A one-line row has no room for it and marks the call with an icon.
const PolicyProvider: React.FC<{
	hookRewritten: boolean;
	children: React.ReactNode;
}> = ({ hookRewritten, children }) => {
	const badgeId = useId();
	const oneLine = useContext(OneLineContext);
	return (
		<ToolPolicyContext.Provider value={{ hookRewritten }}>
			{hookRewritten && !oneLine ? (
				<div role="group" aria-labelledby={badgeId}>
					<span
						id={badgeId}
						className="mb-0.5 flex w-fit items-center gap-1 rounded border px-1 text-[11px] leading-4 text-content-secondary"
					>
						<ShieldIcon aria-hidden className="size-3 shrink-0" />
						Modified by policy
					</span>
					{children}
				</div>
			) : (
				children
			)}
		</ToolPolicyContext.Provider>
	);
};

const useToolCallContext = () => {
	const context = useContext(ToolCallContext);
	if (!context) {
		throw new Error(
			"ToolCall components must be rendered inside ToolCall.Root",
		);
	}
	return context;
};

/**
 * Props for {@link ToolCall.Root}.
 *
 * The root can be controlled with `expanded`, or uncontrolled
 * with `defaultView` and `defaultExpanded`. When both uncontrolled props
 * are provided, `defaultView` wins because it can represent the more
 * specific `preview` state.
 *
 * `hasContent` controls whether the header behaves like a toggle. When
 * it is false, the header stays static and content is never shown.
 *
 * Standard `div` attributes are forwarded to the wrapper element so
 * callers can attach semantics such as live region roles.
 */
type ToolCallRootProps = Omit<React.ComponentProps<"div">, "children"> & {
	children: React.ReactNode;
	status: ToolStatus;
	isError?: boolean;
	errorMessage?: string;
	hasContent: boolean;
	defaultExpanded?: boolean;
	defaultView?: ToolCallView;
	expanded?: boolean;
	onExpandedChange?: (expanded: boolean) => void;
	ariaLabel?: ToolCallAriaLabel;
	/** At the transcript's end, expanding also resumes following new output. */
	revealEndOnExpand?: boolean;
};

/**
 * Provides shared state for tool-call rows and renders the wrapper div.
 *
 * The wrapper tracks the current display state, derives `expanded` from
 * it, and forwards wrapper attributes like `role` or `aria-live` to the
 * rendered `div`.
 */
const Root: React.FC<ToolCallRootProps> = ({
	children,
	status,
	isError = false,
	errorMessage,
	hasContent,
	defaultExpanded = false,
	defaultView,
	expanded: expandedProp,
	onExpandedChange,
	ariaLabel,
	revealEndOnExpand = false,
	className,
	...divProps
}) => {
	const [uncontrolledView, setUncontrolledView] = useState<ToolCallView>(
		defaultView ?? (defaultExpanded ? "expanded" : "collapsed"),
	);
	const controlledView =
		expandedProp === undefined
			? undefined
			: expandedProp
				? "expanded"
				: "collapsed";
	const view = controlledView ?? uncontrolledView;
	const expanded = view !== "collapsed";
	const collapsible = hasContent;
	const active = status === "running";
	const failed = status !== "running" && (isError || status === "error");
	const userLayoutIntent = useMessageScrollerUserLayoutIntent();
	const onToggle = (event: React.MouseEvent<HTMLElement>) => {
		userLayoutIntent(event.currentTarget, {
			revealEnd: revealEndOnExpand && !expanded,
		});
		const nextView: ToolCallView = expanded ? "collapsed" : "expanded";
		if (controlledView === undefined) {
			setUncontrolledView(nextView);
		}
		onExpandedChange?.(nextView !== "collapsed");
	};

	return (
		<ToolCallContext.Provider
			value={{
				active,
				ariaLabel,
				collapsible,
				errorMessage,
				expanded,
				failed,
				onToggle,
				status,
				view,
			}}
		>
			<div className={className} {...divProps}>
				{children}
			</div>
		</ToolCallContext.Provider>
	);
};
type ToolCallHeaderRowProps = {
	children: React.ReactNode;
	className?: string;
};

const HeaderRow: React.FC<ToolCallHeaderRowProps> = ({
	children,
	className,
}) => (
	<TranscriptRow className={cn("gap-2 text-content-secondary", className)}>
		{children}
	</TranscriptRow>
);

type ToolCallHeaderButtonProps = {
	children: React.ReactNode;
	className?: string;
	alwaysButton?: boolean;
};

const HeaderButton: React.FC<ToolCallHeaderButtonProps> = ({
	children,
	className,
	alwaysButton = false,
}) => {
	const { ariaLabel, collapsible, expanded, onToggle } = useToolCallContext();
	const { hookRewritten } = useContext(ToolPolicyContext);
	const resolvedAriaLabel =
		typeof ariaLabel === "function" ? ariaLabel(expanded) : ariaLabel;
	const buttonAriaLabel =
		resolvedAriaLabel && hookRewritten
			? `${resolvedAriaLabel}, modified by policy`
			: resolvedAriaLabel;
	if (!collapsible && !alwaysButton) {
		return (
			<HeaderRow className={cn("min-w-0", className)}>{children}</HeaderRow>
		);
	}

	return (
		<TranscriptRow
			asChild
			className={cn(
				"m-0 min-w-0 max-w-full gap-2 bg-transparent p-0 text-left font-[inherit] text-content-secondary transition-colors",
				collapsible && "cursor-pointer hover:text-content-primary",
				className,
			)}
		>
			<button
				type="button"
				aria-expanded={collapsible ? expanded : undefined}
				aria-label={buttonAriaLabel}
				onClick={collapsible ? onToggle : undefined}
			>
				{children}
			</button>
		</TranscriptRow>
	);
};

type ToolCallLeadingIconProps = {
	name?: string;
	children?: React.ReactNode;
	iconUrl?: string;
	serverName?: string;
};

const LeadingIcon: React.FC<ToolCallLeadingIconProps> = ({
	name,
	children,
	iconUrl,
	serverName,
}) => {
	const { active } = useToolCallContext();
	if (children) {
		return children;
	}
	if (!name) {
		return null;
	}

	return (
		<ToolIcon
			name={name}
			isRunning={active}
			iconUrl={iconUrl}
			serverName={serverName}
		/>
	);
};

type ToolCallLabelProps = {
	children: React.ReactNode;
	className?: string;
};

const Label: React.FC<ToolCallLabelProps> = ({ children, className }) => {
	const { active } = useToolCallContext();
	const labelClassName = cn(
		"min-w-0 truncate text-[13px] leading-6",
		className,
	);
	if (active && typeof children === "string") {
		return (
			<Shimmer as="span" className={labelClassName}>
				{children}
			</Shimmer>
		);
	}

	return <span className={labelClassName}>{children}</span>;
};

type ToolCallStatusProps = {
	className?: string;
};

const Status: React.FC<ToolCallStatusProps> = ({ className }) => {
	const { active, errorMessage, failed } = useToolCallContext();
	const message = errorMessage || "Tool call failed";
	return (
		<>
			{active && (
				<LoaderIcon
					aria-label="Tool call running"
					role="img"
					className={cn(
						"size-3.5 shrink-0 animate-spin motion-reduce:animate-none text-current",
						className,
					)}
				/>
			)}
			{failed && (
				<Tooltip>
					<TooltipTrigger asChild>
						<span
							aria-label={message}
							role="img"
							className={cn("flex shrink-0 text-current", className)}
						>
							<TriangleAlertIcon aria-hidden className="size-3.5 shrink-0" />
						</span>
					</TooltipTrigger>
					<TooltipContent>{message}</TooltipContent>
				</Tooltip>
			)}
		</>
	);
};

const Chevron: React.FC<{ className?: string }> = ({ className }) => {
	const { collapsible, expanded } = useToolCallContext();
	if (!collapsible) {
		return null;
	}
	return (
		<ChevronDownIcon
			className={cn(
				"order-last size-3 shrink-0 text-current transition-transform",
				expanded ? "rotate-0" : "-rotate-90",
				className,
			)}
		/>
	);
};

const Actions: React.FC<{ children: React.ReactNode; className?: string }> = ({
	children,
	className,
}) => (
	<div className={cn("flex shrink-0 items-center gap-1", className)}>
		{children}
	</div>
);

const HeaderActions: React.FC<{
	children: React.ReactNode;
	className?: string;
}> = ({ children, className }) => {
	return <Actions className={cn("ml-auto", className)}>{children}</Actions>;
};

const HeaderLayout: React.FC<{
	children: React.ReactNode;
	className?: string;
}> = ({ children, className }) => (
	<div className={cn("flex w-full items-center gap-2", className)}>
		{children}
	</div>
);

type ToolCallStateProps = {
	children: (state: ToolCallContextValue) => React.ReactNode;
};

/**
 * Render-prop access to the current tool-call state.
 *
 * This exposes the same derived state that the shared primitives use,
 * including the resolved view, whether the row is expanded, and whether
 * the row is considered active or failed.
 */
const State: React.FC<ToolCallStateProps> = ({ children }) =>
	children(useToolCallContext());

type ToolCallLineProps = {
	/** Tool name whose standard icon leads the line. */
	iconName?: string;
	iconUrl?: string;
	serverName?: string;
	/** Replaces the standard tool icon. */
	icon?: React.ReactNode;
	label: React.ReactNode;
	secondaryLabel?: React.ReactNode;
	/** Text that continues the label, such as " for 2s". */
	duration?: React.ReactNode;
	showStatus?: boolean;
};

const Line: React.FC<ToolCallLineProps> = ({
	iconName,
	iconUrl,
	serverName,
	icon,
	label,
	secondaryLabel,
	duration,
	showStatus = true,
}) => (
	<>
		<LeadingIcon name={iconName} iconUrl={iconUrl} serverName={serverName}>
			{icon}
		</LeadingIcon>
		{duration ? (
			<span className="flex min-w-0 items-baseline">
				<Label>{label}</Label>
				<span className="ml-1 shrink-0 text-xs leading-5 font-normal text-content-secondary">
					{duration}
				</span>
			</span>
		) : (
			<Label>{label}</Label>
		)}
		{secondaryLabel}
		{showStatus && <Status />}
	</>
);

/**
 * Header with the standard line and chevron, for cards that compose the
 * lower-level primitives. Tool rows use {@link ToolCall.Row} instead.
 */
const Header: React.FC<ToolCallLineProps> = (props) => (
	<HeaderButton>
		<Line {...props} />
		<Chevron />
	</HeaderButton>
);

type ToolCallContentProps = {
	children: React.ReactNode;
};

const Content: React.FC<ToolCallContentProps> = ({ children }) => {
	const { collapsible, expanded } = useToolCallContext();
	if (!collapsible || !expanded) {
		return null;
	}
	return children;
};

type ToolCallRowProps = Omit<ToolCallRootProps, "children"> &
	ToolCallLineProps & {
		/** Informational indicators right of the line, such as an exit code. */
		badges?: React.ReactNode;
		/** Controls right of the badges, such as copy buttons and links. */
		actions?: React.ReactNode;
		/** Shown under the line whether or not the row is expanded. */
		detail?: React.ReactNode;
		/** The body, shown while the row is expanded. */
		children?: React.ReactNode;
		/** Renders the line as a button even when the row cannot expand. */
		alwaysButton?: boolean;
		/**
		 * Wraps the header (line, badges and actions), for example in a
		 * {@link ToolCall.PolicyProvider} that attributes only the line.
		 */
		wrapHeader?: (header: React.ReactNode) => React.ReactNode;
	};

const keepHeader = (header: React.ReactNode) => header;

type ToolCallRowLayoutProps = Omit<
	ToolCallRowProps,
	keyof ToolCallLineProps
> & {
	line: React.ReactNode;
};

/** A tool call row built from parts. */
const FullRow: React.FC<ToolCallRowLayoutProps> = ({
	line,
	badges,
	actions,
	detail,
	children,
	alwaysButton,
	wrapHeader = keepHeader,
	...rootProps
}) => (
	<Root {...rootProps}>
		{wrapHeader(
			<HeaderLayout>
				<HeaderButton alwaysButton={alwaysButton}>
					{line}
					<Chevron />
				</HeaderButton>
				<HeaderActions className="empty:hidden">
					{badges}
					{actions}
				</HeaderActions>
			</HeaderLayout>,
		)}
		{detail}
		<Content>{children}</Content>
	</Root>
);

/**
 * Renders the {@link ToolCall.Row}s inside as one line each: the line and its
 * badges, without the toggle, actions, body, or detail.
 */
const OneLine: React.FC<{ children: React.ReactNode }> = ({ children }) => (
	<OneLineContext.Provider value>{children}</OneLineContext.Provider>
);

// Rendered inside the header so that a policy provided by `wrapHeader`, as
// a read group's, reaches it.
const PolicyIcon: React.FC = () => {
	const { hookRewritten } = useContext(ToolPolicyContext);
	return hookRewritten ? (
		<ShieldIcon
			role="img"
			aria-label="Modified by policy"
			className="size-3 shrink-0"
		/>
	) : null;
};

// The renderer's root className styles the full row, so it does not apply,
// and the stacked policy badge does not fit one line, so an icon marks it.
const OneLineRow: React.FC<ToolCallRowLayoutProps> = ({
	line,
	badges,
	status,
	isError,
	errorMessage,
	wrapHeader = keepHeader,
}) => (
	<Root
		status={status}
		isError={isError}
		errorMessage={errorMessage}
		hasContent={false}
	>
		{wrapHeader(
			<HeaderLayout>
				<HeaderRow className="min-w-0">
					{line}
					<PolicyIcon />
				</HeaderRow>
				<HeaderActions className="empty:hidden">{badges}</HeaderActions>
			</HeaderLayout>,
		)}
	</Root>
);

/**
 * A tool call row built from parts, laid out in full, or as one line inside
 * {@link ToolCall.OneLine}.
 */
const Row: React.FC<ToolCallRowProps> = ({
	iconName,
	iconUrl,
	serverName,
	icon,
	label,
	secondaryLabel,
	duration,
	showStatus,
	...layoutProps
}) => {
	const line = (
		<Line
			iconName={iconName}
			iconUrl={iconUrl}
			serverName={serverName}
			icon={icon}
			label={label}
			secondaryLabel={secondaryLabel}
			duration={duration}
			showStatus={showStatus}
		/>
	);
	return useContext(OneLineContext) ? (
		<OneLineRow line={line} {...layoutProps} />
	) : (
		<FullRow line={line} {...layoutProps} />
	);
};

type ToolCallErrorDetailProps = {
	children: string;
};

/** Shows a failed call's error message in the expanded row body. */
const ErrorDetail: React.FC<ToolCallErrorDetailProps> = ({ children }) => (
	<pre className="mt-1.5 whitespace-pre-wrap wrap-break-word bg-transparent font-mono text-xs leading-5 text-content-destructive">
		{children}
	</pre>
);

type ToolCallScrollableProps = Omit<
	React.ComponentProps<typeof ScrollArea>,
	| "viewportAriaLabel"
	| "viewportRef"
	| "viewportTabIndex"
	| "scrollBarClassName"
	| "horizontalScrollBarClassName"
> & {
	/** Accessible name of the scrollable region. */
	ariaLabel: string;
	/**
	 * Keeps the newest content in view as the content grows, while the
	 * reader is at the end.
	 */
	followEnd?: boolean;
};

/**
 * Keyboard-focusable scroll region for tool-call output. Callers own the
 * box styling, including the height cap on the viewport. Vertical regions
 * hold their content to the viewport width, so long lines wrap or truncate
 * instead of being clipped.
 */
const Scrollable: React.FC<ToolCallScrollableProps> = ({
	ariaLabel,
	followEnd = false,
	orientation = "vertical",
	viewportClassName,
	children,
	...props
}) => {
	const viewportRef = useRef<HTMLDivElement>(null);
	const contentRef = useRef<HTMLDivElement>(null);

	// A ResizeObserver also sees growth from children that rerender on
	// their own, such as smoothly streamed text.
	useLayoutEffect(() => {
		const content = contentRef.current;
		if (!followEnd || !content) {
			return;
		}
		let scrollHeight = followLogEnd(viewportRef.current, 0);
		const observer = new ResizeObserver(() => {
			scrollHeight = followLogEnd(viewportRef.current, scrollHeight);
		});
		observer.observe(content);
		return () => observer.disconnect();
	}, [followEnd]);

	return (
		<ScrollArea
			viewportRef={viewportRef}
			viewportTabIndex={0}
			viewportAriaLabel={ariaLabel}
			scrollBarClassName="w-1.5"
			horizontalScrollBarClassName="h-1.5"
			orientation={orientation}
			viewportClassName={cn(
				// Radix wraps content in display:table, which vertical-only regions
				// clip at the widest line. Horizontal regions keep the table so
				// the scrollbar spans it.
				orientation === "vertical" && "[&>div]:block!",
				viewportClassName,
			)}
			{...props}
		>
			{followEnd ? <div ref={contentRef}>{children}</div> : children}
		</ScrollArea>
	);
};

export const ToolCall = {
	Root,
	Row,
	OneLine,
	PolicyProvider,
	HeaderRow,
	HeaderButton,
	LeadingIcon,
	Label,
	Chevron,
	Actions,
	HeaderActions,
	HeaderLayout,
	State,
	Header,
	Content,
	ErrorDetail,
	Scrollable,
};
