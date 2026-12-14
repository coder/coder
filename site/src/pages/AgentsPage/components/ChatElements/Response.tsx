import {
	File as FileViewer,
	type SupportedLanguages,
} from "@pierre/diffs/react";
import { cn } from "cn";
import { createContext, useContext } from "react";
import remarkBreaks from "remark-breaks";
import {
	type Components,
	defaultRehypePlugins,
	Streamdown,
	type UrlTransform,
} from "streamdown";
import { CopyButton } from "#/components/CopyButton/CopyButton";
import { useTheme } from "#/theme/context";
import { chatRemarkPlugins } from "./chatMarkdown";
import { rehypeInlineCodeSpacing } from "./inlineCodeSpacing";
import {
	type InlineNode,
	inlineNodeIndexProperty,
	joinInlineNodes,
	rehypeInlineNodes,
	resolveInlineNodeText,
} from "./inlineNodes";
import { MarkdownImage } from "./MarkdownImage";
import { MermaidDiagram } from "./MermaidDiagram";

type ResponseProps = Omit<React.ComponentProps<"div">, "children"> & {
	/** Markdown text, or a list of text and chips to show inline. */
	children: string | readonly (string | InlineNode)[];
	urlTransform?: UrlTransform;
	/** Enable streaming-mode Streamdown with incomplete-markdown
	 * preprocessing (remend). Pass true only for live-streaming
	 * output. */
	streaming?: boolean;
	/** Keep single line breaks, the way the user typed them. */
	preserveLineBreaks?: boolean;
};

// Omit rehype-raw so HTML-like syntax in LLM output is rendered as
// escaped text instead of being parsed by the HTML5 engine. Without
// this, JSX fragments such as <ComponentName prop={value} /> are
// consumed by rehype-raw and then stripped by rehype-sanitize,
// silently destroying content mid-stream.
// Inline code spacing must run after sanitize, which strips its classes.
const chatRehypePlugins = [
	defaultRehypePlugins.sanitize,
	rehypeInlineCodeSpacing,
	defaultRehypePlugins.harden,
];

// Only used when chips are passed in, so odd characters in agent replies
// never turn into chips. The chip step must run after the safety cleanup
// (which would strip the chip number we add) and before the link check (so
// links it shortens still get checked).
const inlineNodeRehypePlugins = [
	defaultRehypePlugins.sanitize,
	rehypeInlineNodes,
	rehypeInlineCodeSpacing,
	defaultRehypePlugins.harden,
];

const lineBreakRemarkPlugins = [...chatRemarkPlugins, remarkBreaks];

// Spacing and list layout for every chat Markdown block. These are
// descendant selectors rather than component overrides so Streamdown
// keeps rendering the list elements and their props, such as an
// ordered list's start value.
const markdownRootClassName = cn(
	// Use space-y-[0px] so Streamdown's tailwind-merge drops its default
	// space-y-4 while bypassing our v3-compat @utility space-y-* rule (which
	// only matches numeric steps and overrides heading and block margins).
	"space-y-[0px] [&>*]:my-0 [&>*+*]:mt-4",
	// Lists carry item padding, so they sit 2px closer than paragraphs.
	"[&>:is(h1,h2,h3,h4,h5,h6)+*]:mt-2.5 [&>:is(h1,h2,h3,h4,h5,h6)+:is(p,h1,h2,h3,h4,h5,h6)]:mt-3",
	"[&>*+:is(h1,h2)]:mt-8 [&>*+h3]:mt-7 [&>*+:is(h4,h5,h6)]:mt-5",
	// A heading's tighter leading needs a smaller margin than the paragraph
	// above the divider to look evenly spaced.
	"[&>*+hr]:mt-6 [&>hr+*]:mt-6 [&>hr+:is(h1,h2,h3,h4,h5,h6)]:mt-6.5",
	"[&>p+:is(ul,ol)]:mt-2",
	// Markers are drawn in the gutter so numbers stay left-aligned and
	// bullets center on the first line at any text size.
	"[&_ul]:pl-4 [&_ol]:pl-6 [&_li]:relative [&_li]:list-none",
	// Overrides Streamdown's nested-list indent so nested markers line up
	// with the parent item's text.
	"[&_li>ul]:pl-4 [&_li>ol]:pl-6 [&_.task-list-item>ul]:pl-10",
	"[&_ul>li:not(.task-list-item)]:before:absolute [&_ul>li:not(.task-list-item)]:before:-left-4 [&_ul>li:not(.task-list-item)]:before:top-[calc(0.125rem_+_0.5lh)] [&_ul>li:not(.task-list-item)]:before:-translate-y-1/2",
	"[&_ul>li:not(.task-list-item)]:before:size-[5px] [&_ul>li:not(.task-list-item)]:before:rounded-full [&_ul>li:not(.task-list-item)]:before:bg-current",
	"[&_ul_ul>li:not(.task-list-item)]:before:size-1.5 [&_ul_ul>li:not(.task-list-item)]:before:border [&_ul_ul>li:not(.task-list-item)]:before:border-current [&_ul_ul>li:not(.task-list-item)]:before:bg-transparent",
	"[&_ol>li:not(.task-list-item)]:before:absolute [&_ol>li:not(.task-list-item)]:before:-left-6 [&_ol>li:not(.task-list-item)]:before:top-0.5 [&_ol>li:not(.task-list-item)]:before:tabular-nums [&_ol>li:not(.task-list-item)]:before:content-[counter(list-item)_'.']",
	"[&>:is(ul,ol)>li+li]:mt-1.5 [&_li>:is(ul,ol)]:mt-0.5 [&_li>:is(ul,ol)>li+li]:mt-0.5",
	// Task items move into the marker gutter so checkboxes line up with
	// bullets and numbers.
	"[&_ul>li.task-list-item]:-ml-4 [&_ol>li.task-list-item]:-ml-6",
	// Streamdown renders every paragraph in a list item inline, which joins
	// the paragraphs of a multi-paragraph item into one line.
	"[&_li]:py-0.5 [&_li>p]:my-0 [&_li>p]:block [&_li>p+p]:mt-2",
	"[&_blockquote>p]:my-0 [&_blockquote>p+p]:mt-2",
	// Optically aligns the 2px bar with the text and markers above.
	"[&>blockquote]:ml-0.5",
);

const noInlineNodes: readonly InlineNode[] = [];
const InlineNodesContext = createContext(noInlineNodes);

type HastNode = {
	type?: string;
	value?: string;
	children?: HastNode[];
	tagName?: string;
	properties?: {
		className?: string[] | string;
		[inlineNodeIndexProperty]?: number;
	};
};

type MarkdownComponentProps = {
	href?: string;
	src?: string;
	alt?: string;
	children?: React.ReactNode;
	node?: HastNode;
	type?: string;
	checked?: boolean;
	disabled?: boolean;
	className?: string;
	style?: React.CSSProperties;
};

/**
 * Recursively extracts text from a HAST node tree. This is plain
 * data (not React elements), so it's reliable to traverse.
 */
const getHastText = (node: HastNode | null | undefined): string => {
	if (!node) {
		return "";
	}
	if (node.type === "text") return node.value ?? "";
	if (node.children) return node.children.map(getHastText).join("");
	return "";
};

const getClassNames = (className: string[] | string | undefined): string[] => {
	if (typeof className === "string") {
		return className.split(/\s+/).filter(Boolean);
	}
	if (!Array.isArray(className)) {
		return [];
	}
	return className.filter(
		(classToken): classToken is string => typeof classToken === "string",
	);
};

const fileViewerTheme = {
	light: "github-light",
	dark: "github-dark-high-contrast",
} as const;

type FileViewerThemeType = keyof typeof fileViewerTheme;

const markdownFileViewerCSS = [
	":host { background-color: transparent !important; }",
	"pre, [data-code], [data-line], [data-diffs-header], [data-content] { background-color: transparent !important; }",
	"[data-code] { padding-block: 8px !important; overflow: visible !important; }",
	"[data-disable-line-numbers][data-file] { --diffs-grid-number-column-width: 0px !important; }",
	"[data-disable-line-numbers] [data-column-number] { min-width: 0 !important; padding: 0 !important; }",
	"[data-line] { min-height: 20px !important; padding-inline: 12px 40px !important; }",
].join(" ");

const markdownFileViewerStyle = {
	"--diffs-font-family": '"Geist Mono Variable", monospace, monospace',
	"--diffs-header-font-family": '"Geist Variable", system-ui, sans-serif',
	"--diffs-font-size": "12px",
	"--diffs-line-height": "20px",
};

// Shows the chip for a marker span. Other spans render as normal.
const InlineNodeSpan = ({
	node,
	...props
}: React.ComponentProps<"span"> & { node?: HastNode }) => {
	const inlineNodes = useContext(InlineNodesContext);
	const index = node?.properties?.[inlineNodeIndexProperty];
	if (index === undefined) {
		return <span {...props} />;
	}
	return inlineNodes[index]?.element ?? null;
};

const createComponents = (
	fileViewerThemeType: FileViewerThemeType,
	viewerTheme: (typeof fileViewerTheme)[FileViewerThemeType],
): Components => {
	return {
		a: ({ href, children }: MarkdownComponentProps) => (
			<a
				href={href}
				target="_blank"
				rel="noopener noreferrer"
				className="text-content-link no-underline hover:underline hover:decoration-content-link"
			>
				{children}
			</a>
		),
		// Headings scaled for a 13px base using a tight,
		// Apple-like progression.
		h1: ({ children }: MarkdownComponentProps) => (
			<h1 className="text-xl font-semibold leading-snug">{children}</h1>
		),
		h2: ({ children }: MarkdownComponentProps) => (
			<h2 className="text-base font-semibold leading-snug">{children}</h2>
		),
		h3: ({ children }: MarkdownComponentProps) => (
			<h3 className="text-sm font-semibold leading-snug">{children}</h3>
		),
		h4: ({ children }: MarkdownComponentProps) => (
			<h4 className="text-[13px] font-semibold leading-snug">{children}</h4>
		),
		h5: ({ children }: MarkdownComponentProps) => (
			<h5 className="text-[13px] font-semibold leading-snug">{children}</h5>
		),
		h6: ({ children }: MarkdownComponentProps) => (
			<h6 className="text-xs font-semibold leading-snug text-content-secondary">
				{children}
			</h6>
		),
		// GFM task-list checkboxes: render a styled replacement
		// for the native <input type="checkbox" disabled> element.
		input: ({ type, checked, disabled }: MarkdownComponentProps) => {
			if (type !== "checkbox") {
				return <input type={type} disabled={disabled} />;
			}
			return (
				<span
					aria-hidden="true"
					className={cn(
						"mr-2 inline-flex size-4 shrink-0 items-center justify-center",
						"rounded-sm border",
						"align-middle relative -top-px",
						checked
							? "border-content-link bg-content-link text-white"
							: "bg-surface-primary",
					)}
				>
					{checked && (
						<svg
							className="size-3"
							fill="none"
							viewBox="0 0 24 24"
							stroke="currentColor"
							strokeWidth={3}
						>
							<path
								strokeLinecap="round"
								strokeLinejoin="round"
								d="M5 13l4 4L19 7"
							/>
						</svg>
					)}
				</span>
			);
		},

		// Gate externally hosted images behind viewer consent so
		// rendering a chat never discloses the viewer's IP address
		// to an attacker-controlled host (Cure53 CDM-02-006).
		img: ({ src, alt }: MarkdownComponentProps) => (
			<MarkdownImage src={src} alt={alt} />
		),
		// Horizontal rule: render a clean 1px solid line using theme
		// tokens instead of the default border.
		hr: () => <hr className="border-t" />,
		// Streamdown's default blockquote uses unmapped shadcn classes
		// (border-muted-foreground/30, text-muted-foreground) that render
		// with no accent color under our theme tokens.
		blockquote: ({ children }: MarkdownComponentProps) => (
			<blockquote className="border-l-2 border-border-secondary pl-4 text-content-secondary">
				{children}
			</blockquote>
		),
		// Table cells: streamdown defaults to text-sm (14px).
		// Drop the explicit size so cells inherit the 13px base.
		// The style carries the column alignment from the separator row.
		th: ({ children, style }: MarkdownComponentProps) => (
			<th
				className="whitespace-nowrap px-4 py-2 text-left font-semibold leading-5"
				style={style}
			>
				{children}
			</th>
		),
		td: ({ children, style }: MarkdownComponentProps) => (
			<td className="px-4 py-2 leading-5" style={style}>
				{children}
			</td>
		),
		// Inline code only, fenced blocks are handled by the pre override.
		code: ({ children, className }: MarkdownComponentProps) => (
			<code
				className={cn(
					"rounded bg-surface-quaternary/25 px-1 py-0 font-mono text-xs font-normal leading-none text-content-primary",
					className,
				)}
			>
				{children}
			</code>
		),
		span: InlineNodeSpan,
		pre: function MarkdownPre({ node }: MarkdownComponentProps) {
			const inlineNodes = useContext(InlineNodesContext);
			const codeChild = node?.children?.[0];
			if (codeChild?.tagName === "code") {
				const classes = getClassNames(codeChild.properties?.className);
				const langClass = classes.find((c: string) =>
					c.startsWith("language-"),
				);
				const lang = langClass?.replace(/^language-/, "") ?? "text";
				const content = resolveInlineNodeText(
					getHastText(codeChild).trimEnd(),
					inlineNodes,
				);
				if (content) {
					const isMermaid = lang === "mermaid";
					// Shiki has no Mermaid grammar and the viewer renders
					// nothing for unknown languages, so the fallback source
					// view is highlighted as plain text.
					const viewerLang: SupportedLanguages = isMermaid
						? "text"
						: (lang as SupportedLanguages);
					// MermaidDiagram's error fallback strips the margin, border
					// and rounding from its direct child, so the frame must stay
					// on the outermost element rather than the scroll container.
					const codeBlock = (
						<div className="group/code-block relative my-4 overflow-hidden rounded-md border bg-surface-primary">
							{/* Not ScrollArea: its per-instance <style> makes WebKit restyle the
							    whole document each time a code block mounts or unmounts. */}
							<div className="overflow-auto scrollbar-thin">
								{/* Sizes the viewer to its longest line, so long lines scroll. */}
								<div className="table min-w-full">
									<FileViewer
										file={{
											name: `block.${viewerLang}`,
											lang: viewerLang,
											contents: content,
											cacheKey: content,
										}}
										options={{
											overflow: "scroll",
											themeType: fileViewerThemeType,
											disableFileHeader: true,
											disableLineNumbers: true,
											theme: viewerTheme,
											unsafeCSS: markdownFileViewerCSS,
										}}
										style={markdownFileViewerStyle}
									/>
								</div>
							</div>
							<CopyButton
								text={content}
								label="Copy code"
								className="absolute right-1.5 top-1.5 z-20 size-6 bg-surface-primary p-0 opacity-0 transition-opacity hover:bg-surface-tertiary group-hover/code-block:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
							/>
						</div>
					);
					if (isMermaid) {
						return <MermaidDiagram source={content} fallback={codeBlock} />;
					}
					return codeBlock;
				}
			}
			return (
				<pre className="overflow-x-auto rounded-md border bg-surface-primary px-3 py-2 font-mono text-xs font-normal leading-5">
					{getHastText(node)}
				</pre>
			);
		},
	};
};

// Precompute component maps for both themes at module scope so
// every Response instance shares the same stable references. This
// prevents Streamdown from discarding its cached render tree on each
// parent re-render.
const componentsByTheme: Record<FileViewerThemeType, Components> = {
	light: createComponents("light", fileViewerTheme.light),
	dark: createComponents("dark", fileViewerTheme.dark),
};

export const Response = ({
	className,
	children,
	ref,
	urlTransform,
	streaming,
	preserveLineBreaks,
	...props
}: ResponseProps) => {
	const theme = useTheme();
	const fileViewerThemeType: FileViewerThemeType =
		theme.mode === "dark" ? "dark" : "light";
	const components = componentsByTheme[fileViewerThemeType];
	const { markdown, inlineNodes } =
		typeof children === "string"
			? { markdown: children, inlineNodes: undefined }
			: joinInlineNodes(children);

	return (
		<div
			ref={ref}
			className={cn("text-[13px] leading-6 text-content-primary", className)}
			{...props}
		>
			<InlineNodesContext value={inlineNodes ?? noInlineNodes}>
				<Streamdown
					// Streamdown merges this over its own space-y-4 root class.
					className={markdownRootClassName}
					controls={false}
					components={components}
					urlTransform={urlTransform}
					remarkPlugins={
						preserveLineBreaks ? lineBreakRemarkPlugins : chatRemarkPlugins
					}
					rehypePlugins={
						inlineNodes ? inlineNodeRehypePlugins : chatRehypePlugins
					}
					mode={streaming ? "streaming" : "static"}
					parseIncompleteMarkdown={streaming}
					// Streamdown only flags the trailing block as an
					// incomplete code fence while isAnimating is set, which
					// MermaidDiagram relies on to defer rendering.
					isAnimating={streaming}
					// Streamdown 2.6 caps table height at 300px by
					// default, even with controls disabled. Chat tables
					// should grow with their content instead of
					// scrolling internally.
					tableMaxHeight={0}
				>
					{markdown}
				</Streamdown>
			</InlineNodesContext>
		</div>
	);
};
