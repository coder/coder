import type {
	DiffLineAnnotation,
	FileDiffContentsLoader,
	FileDiffMetadata,
	SelectedLineRange,
} from "@pierre/diffs";
import { ArrowUpIcon } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { Button } from "#/components/Button/Button";
import { Kbd } from "#/components/Kbd/Kbd";
import {
	annotationLineForBox,
	annotationSideForBox,
	type CommentBoxState,
	commentBoxFromRange,
	contentRangeForBox,
	selectedLinesForBox,
} from "../../utils/diffCommentSelection";
import type { ChatMessageInputRef } from "../AgentChatInput";
import type { DiffStyle } from "../DiffViewer/DiffViewer";
import { DiffViewer } from "../DiffViewer/DiffViewer";

// -------------------------------------------------------------------
// Diff content extraction
// -------------------------------------------------------------------

/** Extracts an inclusive line range on the given side, including context lines. */
export function extractDiffContent(
	parsedFiles: readonly FileDiffMetadata[],
	fileName: string,
	startLine: number,
	endLine: number,
	side: "additions" | "deletions",
): string {
	const file = parsedFiles.find((f) => f.name === fileName);
	if (!file) return "";

	const lines = side === "additions" ? file.additionLines : file.deletionLines;

	// Expanding context replaces the patch lines with the whole file.
	if (!file.isPartial) {
		return lines.slice(startLine - 1, endLine).join("");
	}

	return file.hunks
		.flatMap((hunk) => {
			const [hunkStart, count, index] =
				side === "additions"
					? [hunk.additionStart, hunk.additionCount, hunk.additionLineIndex]
					: [hunk.deletionStart, hunk.deletionCount, hunk.deletionLineIndex];
			const from = Math.max(startLine - hunkStart, 0);
			const to = Math.min(endLine - hunkStart + 1, count);

			return from < to ? lines.slice(index + from, index + to) : [];
		})
		.join("");
}

// -------------------------------------------------------------------
// Inline prompt input
// -------------------------------------------------------------------

/**
 * Inline input rendered as a diff annotation under the selected
 * line(s). Supports multiline via Shift+Enter. Enter submits,
 * Escape dismisses.
 */
export const InlinePromptInput: React.FC<{
	onSubmit: (text: string) => void;
	onCancel: () => void;
}> = ({ onSubmit, onCancel }) => {
	const [text, setText] = useState("");
	const textareaRef = useRef<HTMLTextAreaElement>(null);

	useLayoutEffect(() => {
		textareaRef.current?.focus();
	}, []);

	return (
		<div className="px-2 py-1.5">
			<div className="rounded-lg border border-border/80 bg-surface-secondary/45 p-1 shadow-xs has-[textarea:focus]:ring-2 has-[textarea:focus]:ring-content-link/40">
				<textarea
					ref={textareaRef}
					className="w-full resize-none border-none bg-transparent px-3 py-2 font-sans text-sm leading-5 text-content-primary placeholder:text-content-secondary outline-hidden ring-0 focus:outline-hidden focus:ring-0"
					placeholder="Add a comment..."
					rows={2}
					value={text}
					onChange={(e) => setText(e.target.value)}
					onKeyDown={(e) => {
						if (e.key === "Enter" && !e.shiftKey) {
							e.preventDefault();
							if (text.trim()) {
								onSubmit(text.trim());
							} else {
								onCancel();
							}
						}
						if (e.key === "Escape") {
							e.preventDefault();
							onCancel();
						}
					}}
				/>
				<div className="flex items-end justify-between gap-2 pl-2.5 pr-1.5 pb-1.5">
					<span className="text-xs text-content-secondary">
						<Kbd>Esc</Kbd> to cancel
					</span>
					<Button
						size="icon"
						variant="default"
						className="size-7 rounded-full transition-colors [&>svg]:size-4! [&>svg]:p-0"
						disabled={!text.trim()}
						onMouseDown={(e: React.MouseEvent) => {
							// Prevent blur from firing before click.
							e.preventDefault();
						}}
						onClick={() => {
							if (text.trim()) {
								onSubmit(text.trim());
							}
						}}
					>
						<ArrowUpIcon />
						<span className="sr-only">Add to chat</span>
					</Button>
				</div>
			</div>
		</div>
	);
};

// -------------------------------------------------------------------
// CommentableDiffViewer
// -------------------------------------------------------------------

type CommentableDiffViewerProps = {
	/** Parsed file diffs to render. */
	parsedFiles: readonly FileDiffMetadata[];
	/** Whether the panel is in expanded mode. */
	isExpanded: boolean;
	/** Loading state. */
	isLoading?: boolean;
	/** Error state. */
	error?: unknown;
	/** Empty state message. */
	emptyMessage?: string;
	/** Which diff rendering style to use. */
	diffStyle: DiffStyle;
	/** Ref to the chat message input for inserting comments. */
	chatInputRef: React.RefObject<ChatMessageInputRef | null>;
	/** Scroll to a specific file. */
	scrollToFile?: string | null;
	/** Called after scrollToFile has been processed. */
	onScrollToFileComplete?: () => void;
	/** Loads both sides of a file. Enables expanding unchanged lines. */
	loadDiffFiles?: FileDiffContentsLoader;
};

/**
 * Wraps `DiffViewer` with inline commenting support. Click a line
 * number or select a range to open a comment input that inserts a
 * file reference chip and text into the chat input.
 */
export const CommentableDiffViewer: React.FC<CommentableDiffViewerProps> = ({
	parsedFiles,
	chatInputRef,
	...diffViewerProps
}) => {
	// ---------------------------------------------------------------
	// Comment / annotation state
	// ---------------------------------------------------------------
	const [activeCommentBox, setActiveCommentBox] =
		useState<CommentBoxState | null>(null);
	const [previewSelection, setPreviewSelection] = useState<{
		fileName: string;
		range: SelectedLineRange;
	} | null>(null);

	// Keep the current files while a comment is open, because new files can remove
	// its line. CodeView ignores new files unless the version changes.
	const [version, setVersion] = useState(0);
	const [shownFiles, setShownFiles] = useState(parsedFiles);
	if (shownFiles !== parsedFiles && !activeCommentBox) {
		setShownFiles(parsedFiles);
		setVersion((v) => v + 1);
	}

	const updateCommentBox = (box: CommentBoxState | null) => {
		setActiveCommentBox(box);
		setVersion((v) => v + 1);
	};

	// ---------------------------------------------------------------
	// Line interaction callbacks
	// ---------------------------------------------------------------
	const handleLineNumberClick = (
		fileName: string,
		props: {
			lineNumber: number;
			annotationSide: "additions" | "deletions";
		},
	) => {
		setPreviewSelection(null);
		updateCommentBox({
			fileName,
			start: props.lineNumber,
			startSide: props.annotationSide,
			end: props.lineNumber,
			endSide: props.annotationSide,
		});
	};

	const handleLineSelected = (
		fileName: string,
		range: SelectedLineRange | null,
	) => {
		setPreviewSelection(null);

		const box = commentBoxFromRange(fileName, range);
		if (!box) {
			updateCommentBox(null);
			return;
		}

		// A refresh during the selection can remove the line the box attaches to.
		const line = annotationLineForBox(box);
		const side = annotationSideForBox(box);
		const isLineShown =
			extractDiffContent(shownFiles, fileName, line, line, side) !== "";
		updateCommentBox(isLineShown ? box : null);
	};

	const handleLineSelectionChange = (
		fileName: string,
		range: SelectedLineRange | null,
	) => {
		setPreviewSelection(range ? { fileName, range } : null);
	};

	// ---------------------------------------------------------------
	// Annotation helpers
	// ---------------------------------------------------------------
	const getLineAnnotations = (
		fileName: string,
	): DiffLineAnnotation<string>[] => {
		if (activeCommentBox && activeCommentBox.fileName === fileName) {
			return [
				{
					side: annotationSideForBox(activeCommentBox),
					lineNumber: annotationLineForBox(activeCommentBox),
					metadata: "active-input",
				},
			];
		}
		return [];
	};

	const getSelectedLines = (fileName: string): SelectedLineRange | null => {
		if (activeCommentBox && activeCommentBox.fileName === fileName) {
			return selectedLinesForBox(activeCommentBox);
		}
		if (previewSelection && previewSelection.fileName === fileName) {
			return previewSelection.range;
		}
		return null;
	};

	const handleCancelComment = () => {
		setPreviewSelection(null);
		updateCommentBox(null);
	};

	const handleSubmitComment = (text: string) => {
		if (!activeCommentBox) return;
		const { startLine, endLine, side } = contentRangeForBox(activeCommentBox);
		const content = extractDiffContent(
			shownFiles,
			activeCommentBox.fileName,
			startLine,
			endLine,
			side,
		);
		// Single imperative call: chip inserted atomically
		// in one Lexical update. No rAF hack needed.
		chatInputRef.current?.addFileReference({
			fileName: activeCommentBox.fileName,
			startLine,
			endLine,
			content,
		});
		if (text.trim()) {
			chatInputRef.current?.insertText(text);
		}
		chatInputRef.current?.focus();
		updateCommentBox(null);
	};

	const renderAnnotation = (annotation: DiffLineAnnotation<string>) => {
		if (annotation.metadata === "active-input") {
			return (
				<InlinePromptInput
					onSubmit={handleSubmitComment}
					onCancel={handleCancelComment}
				/>
			);
		}
		return null;
	};

	// ---------------------------------------------------------------
	// Render
	// ---------------------------------------------------------------
	return (
		<DiffViewer
			{...diffViewerProps}
			parsedFiles={shownFiles}
			version={version}
			onLineNumberClick={handleLineNumberClick}
			onLineSelected={handleLineSelected}
			onLineSelectionChange={handleLineSelectionChange}
			getLineAnnotations={getLineAnnotations}
			getSelectedLines={getSelectedLines}
			renderAnnotation={renderAnnotation}
		/>
	);
};
