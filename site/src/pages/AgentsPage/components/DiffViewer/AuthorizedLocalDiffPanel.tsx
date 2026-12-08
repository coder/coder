import { useQuery } from "react-query";
import { checkAuthorization } from "#/api/queries/authCheck";
import { chatDiffLocalFile } from "#/api/queries/chats";
import { Alert } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { LocalDiffPanel } from "./LocalDiffPanel";

type AuthorizedLocalDiffPanelProps = Omit<
	React.ComponentProps<typeof LocalDiffPanel>,
	"getFileQuery"
> & { chatId: string; workspaceId?: string };

/** Offers context expansion only after the workspace SSH check succeeds. */
export const AuthorizedLocalDiffPanel: React.FC<
	AuthorizedLocalDiffPanelProps
> = ({ chatId, workspaceId, ...props }) => {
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
	return (
		<div className="flex min-h-0 flex-1 flex-col">
			{permission.isError && (
				<Alert
					severity="warning"
					className="shrink-0"
					actions={
						<Button
							size="sm"
							variant="outline"
							disabled={permission.isFetching}
							onClick={() => void permission.refetch()}
						>
							Retry permission check
						</Button>
					}
				>
					Could not check whether you can expand diff context.
				</Alert>
			)}
			<LocalDiffPanel
				{...props}
				getFileQuery={
					workspaceId &&
					permission.isSuccess &&
					permission.data.canReadFile === true
						? (path, newObjectId) =>
								chatDiffLocalFile(
									chatId,
									props.repo.repo_root,
									path,
									newObjectId,
								)
						: undefined
				}
			/>
		</div>
	);
};
