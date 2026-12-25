import type { FileDiffLoadedFiles, FileDiffMetadata } from "@pierre/diffs";
import { ArrowLeftIcon, CopyIcon, GitBranchIcon } from "lucide-react";
import { useEffect, useEffectEvent, useState } from "react";
import {
	type QueryClient,
	type UseQueryResult,
	useQuery,
	useQueryClient,
} from "react-query";
import { getErrorDetail, getErrorMessage, getErrorStatus } from "#/api/errors";
import {
	cachedChat,
	chatDiffContents,
	chatDiffFile,
	invalidateChatDiffContents,
} from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { CheckIcon } from "#/components/AnimatedIcons/Check";
import { Button } from "#/components/Button/Button";
import { CopiedStatus } from "#/components/CopyButton/CopyButton";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useClipboard } from "#/hooks/useClipboard";
import { parsePullRequestUrl } from "../../utils/pullRequest";
import type { ChatMessageInputRef } from "../AgentChatInput";
import { CommentableDiffViewer } from "../DiffViewer/CommentableDiffViewer";
import { DiffStatBadge } from "../DiffViewer/DiffStats";
import type { DiffStyle } from "../DiffViewer/DiffViewer";
import { parseDiffString } from "../DiffViewer/parseDiff";
import { reconstructDiffSides } from "./reconstructDiffSides";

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

const BranchNames: React.FC<{ base?: string; head?: string }> = ({
	base,
	head,
}) => (
	<>
		<GitBranchIcon className="size-3.5 shrink-0" />
		{base && <span className="truncate">{base}</span>}
		{head && base && <ArrowLeftIcon className="size-3 shrink-0 opacity-50" />}
		{head && (
			<>
				<span className="truncate"> {head}</span>
				<BranchCopyButton branch={head} />
			</>
		)}
	</>
);

// -------------------------------------------------------------------
// External auth prompt
// -------------------------------------------------------------------

const ExternalAuthRequiredAlert: React.FC<{
	chatId: string;
	auth: TypesGen.ChatDiffExternalAuth;
}> = ({ chatId, auth }) => {
	const { user } = useAuthenticated();
	// Diffs use the chat owner's provider link, so only the owner can fix it.
	const canAuthenticate =
		useQuery(cachedChat(chatId)).data?.owner_id === user.id;
	const queryClient = useQueryClient();
	const [isAwaitingLogin, setIsAwaitingLogin] = useState(false);
	const refetchDiffs = useEffectEvent(() => {
		void invalidateChatDiffContents(queryClient, chatId);
	});

	// Window-focus refetching is disabled app-wide, so refetch every ref's
	// diff whenever the user returns after opening the login popup. The
	// alert unmounts once the diff no longer needs authentication.
	useEffect(() => {
		if (!isAwaitingLogin) {
			return;
		}
		window.addEventListener("focus", refetchDiffs);
		return () => window.removeEventListener("focus", refetchDiffs);
	}, [isAwaitingLogin]);

	return (
		<Alert
			severity="warning"
			actions={
				canAuthenticate && (
					<Button
						size="sm"
						onClick={() => {
							window.open(
								auth.authenticate_url,
								"_blank",
								"width=900,height=600",
							);
							setIsAwaitingLogin(true);
						}}
					>
						Log in with {auth.display_name}
					</Button>
				)
			}
		>
			<AlertTitle>{auth.display_name} authentication required</AlertTitle>
			<AlertDescription>
				{canAuthenticate
					? `Your ${auth.display_name} account is not linked, or its authorization expired or was revoked. Log in to view this diff.`
					: `The chat owner must log in with ${auth.display_name} before this diff can be shown.`}
			</AlertDescription>
		</Alert>
	);
};

// -------------------------------------------------------------------
// External auth gate
// -------------------------------------------------------------------

/**
 * Renders children unless the diff needs the chat owner to authenticate
 * with the git provider, in which case it shows the login prompt and any
 * error from refetching the diff.
 */
const ExternalAuthGate: React.FC<
	React.PropsWithChildren<{
		chatId: string;
		query: UseQueryResult<TypesGen.ChatDiffContents>;
	}>
> = ({ chatId, query, children }) => {
	const auth = query.data?.external_auth_required;
	if (!auth) {
		return children;
	}
	return (
		<div className="flex flex-col gap-3 p-3">
			{query.isError && <ErrorAlert error={query.error} />}
			<ExternalAuthRequiredAlert chatId={chatId} auth={auth} />
		</div>
	);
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
	const queryClient = useQueryClient();
	// A ref without a PR URL still has a fetchable branch diff.
	const hasPrUrl = Boolean(diffStatus?.url);
	const hasRefSelector = remoteRef !== undefined;
	const diffContentsQuery = useQuery({
		...chatDiffContents(chatId, remoteRef),
		enabled: hasPrUrl || hasRefSelector,
	});

	const diffContent = diffContentsQuery.data?.diff;

	const canExpand = diffContentsQuery.data?.provider === "github";
	const parsedFiles = parseDiffString(diffContent, {
		cacheHighlighting: !canExpand,
	});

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
							<BranchNames base={baseBranch} head={headBranch} />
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
			<ExternalAuthGate chatId={chatId} query={diffContentsQuery}>
				<CommentableDiffViewer
					parsedFiles={parsedFiles}
					isExpanded={isExpanded}
					diffStyle={diffStyle}
					isLoading={diffContentsQuery.isLoading}
					error={diffContentsQuery.error}
					chatInputRef={chatInputRef}
					scrollToFile={scrollTarget}
					onScrollToFileComplete={handleScrollComplete}
					loadDiffFiles={
						canExpand
							? (file) =>
									loadRemoteDiffSides(queryClient, chatId, remoteRef, file)
							: undefined
					}
				/>
			</ExternalAuthGate>
		</div>
	);
};

const loadRemoteDiffSides = async (
	queryClient: QueryClient,
	chatId: string,
	ref: TypesGen.DiffStatusRef | undefined,
	file: FileDiffMetadata,
): Promise<FileDiffLoadedFiles> => {
	try {
		// Expandable files always have an object ID in their diff.
		const { contents } = await queryClient.fetchQuery(
			chatDiffFile(chatId, file.newObjectId ?? "", ref),
		);
		const files = reconstructDiffSides(file, contents);
		if (!files) {
			throw new Error("The file does not match this diff.");
		}

		return files;
	} catch (error) {
		toast.error(getErrorMessage(error, "Failed to load the file."), {
			description: getErrorDetail(error),
			// The viewer must link their own account, even if the owner has one.
			action: getErrorStatus(error) === 403 && {
				label: "Open settings",
				onClick: () =>
					window.open(
						"/settings/external-auth",
						"_blank",
						"noopener,noreferrer",
					),
			},
		});
		throw error;
	}
};
