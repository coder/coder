import { cn } from "cn";
import isEqual from "lodash/isEqual";
import { createElement, isValidElement, memo } from "react";
import ReactMarkdown, { type Options } from "react-markdown";
// PrismAsync loads the grammars on first use. Prism would bundle all of them.
import { PrismAsync as SyntaxHighlighter } from "react-syntax-highlighter";
import gfm from "remark-gfm";
import { Link, type LinkProps } from "#/components/Link/Link";
import {
	Table,
	TableBody,
	TableCell,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";

type MarkdownProps = {
	/**
	 * The Markdown text to parse and render
	 */
	children: string;

	className?: string;

	/**
	 * Can override the behavior of the generated elements
	 */
	components?: Options["components"];

	/**
	 * Transforms the generated HTML tree, for example to add heading ids
	 */
	rehypePlugins?: Options["rehypePlugins"];
};

/**
 * Renders a Markdown link at the surrounding text size. An `href` starting
 * with `http` opens in a new tab with the external link icon; other links
 * open in place. With `asChild`, the child element (such as a router link)
 * receives the styles instead.
 */
export const MarkdownLink: React.FC<LinkProps> = ({
	href,
	children,
	asChild,
}) => {
	const isExternal = href?.startsWith("http");
	return (
		<Link
			href={href}
			target={isExternal ? "_blank" : undefined}
			showExternalIcon={isExternal}
			asChild={asChild}
			className="text-[length:inherit] pl-0"
		>
			{children}
		</Link>
	);
};

export const Markdown: React.FC<MarkdownProps> = (props) => {
	const { children, className, components = {}, rehypePlugins } = props;

	return (
		<ReactMarkdown
			className={cn(markdownClassName, className)}
			remarkPlugins={[gfm]}
			rehypePlugins={rehypePlugins}
			components={{
				a: MarkdownLink,

				pre: ({ node, children }) => {
					if (!node?.children) {
						return <pre>{children}</pre>;
					}
					const firstChild = node.children[0];
					// When pre is wrapping a code, the SyntaxHighlighter is already going
					// to wrap it with a pre so we don't need it
					if (firstChild.type === "element" && firstChild.tagName === "code") {
						return children;
					}
					return <pre>{children}</pre>;
				},

				code: ({ node, className, children, style, ref, ...restProps }) => {
					const match = /language-(\w+)/.exec(className || "");

					return match ? (
						<SyntaxHighlighter
							language={match[1].toLowerCase() ?? "language-shell"}
							useInlineStyles={false}
							codeTagProps={{ style: {} }}
							{...restProps} // Exclude 'ref' from being passed here
						>
							{String(children)}
						</SyntaxHighlighter>
					) : (
						<code
							className="rounded-sm bg-border px-1 py-px text-sm text-content-primary"
							{...restProps}
						>
							{children}
						</code>
					);
				},

				table: ({ children }) => {
					return <Table>{children}</Table>;
				},

				tr: ({ children }) => {
					return <TableRow>{children}</TableRow>;
				},

				thead: ({ children }) => {
					return <TableHeader>{children}</TableHeader>;
				},

				tbody: ({ children }) => {
					return <TableBody>{children}</TableBody>;
				},

				td: ({ children }) => {
					return <TableCell>{children}</TableCell>;
				},

				th: ({ children }) => {
					return <TableCell>{children}</TableCell>;
				},

				/**
				 * 2025-02-10 - The RemarkGFM plugin that we use currently doesn't have
				 * support for special alert messages like this:
				 * ```
				 * > [!IMPORTANT]
				 * > This module will only work with Git versions >=2.34, and...
				 * ```
				 * Have to intercept all blockquotes and see if their content is
				 * formatted like an alert.
				 */
				blockquote: (parseProps) => {
					const { node: _node, children, ...renderProps } = parseProps;
					const alertContent = parseChildrenAsAlertContent(children);
					if (alertContent === null) {
						return <blockquote {...renderProps}>{children}</blockquote>;
					}

					return (
						<MarkdownGfmAlert alertType={alertContent.type} {...renderProps}>
							{alertContent.children}
						</MarkdownGfmAlert>
					);
				},

				...components,
			}}
		>
			{children}
		</ReactMarkdown>
	);
};

export const MemoizedMarkdown = memo(Markdown, isEqual);

const githubFlavoredMarkdownAlertTypes = [
	"tip",
	"note",
	"important",
	"warning",
	"caution",
];

type AlertContent = Readonly<{
	type: string;
	children: readonly React.ReactNode[];
}>;

function parseChildrenAsAlertContent(
	jsxChildren: React.ReactNode,
): AlertContent | null {
	// Have no idea why the plugin parses the data by mixing node types
	// like this. Have to do a good bit of nested filtering.
	if (!Array.isArray(jsxChildren)) {
		return null;
	}

	const mainParentNode = jsxChildren.find(
		isValidElement<React.PropsWithChildren>,
	);
	let parentChildren = mainParentNode?.props.children;
	if (typeof parentChildren === "string") {
		// Children will only be an array if the parsed text contains other
		// content that can be turned into HTML. If there aren't any, you
		// just get one big string. Wrap it rather than splitting so that
		// embedded newlines are preserved for line-break conversion later.
		parentChildren = [parentChildren];
	}
	if (!Array.isArray(parentChildren)) {
		return null;
	}

	const outputContent = parentChildren
		.filter((el) => {
			if (isValidElement(el)) {
				return true;
			}
			return typeof el === "string" && el !== "\n";
		})
		.map((el) => {
			if (!isValidElement(el)) {
				return el;
			}
			if (el.type !== "a") {
				return el;
			}

			const recastProps = el.props as Record<string, unknown> & {
				children?: React.ReactNode;
			};
			if (recastProps.target === "_blank") {
				return el;
			}

			return {
				...el,
				props: {
					...recastProps,
					target: "_blank",
					children: (
						<>
							{recastProps.children}
							<span className="sr-only"> (link opens in new tab)</span>
						</>
					),
				},
			};
		});
	const [firstEl, ...remainingChildren] = outputContent;
	if (typeof firstEl !== "string") {
		return null;
	}

	// The alert marker (e.g., "[!IMPORTANT]") may share a string node
	// with subsequent content when inline formatting follows on the
	// next blockquote line. Split on the first newline so we only
	// test the marker portion.
	const firstNewline = firstEl.indexOf("\n");
	const alertCandidate =
		firstNewline === -1 ? firstEl : firstEl.substring(0, firstNewline);
	const trailingContent =
		firstNewline === -1 ? null : firstEl.substring(firstNewline + 1);

	const alertType = alertCandidate
		.trim()
		.toLowerCase()
		.replace("!", "")
		.replace("[", "")
		.replace("]", "");
	if (!githubFlavoredMarkdownAlertTypes.includes(alertType)) {
		return null;
	}

	if (trailingContent) {
		remainingChildren.unshift(trailingContent);
	}

	const hasLeadingLinebreak =
		isValidElement(remainingChildren[0]) && remainingChildren[0].type === "br";
	if (hasLeadingLinebreak) {
		remainingChildren.shift();
	}

	// GitHub's GFM alerts preserve line breaks within alert content,
	// but the markdown parser treats them as soft wraps (spaces).
	// Convert embedded newlines in text nodes to <br/> elements to
	// match GitHub's rendering behavior.
	const withLineBreaks: React.ReactNode[] = remainingChildren.flatMap(
		(child, i) => {
			if (typeof child !== "string" || !child.includes("\n")) {
				return [child];
			}
			const parts = child.split("\n");
			const result: React.ReactNode[] = [];
			for (let j = 0; j < parts.length; j++) {
				if (j > 0) {
					result.push(createElement("br", { key: `alert-br-${i}-${j}` }));
				}
				if (parts[j]) {
					result.push(parts[j]);
				}
			}
			return result;
		},
	);

	return {
		type: alertType,
		children: withLineBreaks,
	};
}

type MarkdownGfmAlertProps = Readonly<
	React.HTMLProps<HTMLElement> & {
		alertType: string;
	}
>;

const MarkdownGfmAlert: React.FC<MarkdownGfmAlertProps> = ({
	alertType,
	children,
	...delegatedProps
}) => {
	return (
		<div className="pb-6">
			<aside
				{...delegatedProps}
				className={cn(
					"border-l-4 p-4 text-content-primary",
					"[&_p]:m-0 [&_p]:mb-2",

					alertType === "important" &&
						"border-highlight-purple [&_p:first-of-type]:text-highlight-purple",

					alertType === "warning" &&
						"border-border-warning [&_p:first-of-type]:text-border-warning",

					alertType === "note" &&
						"border-highlight-sky [&_p:first-of-type]:text-highlight-sky",

					alertType === "tip" &&
						"border-highlight-green [&_p:first-of-type]:text-highlight-green",

					alertType === "caution" &&
						"border-highlight-red [&_p:first-of-type]:text-highlight-red",
				)}
			>
				<p className="font-bold">
					{alertType[0]?.toUpperCase() + alertType.slice(1).toLowerCase()}
				</p>
				{children}
			</aside>
		</div>
	);
};

const markdownClassName = cn(
	"text-base",
	"[&_:is(h1,h2,h3,h4,h5,h6)]:mt-8",
	"[&_:is(h1,h2,h3,h4,h5,h6)]:mb-4",
	"[&_:is(h1,h2,h3,h4,h5,h6)]:leading-tight",
	"[&_p]:mt-0 [&_p]:mb-4 [&_p:only-child]:my-0",
	"[&_ul]:mb-4 [&_ul]:flex [&_ul]:flex-col [&_ul]:gap-2",
	"[&_ol]:mb-4 [&_ol]:flex [&_ol]:flex-col [&_ol]:gap-2",
	"[&_li>ul]:mt-4 [&_li>ol]:mt-4 [&_li>p]:mb-0",
	"[&_.prismjs]:overflow-x-auto [&_.prismjs]:rounded-lg [&_.prismjs]:bg-surface-secondary [&_.prismjs]:px-6 [&_.prismjs]:py-4",
	"[&_.prismjs_code]:text-content-secondary",
	"[&_.prismjs_.key]:text-syntax-key [&_.prismjs_.property]:text-syntax-key",
	"[&_.prismjs_.inserted]:text-syntax-key [&_.prismjs_.keyword]:text-syntax-key",
	"[&_.prismjs_.deleted]:text-content-destructive",
);
