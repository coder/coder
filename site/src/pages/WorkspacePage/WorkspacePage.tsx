import { useEffect } from "react";
import { useQuery, useQueryClient } from "react-query";
import { useParams } from "react-router";
import { browserStreams } from "#/api/api";
import { getErrorMessage } from "#/api/errors";
import { template as templateQueryOptions } from "#/api/queries/templates";
import { workspaceBuildsKey } from "#/api/queries/workspaceBuilds";
import {
	workspaceByOwnerAndName,
	workspaceByOwnerAndNameKey,
	workspacePermissions,
} from "#/api/queries/workspaces";
import type { Workspace } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { Margins } from "#/components/Margins/Margins";
import { toast } from "#/components/Toaster/toast";
import { WorkspaceReadyPage } from "./WorkspaceReadyPage";

const WorkspacePage: React.FC = () => {
	const queryClient = useQueryClient();
	const params = useParams() as {
		username: string;
		workspace: string;
	};
	const workspaceName = params.workspace;
	const username = params.username.replace("@", "");

	// Workspace
	const workspaceQueryOptions = workspaceByOwnerAndName(
		username,
		workspaceName,
	);
	const workspaceQuery = useQuery(workspaceQueryOptions);
	const workspace = workspaceQuery.data;

	// Template
	const templateQuery = useQuery({
		...templateQueryOptions(workspace?.template_id ?? ""),
		enabled: Boolean(workspace),
	});
	const template = templateQuery.data;

	// Permissions
	const permissionsQuery = useQuery(workspacePermissions(workspace));
	const permissions = permissionsQuery.data;

	// Watch workspace changes
	const workspaceId = workspace?.id;
	useEffect(() => {
		if (!workspaceId) {
			return;
		}

		const queryKey = workspaceByOwnerAndNameKey(username, workspaceName);
		return browserStreams.watchWorkspace(workspaceId, {
			onError: (error) =>
				toast.error(
					getErrorMessage(error, "Unable to load workspace updates."),
				),
			onMessage(next) {
				const previous = queryClient.getQueryData<Workspace>(queryKey);
				// After a rename, the URL's name may now belong to another workspace.
				if (
					previous?.id !== workspaceId ||
					next.name.toLowerCase() !== workspaceName.toLowerCase()
				) {
					return;
				}
				// A full snapshot; an older HTTP refetch must not overwrite it.
				void queryClient.cancelQueries({ queryKey, exact: true });
				queryClient.setQueryData(queryKey, next);
				if (
					previous.latest_build.id !== next.latest_build.id ||
					previous.latest_build.status !== next.latest_build.status
				) {
					void queryClient.invalidateQueries({
						queryKey: workspaceBuildsKey(workspaceId),
					});
				}
			},
		}).dispose;
	}, [workspaceId, username, workspaceName, queryClient]);

	// Page statuses
	const pageError =
		workspaceQuery.error ?? templateQuery.error ?? permissionsQuery.error;
	const isLoading = !workspace || !template || !permissions;

	return pageError ? (
		<Margins>
			<ErrorAlert error={pageError} className="my-4" />
		</Margins>
	) : isLoading ? (
		<Loader />
	) : (
		<WorkspaceReadyPage
			workspace={workspace}
			template={template}
			permissions={permissions}
		/>
	);
};

export default WorkspacePage;
