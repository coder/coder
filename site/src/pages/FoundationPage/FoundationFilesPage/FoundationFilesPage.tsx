import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	type BlockerFunction,
	Navigate,
	NavigationType,
	useSearchParams,
} from "react-router";
import { uploadFile } from "#/api/queries/files";
import {
	createFoundationVersion,
	foundationVersions,
} from "#/api/queries/foundations";
import type { Foundation, FoundationVersion } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { toast } from "#/components/Toaster/toast";
import { ApplyFoundationDialog } from "#/modules/foundations/ApplyFoundationDialog";
import {
	toastPlanError,
	useCreateFoundationBuild,
} from "#/modules/foundations/useCreateFoundationBuild";
import { linkToFoundation } from "#/modules/navigation";
import type { FoundationPermissions } from "#/modules/permissions/foundations";
import {
	getActivePath,
	setActivePath,
} from "#/modules/terraformFiles/activePath";
import { createArchiveFile } from "#/modules/terraformFiles/archive";
import { useArchiveFileTree } from "#/modules/terraformFiles/useArchiveFileTree";
import { useLeaveSiteWarning } from "#/modules/terraformFiles/useLeaveSiteWarning";
import { pageTitle } from "#/utils/page";
import { useFoundationLayoutContext } from "../FoundationLayout";
import {
	FoundationFilesPageView,
	FoundationVersionNotFound,
} from "./FoundationFilesPageView";

const versionSearchParam = "version";

/**
 * Whether a navigation leaves the unsaved changes behind: it leaves the page
 * or shows another version. Saving replaces the URL with the saved version,
 * which holds the changes.
 */
const discardsUnsavedChanges: BlockerFunction = ({
	currentLocation,
	nextLocation,
	historyAction,
}) =>
	nextLocation.pathname !== currentLocation.pathname ||
	(historyAction !== NavigationType.Replace &&
		new URLSearchParams(nextLocation.search).get(versionSearchParam) !==
			new URLSearchParams(currentLocation.search).get(versionSearchParam));

const FoundationFilesPage: React.FC = () => {
	const { foundation, organizationName, permissions } =
		useFoundationLayoutContext();
	const [searchParams] = useSearchParams();
	const versionsQuery = useQuery(foundationVersions(foundation.id));
	const versionName = searchParams.get(versionSearchParam);
	const versionsPath = `${linkToFoundation(organizationName, foundation.name)}/versions`;
	const [savedVersionId, setSavedVersionId] = useState<string>();

	const expectsVersion = Boolean(versionName || foundation.latest_version_id);
	const version = versionsQuery.data?.find((item) =>
		versionName
			? item.name === versionName
			: item.id === foundation.latest_version_id,
	);
	if (expectsVersion && !version) {
		if (versionsQuery.error) {
			return <ErrorAlert error={versionsQuery.error} />;
		}
		// A version saved elsewhere is missing from the cached list until the
		// list refetches.
		if (!versionsQuery.data || versionsQuery.isFetching) {
			return <Loader />;
		}
		return (
			<FoundationVersionNotFound
				versionName={versionName ?? undefined}
				versionsPath={versionsPath}
			/>
		);
	}
	if (version && !versionName) {
		// Naming the latest version in the URL keeps the editor on it when a
		// newer version is saved elsewhere.
		const params = new URLSearchParams(searchParams);
		params.set(versionSearchParam, version.name);
		return <Navigate to={{ search: params.toString() }} replace />;
	}

	return (
		<FoundationFilesEditor
			// Each version starts from its own files and no unsaved changes.
			key={version?.id}
			foundation={foundation}
			organizationName={organizationName}
			permissions={permissions}
			version={version}
			versionsPath={versionsPath}
			focusSaveButton={version !== undefined && version.id === savedVersionId}
			onSaveButtonFocused={() => setSavedVersionId(undefined)}
			onSaved={(saved) => setSavedVersionId(saved.id)}
		/>
	);
};

type FoundationFilesEditorProps = {
	foundation: Foundation;
	organizationName: string;
	permissions: FoundationPermissions;
	/** Undefined when the foundation has no versions yet. */
	version: FoundationVersion | undefined;
	versionsPath: string;
	/**
	 * Whether to focus Save because this editor replaced the one that saved
	 * its version. `onSaveButtonFocused` turns it off.
	 */
	focusSaveButton: boolean;
	onSaveButtonFocused: () => void;
	onSaved: (version: FoundationVersion) => void;
};

const FoundationFilesEditor: React.FC<FoundationFilesEditorProps> = ({
	foundation,
	organizationName,
	permissions,
	version,
	versionsPath,
	focusSaveButton,
	onSaveButtonFocused,
	onSaved,
}) => {
	const queryClient = useQueryClient();
	const [searchParams, setSearchParams] = useSearchParams();
	const archive = useArchiveFileTree(version?.file_id);
	// The first version starts from an empty tree.
	const fileTree = version ? archive.fileTree : (archive.fileTree ?? {});
	const [hasUnsavedChanges, setHasUnsavedChanges] = useState(false);
	const [isSaveDialogOpen, setIsSaveDialogOpen] = useState(false);
	const [isApplyDialogOpen, setIsApplyDialogOpen] = useState(false);
	const [saveError, setSaveError] = useState<unknown>();
	const uploadMutation = useMutation(uploadFile());
	const createVersionMutation = useMutation(
		createFoundationVersion(queryClient, foundation.id),
	);
	const planMutation = useCreateFoundationBuild(foundation, organizationName);

	useLeaveSiteWarning({
		enabled: hasUnsavedChanges,
		message: "You have unsaved changes. Are you sure you want to leave?",
		isLeaving: discardsUnsavedChanges,
	});

	const save = async (message: string) => {
		if (!fileTree) {
			return;
		}
		setSaveError(undefined);
		try {
			const file = await createArchiveFile(
				fileTree,
				archive.tarFile,
				"foundation.tar",
			);
			const uploaded = await uploadMutation.mutateAsync(file);
			// Awaited rather than given callbacks, because the first version
			// of a foundation replaces this editor before the save settles.
			const saved = await createVersionMutation.mutateAsync({
				file_id: uploaded.hash,
				message,
			});
			toast.success(`Saved version "${saved.name}".`);
			onSaved(saved);
			setSearchParams(
				(params) => {
					params.set(versionSearchParam, saved.name);
					return params;
				},
				{ replace: true },
			);
		} catch (error) {
			setSaveError(error);
			setIsSaveDialogOpen(false);
		}
	};

	return (
		<>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Files")}
			</title>
			<FoundationFilesPageView
				foundation={foundation}
				version={version}
				versionsPath={versionsPath}
				fileTree={fileTree}
				filesError={archive.error}
				onFileTreeChange={(updater) => {
					archive.setFileTree((current) => updater(current ?? {}));
					setHasUnsavedChanges(true);
				}}
				activePath={getActivePath(searchParams, fileTree ?? {})}
				onActivePathChange={(path) => {
					setSearchParams((params) => setActivePath(params, path));
				}}
				hasUnsavedChanges={hasUnsavedChanges}
				focusSaveButton={focusSaveButton}
				onSaveButtonFocused={onSaveButtonFocused}
				canEdit={permissions.updateFoundation}
				canPlan={permissions.updateFoundation}
				canApply={permissions.applyFoundation}
				isSaveDialogOpen={isSaveDialogOpen}
				onSaveDialogOpenChange={setIsSaveDialogOpen}
				isSaving={uploadMutation.isPending || createVersionMutation.isPending}
				saveError={saveError}
				onSave={(message) => {
					void save(message);
				}}
				isPlanning={planMutation.isPending}
				onPlan={() => {
					if (version) {
						planMutation.createBuild(
							{ action: "plan", version_id: version.id },
							{ onError: toastPlanError },
						);
					}
				}}
				onApply={() => setIsApplyDialogOpen(true)}
			/>
			{permissions.applyFoundation && version && (
				<ApplyFoundationDialog
					foundation={foundation}
					organizationName={organizationName}
					open={isApplyDialogOpen}
					onClose={() => setIsApplyDialogOpen(false)}
					versionId={version.id}
					canPlan={permissions.updateFoundation}
				/>
			)}
		</>
	);
};

export default FoundationFilesPage;
