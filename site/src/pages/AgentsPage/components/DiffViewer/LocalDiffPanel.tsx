import type { FileDiffLoadedFiles, FileDiffMetadata } from "@pierre/diffs";
import { type QueryClient, useQuery, useQueryClient } from "react-query";
import { DetailedError, getErrorDetail, getErrorMessage } from "#/api/errors";
import { checkAuthorization } from "#/api/queries/authCheck";
import { chatDiffLocalFile } from "#/api/queries/chats";
import type { WorkspaceAgentRepoChanges } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import type { ChatMessageInputRef } from "../AgentChatInput";
import { CommentableDiffViewer } from "../DiffViewer/CommentableDiffViewer";
import type { DiffStyle } from "../DiffViewer/DiffViewer";
import { parseDiffString } from "../DiffViewer/parseDiff";
import { restoreDiffFiles } from "./restoreDiffFiles";

type LocalDiffPanelProps = {
	chatId: string;
	workspaceId: string | undefined;
	repo: WorkspaceAgentRepoChanges;
	isExpanded: boolean;
	diffStyle: DiffStyle;
	chatInputRef: React.RefObject<ChatMessageInputRef | null>;
};

export const LocalDiffPanel: React.FC<LocalDiffPanelProps> = ({
	chatId,
	workspaceId,
	repo,
	isExpanded,
	diffStyle,
	chatInputRef,
}) => {
	const queryClient = useQueryClient();
	const { data: permissions } = useQuery({
		...checkAuthorization({
			checks: {
				canReadFiles: {
					object: { resource_type: "workspace", resource_id: workspaceId },
					action: "ssh",
				},
			},
		}),
		enabled: Boolean(workspaceId),
	});
	const canExpand = Boolean(permissions?.canReadFiles);
	const repoRoot = repo.repo_root;
	const parsedFiles = parseDiffString(repo.unified_diff);

	return (
		<CommentableDiffViewer
			parsedFiles={parsedFiles}
			isExpanded={isExpanded}
			emptyMessage="No file changes."
			diffStyle={diffStyle}
			chatInputRef={chatInputRef}
			loadDiffFiles={
				canExpand
					? (file) => loadWorkspaceFile(queryClient, chatId, repoRoot, file)
					: undefined
			}
		/>
	);
};

/** Rebuilds both sides of a diff from the workspace file, or reports why not. */
const loadWorkspaceFile = async (
	queryClient: QueryClient,
	chatId: string,
	repoRoot: string,
	file: FileDiffMetadata,
): Promise<FileDiffLoadedFiles> => {
	try {
		const { contents } = await queryClient.fetchQuery(
			chatDiffLocalFile(chatId, { repoRoot, path: file.name }),
		);

		// Git can check out a file with different line endings than its patch.
		const eol = file.additionLines[0]?.endsWith("\r\n") ? "\r\n" : "\n";
		const files =
			restoreDiffFiles(file, contents) ??
			restoreDiffFiles(file, contents.replace(/\r?\n/g, eol));
		if (!files) {
			throw new DetailedError(
				"The file does not match this diff.",
				"Refresh to load the latest changes, then try again.",
			);
		}

		return files;
	} catch (error) {
		toast.error(getErrorMessage(error, "Failed to load the file."), {
			description: getErrorDetail(error),
		});
		throw error;
	}
};
