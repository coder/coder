import { ArrowLeftIcon, CopyIcon, GitBranchIcon } from "lucide-react";
import { useEffect, useState } from "react";
import { useQuery } from "react-query";
import { chatDiffContents, chatDiffFile } from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import { CheckIcon } from "#/components/AnimatedIcons/Check";
import { CopiedStatus } from "#/components/CopyButton/CopyButton";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useClipboard } from "#/hooks/useClipboard";
import { parsePullRequestUrl } from "../../utils/pullRequest";
import type { ChatMessageInputRef } from "../AgentChatInput";
import { CommentableDiffViewer } from "../DiffViewer/CommentableDiffViewer";
import { DiffStatBadge } from "../DiffViewer/DiffStats";
import type { DiffStyle, GetFileQuery } from "../DiffViewer/DiffViewer";
import { parseDiffString } from "../DiffViewer/parseDiff";

export { InlinePromptInput } from "../DiffViewer/CommentableDiffViewer";

// -------------------------------------------------------------------
// Branch copy button
// -------------------------------------------------------------------

const BranchCopyButton: React.FC<{ branch: string }> = ({ branch }) => {
	const { copyToClipboard, showCopiedSuccess } = useClipboard();
	return (
		<>
			<Tooltip>
				<TooltipTrigger asChild>
					<button
						type="button"
						onClick={() => copyToClipboard(branch)}
						aria-label={`Copy branch name: ${branch}`}
						className="inline-flex shrink-0 cursor-pointer items-center justify-center rounded-sm bg-transparent p-0.5 text-content-secondary transition-colors hover:bg-surface-secondary hover:text-content-primary"
					>
						{showCopiedSuccess ? (
							<CheckIcon className="size-3" />
						) : (
							<CopyIcon className="size-3" />
						)}
					</button>
				</TooltipTrigger>
				<TooltipContent side="bottom">
					{showCopiedSuccess ? "Copied" : "Copy branch name"}
				</TooltipContent>
			</Tooltip>
			<CopiedStatus show={showCopiedSuccess} />
		</>
	);
};

/** Returns the query that reads a file at the diff's head commit. */
const remoteDiffFileQuery = (
	chatId: string,
	ref: TypesGen.DiffStatusRef | undefined,
	headSha: string,
): GetFileQuery => {
	return (path) => chatDiffFile(chatId, { ref, sha: headSha, path });
};

// -------------------------------------------------------------------
// Main component
// -------------------------------------------------------------------

type RemoteDiffPanelProps = {
	chatId: string;
	isExpanded: boolean;
	chatInputRef: React.RefObject<ChatMessageInputRef | null>;
	diffStyle: DiffStyle;
	diffStatus?: TypesGen.ChatDiffStatus;
	remoteRef?: TypesGen.DiffStatusRef;
};

export const RemoteDiffPanel: React.FC<RemoteDiffPanelProps> = ({
	chatId,
	isExpanded,
	chatInputRef,
	diffStyle,
	diffStatus,
	remoteRef,
}) => {
	// ---------------------------------------------------------------
	// Data fetching
	// ---------------------------------------------------------------
	// A ref without a PR URL still has a fetchable branch diff.
	const hasPrUrl = Boolean(diffStatus?.url);
	const hasRefSelector = remoteRef !== undefined;
	const diffContentsQuery = useQuery({
		...chatDiffContents(chatId, remoteRef),
		enabled: hasPrUrl || hasRefSelector,
	});

	const diffContent = diffContentsQuery.data?.diff;

	const parsedFiles = parseDiffString(diffContent);
	// Context can be expanded only when the provider pinned the diff to a
	// head commit to read files at.
	const headSha = diffContentsQuery.data?.head_sha;

	// ---------------------------------------------------------------
	// Scroll-to-file from chat input chip clicks
	// ---------------------------------------------------------------
	const [scrollTarget, setScrollTarget] = useState<string | null>(null);

	useEffect(() => {
		const handler = (e: Event) => {
			const { fileName } = (e as CustomEvent).detail ?? {};
			if (typeof fileName !== "string") return;
			setScrollTarget(fileName);
		};
		window.addEventListener("file-reference-click", handler);
		return () => window.removeEventListener("file-reference-click", handler);
	}, []);

	const handleScrollComplete = () => {
		setScrollTarget(null);
	};

	// ---------------------------------------------------------------
	// Header content
	// ---------------------------------------------------------------
	const pullRequestUrl = diffStatus?.url;
	const parsedPr = pullRequestUrl ? parsePullRequestUrl(pullRequestUrl) : null;
	const baseBranch = diffStatus?.base_branch;
	// A cleared PR clears head_branch but keeps git_branch.
	const headBranch = diffStatus?.head_branch || diffStatus?.git_branch;

	// ---------------------------------------------------------------
	// Render
	// ---------------------------------------------------------------
	return (
		<div className="flex h-full flex-col">
			{/* Compact PR/branch sub-header */}
			{(pullRequestUrl || baseBranch || headBranch) && (
				<div className="flex shrink-0 items-center gap-2 px-3 py-1.5">
					<div className="flex min-w-0 items-center gap-1.5 text-[13px] text-content-secondary">
						{baseBranch || headBranch ? (
							<>
								<GitBranchIcon className="size-3.5 shrink-0" />
								{baseBranch && <span className="truncate">{baseBranch}</span>}
								{headBranch && baseBranch && (
									<ArrowLeftIcon className="size-3 shrink-0 opacity-50" />
								)}
								{headBranch && (
									<>
										<span className="truncate"> {headBranch}</span>
										<BranchCopyButton branch={headBranch} />
									</>
								)}
							</>
						) : parsedPr ? (
							<span className="truncate">
								{parsedPr.owner}/{parsedPr.repo}#{parsedPr.number}
							</span>
						) : (
							<span className="truncate">{pullRequestUrl}</span>
						)}
					</div>
					<div className="ml-auto flex shrink-0">
						{diffStatus?.additions || diffStatus?.deletions ? (
							<DiffStatBadge
								additions={diffStatus.additions}
								deletions={diffStatus.deletions}
							/>
						) : null}
					</div>
				</div>
			)}
			<CommentableDiffViewer
				parsedFiles={parsedFiles}
				isExpanded={isExpanded}
				diffStyle={diffStyle}
				isLoading={diffContentsQuery.isLoading}
				error={diffContentsQuery.isError ? diffContentsQuery.error : undefined}
				chatInputRef={chatInputRef}
				scrollToFile={scrollTarget}
				onScrollToFileComplete={handleScrollComplete}
				getFileQuery={
					headSha ? remoteDiffFileQuery(chatId, remoteRef, headSha) : undefined
				}
			/>
		</div>
	);
};
