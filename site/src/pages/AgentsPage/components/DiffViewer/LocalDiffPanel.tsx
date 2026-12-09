import type { WorkspaceAgentRepoChanges } from "#/api/typesGenerated";
import type { ChatMessageInputRef } from "../AgentChatInput";
import { CommentableDiffViewer } from "../DiffViewer/CommentableDiffViewer";
import type { DiffStyle, GetFileQuery } from "../DiffViewer/DiffViewer";
import { useParsedDiff } from "./useParsedDiff";

type LocalDiffPanelProps = {
	getFileQuery?: GetFileQuery;
	repo: WorkspaceAgentRepoChanges;
	isExpanded: boolean;
	diffStyle: DiffStyle;
	chatInputRef: React.RefObject<ChatMessageInputRef | null>;
};

export const LocalDiffPanel: React.FC<LocalDiffPanelProps> = ({
	getFileQuery,
	repo,
	isExpanded,
	diffStyle,
	chatInputRef,
}) => {
	const parsedFiles = useParsedDiff(repo.unified_diff, {
		canExpand: Boolean(getFileQuery),
	});

	return (
		<CommentableDiffViewer
			parsedFiles={parsedFiles}
			isExpanded={isExpanded}
			emptyMessage="No file changes."
			diffStyle={diffStyle}
			chatInputRef={chatInputRef}
			getFileQuery={getFileQuery}
		/>
	);
};
