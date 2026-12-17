import { useState } from "react";
import {
	useInfiniteQuery,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { Navigate, useNavigate, useSearchParams } from "react-router";
import { fileArchive } from "#/api/queries/files";
import {
	type FoundationVersionPushRequest,
	foundationVersion,
	foundationVersions,
	pushFoundationVersion,
} from "#/api/queries/foundations";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { UnsavedChangesDialog } from "#/components/Dialog/UnsavedChangesDialog/UnsavedChangesDialog";
import { Loader } from "#/components/Loader/Loader";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import {
	latestFoundationVersionId,
	selectedFoundationVersionNameOrId,
} from "#/modules/foundations/foundationVersions";
import { linkToFoundation } from "#/modules/navigation";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { useFoundationLayoutContext } from "#/pages/FoundationPage/FoundationLayout";
import type { FileTree } from "#/utils/filetree";
import { pageTitle } from "#/utils/page";
import { FoundationFilesEditor } from "./FoundationFilesEditor";
import { FoundationVersionSelect } from "./FoundationVersionSelect";

/** The editor of the Files tab, for a user who may update the foundation. */
const FoundationFilesEditPage: React.FC = () => {
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const { foundation, organizationName, foundationName, permissions } =
		useFoundationLayoutContext();
	const [searchParams, setSearchParams] = useSearchParams();
	const requestedVersion = searchParams.get("version");
	const [isDirty, setIsDirty] = useState(false);
	const latestVersionId = latestFoundationVersionId(foundation);
	// With no version in the URL, the editor writes the first version while
	// the foundation has none, and keeps it while it has edits.
	const isFirstVersion = !requestedVersion && (isDirty || !latestVersionId);
	const selectedVersion = isFirstVersion
		? undefined
		: selectedFoundationVersionNameOrId(foundation, requestedVersion);
	const versionQuery = useQuery({
		...foundationVersion(
			organizationName,
			foundationName,
			selectedVersion ?? "",
		),
		enabled: Boolean(selectedVersion),
	});
	// The picker lists the versions; their read error shows above the toolbar.
	const versionsQuery = useInfiniteQuery({
		...foundationVersions(organizationName, foundationName),
		enabled: Boolean(selectedVersion),
	});
	const archiveQuery = useQuery({
		...fileArchive(versionQuery.data?.file_id ?? ""),
		enabled: Boolean(versionQuery.data),
	});
	const pushVersionMutation = useMutation(pushFoundationVersion(queryClient));
	const unsavedChanges = useUnsavedChangesPrompt(
		isDirty && !pushVersionMutation.isPending,
	);
	const filesLink = `${linkToFoundation(organizationName, foundationName)}/files`;

	// The edited version is fixed in the URL, so that a change of the latest
	// version does not replace the editor.
	if (!requestedVersion && versionQuery.data) {
		return (
			<Navigate replace to={{ search: `?version=${versionQuery.data.name}` }} />
		);
	}

	const editorProps = {
		latestVersionId,
		isDirty,
		onEdit: () => setIsDirty(true),
		isSaving: pushVersionMutation.isPending,
		saveError: pushVersionMutation.error,
		onCloseSaveDialog: pushVersionMutation.reset,
		onSave: (
			files: FileTree,
			movedFrom: ReadonlyMap<string, string>,
			request: FoundationVersionPushRequest,
		) => {
			pushVersionMutation.mutate(
				{
					organization: organizationName,
					foundation: foundationName,
					files,
					base: archiveQuery.data?.reader,
					movedFrom,
					request,
				},
				{
					onSuccess: (version) =>
						navigate(`${filesLink}?version=${version.name}`),
				},
			);
		},
	};

	let content: React.ReactNode;
	if (isFirstVersion) {
		content = (
			<FoundationFilesEditor
				{...editorProps}
				initialFileTree={{ "main.tf": "" }}
				versionSelect={undefined}
				isFirstVersion
				cancelLink={filesLink}
			/>
		);
	} else if (!versionQuery.data || !archiveQuery.data) {
		const error = versionQuery.error ?? archiveQuery.error;
		content = error ? <ErrorAlert error={error} /> : <Loader />;
	} else {
		const error =
			versionQuery.error ?? archiveQuery.error ?? versionsQuery.error;
		content = (
			<div className="flex flex-col gap-6">
				{Boolean(error) && <ErrorAlert error={error} />}
				<FoundationFilesEditor
					{...editorProps}
					key={versionQuery.data.id}
					initialFileTree={archiveQuery.data.fileTree}
					versionSelect={
						<div className="flex items-center gap-3">
							<FoundationVersionSelect
								organizationName={organizationName}
								foundationName={foundationName}
								selected={versionQuery.data}
								disabled={isDirty}
								onSelect={(version) =>
									setSearchParams({ version }, { replace: true })
								}
							/>
							{isDirty && (
								<span className="text-xs text-content-secondary">
									The version can't change while there are unsaved edits.
								</span>
							)}
						</div>
					}
					isFirstVersion={false}
					cancelLink={`${filesLink}?version=${versionQuery.data.name}`}
				/>
			</div>
		);
	}

	return (
		<RequirePermission isFeatureVisible={permissions.canUpdateFoundation}>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Edit files")}
			</title>
			{content}
			<UnsavedChangesDialog
				open={unsavedChanges.isOpen}
				onClose={unsavedChanges.onCancel}
				onConfirm={unsavedChanges.onConfirm}
			/>
		</RequirePermission>
	);
};

export default FoundationFilesEditPage;
