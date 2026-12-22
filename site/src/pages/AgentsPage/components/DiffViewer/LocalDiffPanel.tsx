import type { FileDiffLoadedFiles, FileDiffMetadata } from "@pierre/diffs";
import { type QueryClient, useQuery, useQueryClient } from "react-query";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import { checkAuthorization } from "#/api/queries/authCheck";
import { chatDiffLocalFile } from "#/api/queries/chats";
import type { WorkspaceAgentRepoChanges } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import type { ChatMessageInputRef } from "../AgentChatInput";
import { CommentableDiffViewer } from "../DiffViewer/CommentableDiffViewer";
import type { DiffStyle } from "../DiffViewer/DiffViewer";
import { parseDiffString } from "../DiffViewer/parseDiff";
import { reconstructDiffSidesOrThrow } from "./reconstructDiffSides";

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
	const parsedFiles = parseDiffString(repo.unified_diff, {
		cacheHighlighting: !canExpand,
	});

	return (
		<CommentableDiffViewer
			parsedFiles={parsedFiles}
			isExpanded={isExpanded}
			emptyMessage="No file changes."
			diffStyle={diffStyle}
			chatInputRef={chatInputRef}
			loadDiffFiles={
				canExpand
					? (file) =>
							loadWorkspaceDiffSides(queryClient, chatId, repo.repo_root, file)
					: undefined
			}
		/>
	);
};

const loadWorkspaceDiffSides = async (
	queryClient: QueryClient,
	chatId: string,
	repoRoot: string,
	file: FileDiffMetadata,
): Promise<FileDiffLoadedFiles> => {
	try {
		const { contents } = await queryClient.fetchQuery(
			chatDiffLocalFile(chatId, { repoRoot, path: file.name }),
		);
		return reconstructDiffSidesOrThrow(file, contents);
	} catch (error) {
		toast.error(getErrorMessage(error, "Failed to load the file."), {
			description: getErrorDetail(error),
		});
		throw error;
	}
};
