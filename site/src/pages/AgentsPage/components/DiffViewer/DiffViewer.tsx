import { DEFAULT_CODE_VIEW_FILE_METRICS } from "@pierre/diffs";
import type {
	CodeViewHandle,
	CodeViewItem,
	DiffLineAnnotation,
	FileDiffMetadata,
	SelectedLineRange,
	VirtualFileMetrics,
} from "@pierre/diffs/react";
import { CodeView } from "@pierre/diffs/react";
import type { FileTreeSortComparator, GitStatusEntry } from "@pierre/trees";
import { FileTree, useFileTree } from "@pierre/trees/react";
import { cn } from "cn";
import { Fragment, useEffect, useRef, useState } from "react";
import {
	type FetchQueryOptions,
	hashKey,
	type QueryClient,
	useQueryClient,
} from "react-query";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import type { ChatDiffFileQueryData } from "#/api/queries/chats";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import {
	DIFFS_GIT_COLOR_CSS,
	DIFFS_GIT_COLOR_STYLE,
} from "#/components/SyntaxHighlighter/diffsGitColors";
import { toast } from "#/components/Toaster/toast";
import { useTheme } from "#/theme/context";
import { countChangedLines } from "../../utils/countChangedLines";
import { changeColor, changeLabel } from "../../utils/diffColors";
import { SEPARATOR_CSS } from "../ChatElements/tools/utils";
import { DiffStatsText } from "./DiffStats";
import { restoreDiffFiles } from "./restoreDiffFiles";
import { useActiveFileTracking } from "./useActiveFileTracking";

type DiffViewerProps = {
	parsedFiles: readonly FileDiffMetadata[];
	/** Bump when files or annotations change. */
	version: number;
	isExpanded: boolean;
	isLoading?: boolean;
	error?: unknown;
	emptyMessage?: string;
	diffStyle: DiffStyle;
	onLineNumberClick: (
		fileName: string,
		props: { lineNumber: number; annotationSide: "additions" | "deletions" },
	) => void;
	/** Fires when a line selection is committed (e.g. on pointer up). */
	onLineSelected: (fileName: string, range: SelectedLineRange | null) => void;
	/** Fires continuously as the selection range changes during a drag. */
	onLineSelectionChange: (
		fileName: string,
		range: SelectedLineRange | null,
	) => void;
	getLineAnnotations: (fileName: string) => DiffLineAnnotation<string>[];
	getSelectedLines: (fileName: string) => SelectedLineRange | null;
	renderAnnotation?: (
		annotation: DiffLineAnnotation<string>,
	) => React.ReactNode;
	scrollToFile?: string | null;
	onScrollToFileComplete?: () => void;
	getFileQuery?: GetFileQuery;
};

/**
 * Returns the query for a file's new side. `path` is the file's
 * repository-relative path from the diff, and `newObjectId` is the blob ID
 * when the diff has one.
 */
export type GetFileQuery = (
	path: string,
	newObjectId: string | undefined,
) => FetchQueryOptions<ChatDiffFileQueryData> & {
	/** Returns whether another expansion should reuse this error without a new read. */
	shouldReuseCachedError?: (error: unknown) => boolean;
};

// The file API follows symlinks and refuses directories, including submodules.
// The patch line holds the link destination or the submodule commit ID.
const SINGLE_LINE_MODES = new Set(["120000", "160000"]);

export type DiffStyle = "unified" | "split";
const DIFF_STYLE_KEY = "agents.diff-view-style";

const DIFF_VIEWER_LINE_HEIGHT = 16.5;
const DIFF_HEADER_HEIGHT = 32;
const HUNK_SEPARATOR_HEIGHT = 28;
// Card surface visible around the code, at the sides and below it.
const DIFF_CARD_INSET = 4;
const DIFF_CARD_GAP = 8;

// Minimum width (px) of the diff container at which the file tree sidebar is
// shown alongside the diff. Below this the diff takes the full width unless the
// viewer is explicitly expanded.
const FILE_TREE_THRESHOLD = 1000;

const diffViewerStyle = {
	"--diffs-font-family": '"Geist Mono Variable", monospace, monospace',
	"--diffs-header-font-family": '"Geist Variable", system-ui, sans-serif',
	"--diffs-font-size": "11px",
	"--diffs-line-height": `${DIFF_VIEWER_LINE_HEIGHT}px`,
	...DIFFS_GIT_COLOR_STYLE,
} satisfies React.CSSProperties;

/**
 * Renders each file as a card: the header and a frame around the inset code
 * use the secondary surface, and the code sits on the page surface. The code
 * background is set here because the app's worker pool theme replaces the
 * `theme` option, and its editor background matches the card.
 */
const DIFF_CARD_CSS = [
	":host {",
	"  --diffs-bg: hsl(var(--surface-primary));",
	"  display: flow-root;",
	"  overflow: clip;",
	"  border-radius: 8px;",
	"  background-color: hsl(var(--surface-secondary));",
	"}",
	"pre[data-diff] {",
	`  margin: 0 ${DIFF_CARD_INSET}px ${DIFF_CARD_INSET}px;`,
	"  border-radius: 6px;",
	"  overflow: clip;",
	"}",
].join(" ");

const diffViewerMetrics: Partial<VirtualFileMetrics> = {
	diffHeaderHeight: DIFF_HEADER_HEIGHT,
	hunkSeparatorHeight: HUNK_SEPARATOR_HEIGHT,
	lineHeight: DIFF_VIEWER_LINE_HEIGHT,
	// CodeView computes item heights from these metrics instead of measuring
	// them, so the card frame below the code is added to the default padding.
	paddingBottom: DEFAULT_CODE_VIEW_FILE_METRICS.spacing + DIFF_CARD_INSET,
};

const fileTreeStyle = {
	height: "100%",
	"--trees-font-family-override": '"Geist Variable", system-ui, sans-serif',
	"--trees-font-size-override": "13px",
	"--trees-border-color-override": "hsl(var(--border-default))",
	"--trees-bg-override": "hsl(var(--surface-primary))",
	"--trees-fg-override": "hsl(var(--content-primary))",
	"--trees-muted-fg-override": "hsl(var(--content-secondary))",
	"--trees-selected-bg-override": "hsl(var(--surface-secondary))",
	"--trees-padding-inline-override": "0px",
	"--trees-item-margin-x-override": "0px",
	"--trees-border-radius-override": "0px",
	"--trees-git-added-color-override": "hsl(var(--git-added))",
	"--trees-git-deleted-color-override": "hsl(var(--git-deleted))",
	"--trees-git-modified-color-override": "hsl(var(--git-modified))",
	"--trees-git-renamed-color-override": "hsl(var(--git-modified))",
} satisfies React.CSSProperties;

// Single full-path ordering rule shared by the sidebar tree and the flat diff
// list so the two cannot drift apart. useFileTree applies the sort comparator
// to the whole flat set of path entries (directories included), so it must be
// a full-path comparator, not a basename one: at the first differing segment a
// directory sorts before a file, dot-prefixed names first, then
// case-insensitive locale order; a shorter path sorts before its descendants.
function compareTreeEntries(
	aSegments: readonly string[],
	aIsDirectory: boolean,
	bSegments: readonly string[],
	bIsDirectory: boolean,
): number {
	const shared = Math.min(aSegments.length, bSegments.length);
	for (let i = 0; i < shared; i++) {
		const aSegment = aSegments[i];
		const bSegment = bSegments[i];
		if (aSegment === bSegment) {
			continue;
		}
		// A segment is a directory when it is not the last one, or when the
		// entry itself is a directory whose final segment this is.
		const aSegmentIsDir = i < aSegments.length - 1 || aIsDirectory;
		const bSegmentIsDir = i < bSegments.length - 1 || bIsDirectory;
		if (aSegmentIsDir !== bSegmentIsDir) {
			return aSegmentIsDir ? -1 : 1;
		}
		const aIsDot = aSegment.charCodeAt(0) === 46;
		const bIsDot = bSegment.charCodeAt(0) === 46;
		if (aIsDot !== bIsDot) {
			return aIsDot ? -1 : 1;
		}
		return aSegment.toLowerCase().localeCompare(bSegment.toLowerCase());
	}
	if (aSegments.length !== bSegments.length) {
		return aSegments.length - bSegments.length;
	}
	if (aIsDirectory === bIsDirectory) {
		return 0;
	}
	return aIsDirectory ? -1 : 1;
}

// Passed to useFileTree so the sidebar uses compareTreeEntries rather than the
// library's undocumented default sort. The entry carries the full segment
// list. Exported for unit tests that verify the tree order matches the diff.
export const treeSortComparator: FileTreeSortComparator = (left, right) =>
	compareTreeEntries(
		left.segments,
		left.isDirectory,
		right.segments,
		right.isDirectory,
	);

// Orders the flat diff list to the sidebar tree's leaf order so scrolling moves
// monotonically down the tree. Diff entries are always files, so it runs the
// same compareTreeEntries the tree uses, keeping the two orders identical by
// construction. Exported for unit tests that pin the shared ordering.
export function compareTreePaths(a: string, b: string): number {
	return compareTreeEntries(a.split("/"), false, b.split("/"), false);
}

// The library forces classic, space-reserving scrollbars via
// scrollbar-gutter: stable, leaving a permanent empty strip on the right.
// Restore the default gutter so the scrollbar overlays content while scrolling
// instead of reserving width, and keep it slim when it does appear.
const fileTreeUnsafeCSS = [
	"[data-file-tree-virtualized-scroll='true'] {",
	"  scrollbar-gutter: auto !important;",
	"  scrollbar-width: thin;",
	"}",
].join(" ");

function gitStatusForFile(
	fileDiff: FileDiffMetadata,
): GitStatusEntry["status"] {
	switch (fileDiff.type) {
		case "new":
			return "added";
		case "deleted":
			return "deleted";
		case "rename-pure":
		case "rename-changed":
			return "renamed";
		default:
			return "modified";
	}
}

function HeaderContent({ fileDiff }: { fileDiff: FileDiffMetadata }) {
	const { additions, deletions } = countChangedLines(fileDiff);
	return (
		<div className="flex h-8 min-w-0 items-center justify-between gap-3 rounded-t-lg bg-surface-secondary py-2 px-2.5 font-sans text-sm">
			<div className="flex min-w-0 items-baseline gap-2 overflow-hidden">
				<span
					className={cn(
						"shrink-0 text-[11px] font-semibold leading-none",
						changeColor(fileDiff.type),
					)}
				>
					{changeLabel(fileDiff.type)}
				</span>
				{fileDiff.prevName && fileDiff.prevName !== fileDiff.name && (
					<span className="truncate text-xs text-content-secondary">
						{fileDiff.prevName}
					</span>
				)}
				<span className="truncate text-xs text-content-primary">
					{fileDiff.name}
				</span>
			</div>
			<DiffStatsText additions={additions} deletions={deletions} />
		</div>
	);
}

function DiffFileTree({
	files,
	activePath,
	onUserSelectPath,
}: {
	files: readonly FileDiffMetadata[];
	activePath: string | null;
	onUserSelectPath: (fileName: string) => void;
}) {
	const paths = files.map((file) => file.name);
	const gitStatus = files.map((file) => ({
		path: file.name,
		status: gitStatusForFile(file),
	}));
	// Tracks the row currently selected in the model so scroll-driven syncing
	// can skip redundant selects.
	const selectedPathRef = useRef<string | null>(null);
	// Set while we replace the selection programmatically. The model emits
	// selection events synchronously, so this drops the echoes from our own
	// deselect/select calls in one window instead of looping back into
	// onUserSelectPath. A user click can only land between effect runs, when
	// the flag is already false.
	const isSyncingSelectionRef = useRef(false);
	const { model } = useFileTree({
		density: "compact",
		flattenEmptyDirectories: false,
		gitStatus,
		initialExpansion: "open",
		sort: treeSortComparator,
		unsafeCSS: fileTreeUnsafeCSS,
		onSelectionChange: (selectedPaths) => {
			const selectedPath = selectedPaths.at(-1) ?? null;
			selectedPathRef.current = selectedPath;
			if (isSyncingSelectionRef.current) {
				return;
			}
			if (selectedPath) {
				onUserSelectPath(selectedPath);
			}
		},
		paths,
	});

	useEffect(() => {
		model.resetPaths(paths);
		model.setGitStatus(gitStatus);
	}, [gitStatus, model, paths]);

	// Drive the tree selection from the active file. The @pierre/trees item
	// handle's select() is additive, so a scrolled-past file stays
	// highlighted unless its selection is cleared. Replace the whole
	// selection with just the active file, suppressing the echoed events.
	useEffect(() => {
		if (!activePath || selectedPathRef.current === activePath) return;
		const item = model.getItem(activePath);
		if (!item) return;
		isSyncingSelectionRef.current = true;
		for (const path of model.getSelectedPaths()) {
			if (path !== activePath) {
				model.getItem(path)?.deselect();
			}
		}
		item.select();
		isSyncingSelectionRef.current = false;
		selectedPathRef.current = activePath;
	}, [activePath, model]);

	return (
		<FileTree
			model={model}
			className="block size-full min-h-0"
			style={fileTreeStyle}
		/>
	);
}

export function loadDiffStyle(): DiffStyle {
	const stored = localStorage.getItem(DIFF_STYLE_KEY);
	if (stored === "split" || stored === "unified") {
		return stored;
	}
	return "unified";
}

export function saveDiffStyle(style: DiffStyle): void {
	localStorage.setItem(DIFF_STYLE_KEY, style);
}

// The loading state mirrors the real diff layout: file cards with a
// header holding a change badge and line counts, gutter-aligned code
// lines, and centered hunk separators. Keeping the same shape avoids a
// jarring swap when the parsed diff replaces the placeholder.
function SkeletonLine({ width }: { width: string }) {
	return (
		<div
			className="flex items-center gap-3 px-2.5"
			style={{ height: DIFF_VIEWER_LINE_HEIGHT }}
		>
			<Skeleton className="h-2 w-4 shrink-0" />
			<Skeleton className={cn("h-2", width)} />
		</div>
	);
}

function SkeletonSeparator() {
	return (
		<div className="flex items-center gap-3 px-2.5 py-2">
			<div className="h-px flex-1 bg-border" />
			<Skeleton className="h-2 w-24" />
			<div className="h-px flex-1 bg-border" />
		</div>
	);
}

function SkeletonFile({ groups }: { groups: readonly (readonly string[])[] }) {
	return (
		<div className="rounded-lg bg-surface-secondary px-1 pb-1">
			<div className="flex h-8 items-center justify-between gap-3 py-2 px-1.5">
				<div className="flex items-center gap-2">
					<Skeleton className="size-3 rounded-xs" />
					<Skeleton className="h-3 w-44" />
				</div>
				<Skeleton className="h-3 w-14" />
			</div>
			<div className="rounded-md bg-surface-primary py-1">
				{groups.map((lines, groupIndex) => (
					<Fragment key={groupIndex}>
						{groupIndex > 0 && <SkeletonSeparator />}
						{lines.map((width, lineIndex) => (
							<SkeletonLine key={lineIndex} width={width} />
						))}
					</Fragment>
				))}
			</div>
		</div>
	);
}

const DIFF_SKELETON_FILES = [
	[
		["w-3/4", "w-1/2", "w-5/6"],
		["w-2/3", "w-2/5", "w-3/4", "w-1/3"],
	],
	[
		["w-1/2", "w-5/6"],
		["w-2/3", "w-1/3"],
	],
] as const;

function DiffViewerSkeleton() {
	return (
		<div
			role="status"
			aria-label="Loading diff"
			aria-busy
			className="flex flex-col gap-2 px-2"
		>
			{DIFF_SKELETON_FILES.map((groups, fileIndex) => (
				<SkeletonFile key={fileIndex} groups={groups} />
			))}
		</div>
	);
}

// A previous read can fail after the requesting view is superseded, so a
// cached error does not imply that the user has seen it.
const reportedCachedErrors = new WeakSet<Error>();

// CodeView only logs failures. Skip notifying for superseded diffs, which
// can mismatch the refreshed file. Rethrow to keep expansion retryable.
const loadDiffFiles = async (
	fileDiff: FileDiffMetadata,
	queryClient: QueryClient,
	getFileQuery: GetFileQuery,
	isCurrent: (fileDiff: FileDiffMetadata) => boolean,
) => {
	let fileQuery: ReturnType<GetFileQuery> | undefined;
	try {
		if (fileDiff.mode && SINGLE_LINE_MODES.has(fileDiff.mode)) {
			return restoreDiffFiles(fileDiff, fileDiff.additionLines.join(""));
		}
		fileQuery = getFileQuery(fileDiff.name, fileDiff.newObjectId);
		if (fileQuery.shouldReuseCachedError) {
			const previousError = queryClient.getQueryState(
				fileQuery.queryKey,
			)?.error;
			if (fileQuery.shouldReuseCachedError(previousError)) throw previousError;
		}
		const file = await queryClient.fetchQuery(fileQuery);
		return restoreDiffFiles(fileDiff, file.contents, file.blobVerified);
	} catch (error) {
		if (!isCurrent(fileDiff)) {
			throw error;
		}
		if (error instanceof Error && fileQuery?.shouldReuseCachedError?.(error)) {
			if (reportedCachedErrors.has(error)) throw error;
			reportedCachedErrors.add(error);
		}
		toast.error(getErrorMessage(error, "Failed to load the file."), {
			id: `diff-context:${fileQuery ? hashKey(fileQuery.queryKey) : fileDiff.name}`,
			description: getErrorDetail(error),
		});
		throw error;
	}
};

export const DiffViewer: React.FC<DiffViewerProps> = ({
	parsedFiles,
	version,
	isExpanded,
	isLoading,
	error,
	emptyMessage = "No file changes to display.",
	diffStyle,
	onLineNumberClick,
	onLineSelected,
	onLineSelectionChange,
	getLineAnnotations,
	getSelectedLines,
	renderAnnotation,
	scrollToFile,
	onScrollToFileComplete,
	getFileQuery,
}) => {
	const queryClient = useQueryClient();
	const theme = useTheme();
	const codeViewRef = useRef<CodeViewHandle<string, undefined>>(null);
	const isDark = theme.mode === "dark";
	const [activeFile, setActiveFile] = useState<string | null>(null);

	// Measure the diff container so the file tree only appears when there is
	// enough horizontal room, rather than keying off the viewport width.
	const [containerEl, setContainerEl] = useState<HTMLDivElement | null>(null);
	const [containerWidth, setContainerWidth] = useState(0);
	useEffect(() => {
		if (!containerEl) return;
		setContainerWidth(containerEl.getBoundingClientRect().width);
		const observer = new ResizeObserver(([entry]) => {
			setContainerWidth(entry.contentRect.width);
		});
		observer.observe(containerEl);
		return () => observer.disconnect();
	}, [containerEl]);

	const showTree = isExpanded || containerWidth >= FILE_TREE_THRESHOLD;
	const handleScroll = useActiveFileTracking({
		enabled: showTree,
		onActiveFileChange: (path) =>
			setActiveFile((current) => (current === path ? current : path)),
	});

	const options: React.ComponentProps<typeof CodeView<string>>["options"] = {
		diffStyle,
		diffIndicators: "bars",
		overflow: "scroll",
		stickyHeaders: true,
		layout: { paddingTop: 0, paddingBottom: DIFF_CARD_GAP, gap: DIFF_CARD_GAP },
		hunkSeparators: "line-info",
		itemMetrics: diffViewerMetrics,
		unsafeCSS: [SEPARATOR_CSS, DIFFS_GIT_COLOR_CSS, DIFF_CARD_CSS].join(" "),
		themeType: isDark ? "dark" : "light",
		theme: isDark ? "github-dark-high-contrast" : "github-light",
		enableLineSelection: true,
		enableGutterUtility: true,
		loadDiffFiles:
			getFileQuery &&
			((fileDiff) =>
				loadDiffFiles(fileDiff, queryClient, getFileQuery, (file) => {
					const item = codeViewRef.current?.getItem(file.name);
					return item?.type === "diff" && item.fileDiff === file;
				})),
		onLineNumberClick: (props, item) => {
			if (item.type === "diff" && props.type === "diff-line") {
				onLineNumberClick(item.item.id, props);
			}
		},
		onLineSelected: (range, item) => {
			if (item.type === "diff") {
				onLineSelected(item.item.id, range);
			}
		},
		onLineSelectionChange: (range, item) => {
			if (item.type === "diff") {
				onLineSelectionChange(item.item.id, range);
			}
		},
		onGutterUtilityClick: (range, item) => {
			if (item.type === "diff") {
				onLineSelected(item.item.id, range);
			}
		},
	};

	// Render the diff in the same order the sidebar tree lays out its leaves so
	// scrolling moves monotonically down the tree.
	const sortedFiles = [...parsedFiles].sort((a, b) =>
		compareTreePaths(a.name, b.name),
	);

	const items: CodeViewItem<string>[] = sortedFiles.map((fileDiff) => ({
		id: fileDiff.name,
		type: "diff",
		fileDiff,
		annotations: getLineAnnotations(fileDiff.name),
		version,
	}));

	const selectedLines = (() => {
		for (const fileDiff of sortedFiles) {
			const range = getSelectedLines(fileDiff.name);
			if (range) return { id: fileDiff.name, range };
		}
		return null;
	})();

	const canScroll = !isLoading && !error && items.length > 0;

	useEffect(() => {
		if (!scrollToFile) return;
		// CodeView is not mounted while loading/erroring/empty, so the ref is
		// null. Skip the scroll without signalling completion so the parent
		// keeps the pending target and retries once the view is ready.
		if (!canScroll || !codeViewRef.current) return;
		codeViewRef.current.scrollTo({
			type: "item",
			id: scrollToFile,
			align: "start",
			behavior: "instant",
		});
		onScrollToFileComplete?.();
	}, [scrollToFile, onScrollToFileComplete, canScroll]);

	if (isLoading) {
		return <DiffViewerSkeleton />;
	}

	if (error) {
		return <ErrorAlert error={error} />;
	}

	if (items.length === 0) {
		return (
			<div className="flex h-full flex-1 items-center justify-center p-6 text-center text-xs text-content-secondary">
				{emptyMessage}
			</div>
		);
	}

	return (
		<div
			ref={setContainerEl}
			className="flex h-full min-h-0 min-w-0 overflow-hidden"
		>
			{showTree && (
				<aside className="h-full min-h-0 w-72 shrink-0">
					<DiffFileTree
						files={sortedFiles}
						activePath={activeFile}
						onUserSelectPath={(fileName) => {
							setActiveFile(fileName);
							codeViewRef.current?.scrollTo({
								type: "item",
								id: fileName,
								align: "start",
								behavior: "instant",
							});
						}}
					/>
				</aside>
			)}
			<CodeView
				ref={codeViewRef}
				items={items}
				options={options}
				selectedLines={selectedLines}
				className="h-full min-h-0 min-w-0 flex-1 overflow-auto px-2"
				style={diffViewerStyle}
				onScroll={handleScroll}
				renderCustomHeader={(item) =>
					item.type === "diff" ? (
						<HeaderContent fileDiff={item.fileDiff} />
					) : null
				}
				renderAnnotation={(annotation) =>
					"side" in annotation ? renderAnnotation?.(annotation) : null
				}
			/>
		</div>
	);
};
