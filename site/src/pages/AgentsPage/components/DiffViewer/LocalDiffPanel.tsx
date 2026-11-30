import type { FileDiffMetadata } from "@pierre/diffs";
import { useState } from "react";
import { chatDiffLocalFile } from "#/api/queries/chats";
import type { WorkspaceAgentRepoChanges } from "#/api/typesGenerated";
import type { ChatMessageInputRef } from "../AgentChatInput";
import { CommentableDiffViewer } from "../DiffViewer/CommentableDiffViewer";
import type { DiffStyle } from "../DiffViewer/DiffViewer";
import { parseDiffString, reparseDiffString } from "../DiffViewer/parseDiff";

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
	// Each watcher update resends the whole diff. Reusing the files whose
	// patch did not change keeps their expanded context.
	const [parsed, setParsed] = useState<{
		diff: string | undefined;
		files: readonly FileDiffMetadata[];
	}>(() => ({
		diff: repo.unified_diff,
		files: parseDiffString(repo.unified_diff),
	}));
	if (parsed.diff !== repo.unified_diff) {
		setParsed({
			diff: repo.unified_diff,
			files: reparseDiffString(parsed.files, repo.unified_diff),
		});
	}

	return (
		<CommentableDiffViewer
			parsedFiles={parsed.files}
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
