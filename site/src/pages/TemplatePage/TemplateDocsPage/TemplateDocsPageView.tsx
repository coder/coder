import frontMatter from "front-matter";
import { LinkIcon, ListIcon } from "lucide-react";
import { createElement, useEffect, useRef, useState } from "react";
import type { Components, ExtraProps } from "react-markdown";
import { Link, useLocation } from "react-router";
import rehypeSlug from "rehype-slug";
import { Button } from "#/components/Button/Button";
import { Link as StyledLink } from "#/components/Link/Link";
import { MarkdownLink, MemoizedMarkdown } from "#/components/Markdown/Markdown";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "#/components/Popover/Popover";

type HeadingNode = NonNullable<ExtraProps["node"]>;

const nodeText = (
	node: HeadingNode | HeadingNode["children"][number],
): string => {
	if (node.type === "text") {
		return node.value;
	}
	return "children" in node ? node.children.map(nodeText).join("") : "";
};

const MarkdownHeading: Components["h1"] = ({ node, children, id }) => {
	const { search } = useLocation();
	const tagName = node?.tagName ?? "h1";
	const text = node ? nodeText(node).trim() : "";
	// Headings without text have nothing to link to or list.
	if (!id || !text) {
		return createElement(tagName, { className: "scroll-mt-24" }, children);
	}
	return createElement(
		tagName,
		{
			id: `template-heading-${id}`,
			"data-slug": id,
			"aria-label": text,
			tabIndex: -1,
			className: "group/heading relative scroll-mt-24",
		},
		<Link
			to={{ search, hash: `#${id}` }}
			aria-label={`Link to ${text}`}
			className="absolute -left-6 top-1/2 -translate-y-1/2 p-1 text-content-secondary hover:text-content-primary focus-visible:outline focus-visible:outline-2"
		>
			<LinkIcon
				aria-hidden="true"
				className="size-4 pointer-fine:opacity-0 group-hover/heading:opacity-100 group-focus-within/heading:opacity-100"
			/>
		</Link>,
		children,
	);
};

const components: Components = {
	h1: MarkdownHeading,
	h2: MarkdownHeading,
	h3: MarkdownHeading,
	h4: MarkdownHeading,
	h5: MarkdownHeading,
	h6: MarkdownHeading,
	a: function DocumentLink({ href, children }) {
		const { search } = useLocation();
		if (!href?.startsWith("#"))
			return <MarkdownLink href={href}>{children}</MarkdownLink>;
		return (
			<StyledLink asChild className="text-[length:inherit] pl-0">
				<Link to={{ search, hash: href }}>{children}</Link>
			</StyledLink>
		);
	},
};
const plugins = [rehypeSlug];

// Tailwind needs literal class names, so each heading level maps to one.
const tocIndent: Record<number, string> = {
	2: "pl-3",
	3: "pl-6",
	4: "pl-9",
	5: "pl-12",
	6: "pl-[60px]",
};

type TemplateDocsPageViewProps = {
	readme: string;
};

/**
 * Shows a template version's README with heading anchors and a table of
 * contents.
 */
export const TemplateDocsPageView: React.FC<TemplateDocsPageViewProps> = ({
	readme,
}) => {
	const location = useLocation();
	const body = frontMatter(readme).body;
	const contentRef = useRef<HTMLDivElement>(null);
	const [tocOpen, setTocOpen] = useState(false);
	// Radix would return focus to the trigger on close, taking it off the heading.
	const navigatingFromToc = useRef(false);
	const [headings, setHeadings] = useState<HTMLElement[]>([]);

	// Read the rendered outline once per document so the TOC always uses the renderer's slugs.
	useEffect(() => {
		const content = contentRef.current;
		setHeadings(
			body && content
				? Array.from(content.querySelectorAll<HTMLElement>("[data-slug]"))
				: [],
		);
	}, [body]);

	useEffect(() => {
		if (!location.hash) return;
		let id: string;
		try {
			id = decodeURIComponent(location.hash.slice(1));
		} catch {
			return;
		}
		const target = headings.find((heading) => heading.dataset.slug === id);
		if (target) {
			target.scrollIntoView();
			target.focus({ preventScroll: true });
		}
	}, [headings, location]);

	return (
		<div
			className="rounded-lg border border-solid bg-surface-primary"
			id="readme"
		>
			<div className="flex items-center gap-4 border-b py-2 pr-4 pl-6">
				<span className="flex-1 font-semibold text-content-secondary">
					README.md
				</span>
				{headings.length > 0 && (
					<Popover open={tocOpen} onOpenChange={setTocOpen}>
						<PopoverTrigger asChild>
							<Button
								variant="subtle"
								size="icon"
								aria-label="Table of contents"
							>
								<ListIcon />
							</Button>
						</PopoverTrigger>
						<PopoverContent
							align="end"
							className="max-h-[var(--radix-popover-content-available-height)] overflow-y-auto wrap-anywhere p-3"
							onCloseAutoFocus={(event) => {
								if (navigatingFromToc.current) {
									event.preventDefault();
									navigatingFromToc.current = false;
								}
							}}
						>
							<nav aria-label="Table of contents">
								<ul className="m-0 list-none p-0">
									{headings.map((item) => (
										<li
											key={item.id}
											className={tocIndent[Number(item.tagName.slice(1))]}
										>
											<Link
												className="block py-1 text-sm text-content-primary"
												to={{
													search: location.search,
													hash: `#${item.dataset.slug}`,
												}}
												onClick={() => {
													navigatingFromToc.current = true;
													setTocOpen(false);
												}}
											>
												{item.textContent}
											</Link>
										</li>
									))}
								</ul>
							</nav>
						</PopoverContent>
					</Popover>
				)}
			</div>
			<div ref={contentRef} className="max-w-215 px-8 pt-2 pb-12">
				{body.trim() ? (
					<MemoizedMarkdown rehypePlugins={plugins} components={components}>
						{body}
					</MemoizedMarkdown>
				) : (
					<p>No documentation provided.</p>
				)}
			</div>
		</div>
	);
};
