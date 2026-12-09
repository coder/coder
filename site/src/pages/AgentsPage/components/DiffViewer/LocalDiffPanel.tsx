import { useQuery } from "react-query";
import { DetailedError } from "#/api/errors";
import { checkAuthorization } from "#/api/queries/authCheck";
import { chatDiffLocalFile } from "#/api/queries/chats";
import type { WorkspaceAgentRepoChanges } from "#/api/typesGenerated";
import type { ChatMessageInputRef } from "../AgentChatInput";
import type { DiffStyle } from "./DiffViewer";
import { PatchDiffViewer } from "./PatchDiffViewer";

type LocalDiffPanelProps = {
	chatId: string;
	workspaceId: string | undefined;
	repo: WorkspaceAgentRepoChanges;
	isExpanded: boolean;
	diffStyle: DiffStyle;
	chatInputRef: React.RefObject<ChatMessageInputRef | null>;
};

function requireBlobID(objectId: string | undefined): string {
	if (!objectId) {
		throw new DetailedError(
			"Cannot verify this file against the diff.",
			"Refresh to load the latest changes.",
		);
	}
	return objectId;
}

/** Shows workspace changes, with expansion gated by workspace SSH access. */
export const LocalDiffPanel: React.FC<LocalDiffPanelProps> = ({
	chatId,
	workspaceId,
	repo,
	isExpanded,
	diffStyle,
	chatInputRef,
}) => {
	const permission = useQuery({
		...checkAuthorization({
			checks: {
				canReadFile: {
					object: { resource_type: "workspace", resource_id: workspaceId },
					action: "ssh",
				},
			},
		}),
		enabled: Boolean(workspaceId),
	});
	const {
		repo_root: repoRoot,
		branch,
		remote_origin: origin,
		unified_diff: patch,
	} = repo;

	return (
		<PatchDiffViewer
			identity={[chatId, workspaceId, repoRoot, branch, origin]}
			patch={patch}
			isExpanded={isExpanded}
			emptyMessage="No file changes."
			diffStyle={diffStyle}
			chatInputRef={chatInputRef}
			getFileQuery={
				workspaceId && permission.isSuccess && permission.data.canReadFile
					? (path, objectId) =>
							chatDiffLocalFile(chatId, {
								workspaceId,
								repoRoot,
								path,
								objectId: requireBlobID(objectId),
							})
					: undefined
			}
		/>
	);
};
