import type { FC } from "react";
import { useMutation } from "react-query";
import { useNavigate, useParams } from "react-router";
import { toast } from "sonner";
import { API, encodePathSegment } from "#/api/api";
import { pageTitle } from "#/utils/page";
import { useWorkspaceSettings } from "./useWorkspaceSettings";
import type { WorkspaceSettingsFormValues } from "./WorkspaceSettingsForm";
import { WorkspaceSettingsPageView } from "./WorkspaceSettingsPageView";

const WorkspaceSettingsPage: FC = () => {
	const params = useParams() as {
		workspace: string;
		username: string;
	};
	const workspaceName = params.workspace;
	const username = params.username.replace("@", "");
	const { workspace } = useWorkspaceSettings();
	const navigate = useNavigate();

	const mutation = useMutation({
		mutationFn: async (formValues: WorkspaceSettingsFormValues) => {
			await Promise.all([
				API.patchWorkspace(workspace.id, { name: formValues.name }),
				API.updateWorkspaceAutomaticUpdates(
					workspace.id,
					formValues.automatic_updates,
				),
			]);
		},
		onSuccess: (_, formValues) => {
			toast.success(`Workspace "${formValues.name}" updated successfully.`);
			navigate(
				`/@${encodePathSegment(username)}/${encodePathSegment(formValues.name)}/settings`,
			);
		},
	});

	return (
		<>
			<title>{pageTitle(workspaceName, "Settings")}</title>

			<WorkspaceSettingsPageView
				error={mutation.error}
				workspace={workspace}
				onCancel={() =>
					navigate(
						`/@${encodePathSegment(username)}/${encodePathSegment(workspaceName)}`,
					)
				}
				onSubmit={mutation.mutateAsync}
			/>
		</>
	);
};

export default WorkspaceSettingsPage;
