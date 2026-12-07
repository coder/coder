import { chatDiffLocalFile } from "#/api/queries/chats";
import type { WorkspaceAgentRepoChanges } from "#/api/typesGenerated";
import type { ChatMessageInputRef } from "../AgentChatInput";
import { CommentableDiffViewer } from "../DiffViewer/CommentableDiffViewer";
import type { DiffStyle } from "../DiffViewer/DiffViewer";
import { useParsedDiff } from "./useParsedDiff";

type LocalDiffPanelProps = {
	chatId: string;
	repo: WorkspaceAgentRepoChanges;
	isExpanded: boolean;
	diffStyle: DiffStyle;
	chatInputRef: React.RefObject<ChatMessageInputRef | null>;
};

export const LocalDiffPanel: React.FC<LocalDiffPanelProps> = ({
	chatId,
	repo,
	isExpanded,
	diffStyle,
	chatInputRef,
}) => {
	const parsedFiles = useParsedDiff(repo.unified_diff);

	return (
		<CommentableDiffViewer
			parsedFiles={parsedFiles}
			isExpanded={isExpanded}
			emptyMessage="No file changes."
			diffStyle={diffStyle}
			chatInputRef={chatInputRef}
			getFileQuery={(path, objectId) =>
				chatDiffLocalFile(chatId, repo.repo_root, path, objectId)
			}
		/>
	);
};
