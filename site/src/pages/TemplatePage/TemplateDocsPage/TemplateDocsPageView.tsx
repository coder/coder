import frontMatter from "front-matter";
import { LinkIcon, ListIcon } from "lucide-react";
import {
	createContext,
	createElement,
	useContext,
	useEffect,
	useRef,
	useState,
} from "react";
import type { Components, ExtraProps } from "react-markdown";
import { Link, parsePath, useLocation } from "react-router";
import rehypeSlug from "rehype-slug";
import type { TemplateVersionDocument } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Loader } from "#/components/Loader/Loader";
import { MarkdownLink, MemoizedMarkdown } from "#/components/Markdown/Markdown";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "#/components/Popover/Popover";
import { LinkTabs, LinkTabsList, TabLink } from "#/components/Tabs/Tabs";

type HeadingNode = NonNullable<ExtraProps["node"]>;

const nodeText = (
	node: HeadingNode | HeadingNode["children"][number],
): string => {
	if (node.type === "text") {
		return node.value;
	}
	return "children" in node ? node.children.map(nodeText).join("") : "";
};

const readmeName = "README.md";
const DocumentContext = createContext<{ names: string[]; search: string }>({
	names: [],
	search: "",
});

const documentSearch = (search: string, name: string) => {
	const params = new URLSearchParams(search);
	if (name === readmeName) params.delete("doc");
	else params.set("doc", name);
	return params.toString();
};

const MarkdownHeading: Components["h1"] = ({ node, children, id }) => {
	const { search } = useContext(DocumentContext);
	const tagName = node?.tagName ?? "h1";
	const text = node ? nodeText(node).trim() : "";
	// Headings without text have nothing to link to or list.
	if (!id || !text) {
		return createElement(tagName, null, children);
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
			className="absolute -left-6 top-1/2 -translate-y-1/2 rounded-sm p-1 text-content-secondary hover:text-content-primary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
		>
			<LinkIcon
				aria-hidden="true"
				className="size-4 pointer-fine:opacity-0 group-hover/heading:opacity-100 group-focus-within/heading:opacity-100"
			/>
		</Link>,
		children,
	);
};

const documentTarget = (href: string, names: string[], search: string) => {
	if (href.startsWith("#")) return { search, hash: href };
	const { pathname, hash, search: query } = parsePath(href);
	if (!pathname || query) return;
	try {
		const name = decodeURIComponent(pathname.replace(/^\.\//, ""));
		if (names.includes(name))
			return { search: documentSearch(search, name), hash };
	} catch {
		// Malformed URLs stay ordinary Markdown links.
		return;
	}
};

const components: Components = {
	h1: MarkdownHeading,
	h2: MarkdownHeading,
	h3: MarkdownHeading,
	h4: MarkdownHeading,
	h5: MarkdownHeading,
	h6: MarkdownHeading,
	a: function DocumentLink({ href, children }) {
		const { search, names } = useContext(DocumentContext);
		const to = href && documentTarget(href, names, search);
		return to ? (
			<MarkdownLink asChild>
				<Link to={to}>{children}</Link>
			</MarkdownLink>
		) : (
			<MarkdownLink href={href}>{children}</MarkdownLink>
		);
	},
};

// Tailwind needs literal class names, so each heading level maps to one.
const tocIndent: Partial<Record<number, string>> = {
	2: "pl-3",
	3: "pl-6",
	4: "pl-9",
	5: "pl-12",
	6: "pl-15",
};

type TemplateDocsPageViewProps = {
	readme: string;
	documents: readonly TemplateVersionDocument[];
	isLoading?: boolean;
	error?: unknown;
};

/**
 * Selects a document by ?doc= and falls back to the README for unknown tabs.
 */
export const TemplateDocsPageView: React.FC<TemplateDocsPageViewProps> = ({
	readme,
	documents,
	isLoading,
	error,
}) => {
	const location = useLocation();
	const requested =
		new URLSearchParams(location.search).get("doc") || readmeName;
	const selected = documents.find((doc) => doc.name === requested);
	const active = selected?.name ?? readmeName;
	const missing = requested !== active;
	const names = [readmeName, ...documents.map((doc) => doc.name)];
	const search = missing
		? documentSearch(location.search, readmeName)
		: location.search;
	if (isLoading && missing) return <Loader />;
	return (
		<div className="flex flex-col gap-4">
			{Boolean(error) && <ErrorAlert error={error} />}
			{missing && !error && (
				<p role="status" className="py-3">
					Document not found. Showing README.md instead.
				</p>
			)}
			<div className="rounded-lg border bg-surface-primary" id="readme">
				<DocumentContext.Provider value={{ names, search }}>
					<DocumentBody content={selected?.content ?? readme} missing={missing}>
						{documents.length > 0 ? (
							<DocumentTabs active={active} />
						) : (
							<span className="flex-1 py-4 font-semibold text-content-secondary">
								README.md
							</span>
						)}
						{isLoading && (
							<span role="status" className="text-sm text-content-secondary">
								Loading documents…
							</span>
						)}
					</DocumentBody>
				</DocumentContext.Provider>
			</div>
		</div>
	);
};

type DocumentTabsProps = { active: string };
const DocumentTabs: React.FC<DocumentTabsProps> = ({ active }) => {
	const { names, search } = useContext(DocumentContext);
	return (
		<nav
			aria-label="Template documents"
			className="min-w-0 flex-1 overflow-x-auto px-1"
		>
			<LinkTabs active={active} className="w-max border-0">
				<LinkTabsList>
					{names.map((name) => (
						<TabLink
							className="focus-visible:ring-inset focus-visible:ring-offset-0"
							value={name}
							key={name}
							to={{ search: documentSearch(search, name) }}
						>
							{name}
						</TabLink>
					))}
				</LinkTabsList>
			</LinkTabs>
		</nav>
	);
};

const stripFrontMatter = (content: string) => {
	try {
		return frontMatter(content).body;
	} catch {
		// Markdown thematic breaks can look like invalid YAML front matter.
		return content;
	}
};

type DocumentBodyProps = {
	content: string;
	missing: boolean;
	children: React.ReactNode;
};
const DocumentBody: React.FC<DocumentBodyProps> = ({
	content,
	missing,
	children,
}) => {
	const location = useLocation();
	const body = stripFrontMatter(content);
	const contentRef = useRef<HTMLDivElement>(null);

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
		if (missing || !location.hash) return;
		let id: string;
		try {
			id = decodeURIComponent(location.hash.slice(1));
		} catch {
			return;
		}
		const target = headings.find((heading) => heading.dataset.slug === id);
		if (target && contentRef.current?.contains(target)) {
			target.scrollIntoView();
			target.focus({ preventScroll: true });
		}
	}, [headings, location, missing]);

	return (
		<>
			<div className="flex items-center gap-4 border-b pr-4 pl-6">
				{children}
				{headings.length > 0 && <TableOfContents headings={headings} />}
			</div>
			<div ref={contentRef} className="max-w-215 px-8 pt-2 pb-12">
				{body.trim() ? (
					<MemoizedMarkdown
						rehypePlugins={[rehypeSlug]}
						components={components}
					>
						{body}
					</MemoizedMarkdown>
				) : (
					<p>No documentation provided.</p>
				)}
			</div>
		</>
	);
};

type TableOfContentsProps = { headings: HTMLElement[] };
const TableOfContents: React.FC<TableOfContentsProps> = ({ headings }) => {
	const { search } = useContext(DocumentContext);
	const [tocOpen, setTocOpen] = useState(false);
	// Radix would return focus to the trigger on close, taking it off the heading.
	const navigatingFromToc = useRef(false);
	return (
		<Popover open={tocOpen} onOpenChange={setTocOpen}>
			<PopoverTrigger asChild>
				<Button variant="subtle" size="icon" aria-label="Table of contents">
					<ListIcon />
				</Button>
			</PopoverTrigger>
			<PopoverContent
				align="end"
				aria-label="Table of contents"
				className="wrap-anywhere p-3"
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
									className="block py-1 text-sm text-content-primary hover:underline"
									to={{
										search,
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
	);
};
