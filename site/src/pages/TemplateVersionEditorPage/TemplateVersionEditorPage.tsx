import { useEffect, useState } from "react";
import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { useNavigate, useParams, useSearchParams } from "react-router";
import { API } from "#/api/api";
import { uploadFile } from "#/api/queries/files";
import { linkedFoundation } from "#/api/queries/foundations";
import {
	createTemplateVersion,
	resources,
	templateByName,
	templateByNameKey,
	templateVersionByName,
	templateVersionVariables,
} from "#/api/queries/templates";
import type {
	PatchTemplateVersionRequest,
	TemplateVersion,
} from "#/api/typesGenerated";
import { Loader } from "#/components/Loader/Loader";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import { useWatchVersionLogs } from "#/modules/templates/useWatchVersionLogs";
import {
	getActivePath,
	setActivePath,
} from "#/modules/terraformFiles/activePath";
import { createArchiveFile } from "#/modules/terraformFiles/archive";
import { useArchiveFileTree } from "#/modules/terraformFiles/useArchiveFileTree";
import { pageTitle } from "#/utils/page";
import { TemplateVersionEditor } from "./TemplateVersionEditor";

const TemplateVersionEditorPage: React.FC = () => {
	const getLink = useLinks();
	const queryClient = useQueryClient();
	const navigate = useNavigate();
	const {
		organization: organizationName = "default",
		template: templateName,
		version: versionName,
	} = useParams() as {
		organization?: string;
		template: string;
		version: string;
	};
	const [searchParams, setSearchParams] = useSearchParams();
	const templateQuery = useQuery(
		templateByName(organizationName, templateName),
	);
	const { experiments } = useDashboard();
	const { data: foundation } = useQuery(
		linkedFoundation(experiments, templateQuery.data?.foundation_id),
	);
	const templateVersionOptions = templateVersionByName(
		organizationName,
		templateName,
		versionName,
	);
	const activeTemplateVersionQuery = useQuery({
		...templateVersionOptions,
		placeholderData: keepPreviousData,
		refetchInterval({ state }) {
			return state.data?.job.status === "pending" ? 1_000 : false;
		},
	});
	const { data: activeTemplateVersion } = activeTemplateVersionQuery;
	const uploadFileMutation = useMutation(uploadFile());
	const createTemplateVersionMutation = useMutation(
		createTemplateVersion(organizationName),
	);
	const resourcesQuery = useQuery({
		...resources(activeTemplateVersion?.id ?? ""),
		enabled: activeTemplateVersion?.job.status === "succeeded",
	});
	const logs = useWatchVersionLogs(activeTemplateVersion, {
		onDone: activeTemplateVersionQuery.refetch,
	});
	const { fileTree, setFileTree, tarFile } = useArchiveFileTree(
		activeTemplateVersion?.job.file_id,
	);
	const {
		missingVariables,
		setIsMissingVariablesDialogOpen,
		isMissingVariablesDialogOpen,
	} = useMissingVariables(activeTemplateVersion);

	// Handle template publishing
	const [isPublishingDialogOpen, setIsPublishingDialogOpen] = useState(false);
	const publishVersionMutation = useMutation({
		mutationFn: publishVersion,
		onSuccess: async () => {
			await queryClient.invalidateQueries({
				queryKey: templateByNameKey(organizationName, templateName),
			});
		},
	});
	const [lastSuccessfulPublishedVersion, setLastSuccessfulPublishedVersion] =
		useState<TemplateVersion>();

	// File navigation
	const activePath = getActivePath(searchParams, fileTree || {});

	const onActivePathChange = (path: string | undefined) => {
		setSearchParams(setActivePath(searchParams, path));
	};

	const navigateToVersion = (version: TemplateVersion) => {
		const url = `${getLink(linkToTemplate(organizationName, templateName))}/versions/${
			version.name
		}/edit?${searchParams.toString()}`;
		return navigate(url, { replace: true });
	};

	const onBuildEnds = (newVersion: TemplateVersion) => {
		queryClient.setQueryData(templateVersionOptions.queryKey, newVersion);
		navigateToVersion(newVersion);
	};

	// Provisioner Tags
	const [provisionerTags, setProvisionerTags] = useState<
		Record<string, string>
	>({});
	useEffect(() => {
		if (activeTemplateVersion?.job.tags) {
			setProvisionerTags(activeTemplateVersion.job.tags);
		}
	}, [activeTemplateVersion?.job.tags]);

	return (
		<>
			<title>{pageTitle(templateName, "Template Editor")}</title>

			{!(templateQuery.data && activeTemplateVersion && fileTree) ? (
				<Loader fullscreen />
			) : (
				<TemplateVersionEditor
					activePath={activePath}
					onActivePathChange={onActivePathChange}
					template={templateQuery.data}
					foundation={foundation}
					templateVersion={activeTemplateVersion}
					fileTree={fileTree}
					onFileTreeChange={(updater) => {
						setFileTree((current) => (current ? updater(current) : current));
					}}
					onPreview={async (newFileTree) => {
						if (!tarFile) {
							return;
						}
						const newVersionFile = await createArchiveFile(
							newFileTree,
							tarFile,
							"template.tar",
						);
						const serverFile =
							await uploadFileMutation.mutateAsync(newVersionFile);
						const newVersion = await createTemplateVersionMutation.mutateAsync({
							provisioner: "terraform",
							storage_method: "file",
							tags: provisionerTags,
							template_id: templateQuery.data.id,
							file_id: serverFile.hash,
						});

						onBuildEnds(newVersion);
					}}
					onPublish={() => {
						setIsPublishingDialogOpen(true);
					}}
					onCancelPublish={() => {
						setIsPublishingDialogOpen(false);
					}}
					onConfirmPublish={async ({ isActiveVersion, ...data }) => {
						await publishVersionMutation.mutateAsync({
							isActiveVersion,
							data,
							version: activeTemplateVersion,
						});
						const publishedVersion = {
							...activeTemplateVersion,
							...data,
						};
						setIsPublishingDialogOpen(false);
						setLastSuccessfulPublishedVersion(publishedVersion);
						queryClient.setQueryData(
							templateVersionOptions.queryKey,
							publishedVersion,
						);
						navigateToVersion(publishedVersion);
					}}
					isAskingPublishParameters={isPublishingDialogOpen}
					isPublishing={publishVersionMutation.isPending}
					publishingError={publishVersionMutation.error}
					publishedVersion={lastSuccessfulPublishedVersion}
					createWorkspaceUrl={(() => {
						const params = new URLSearchParams();
						const publishedVersion = lastSuccessfulPublishedVersion;
						if (publishedVersion) {
							params.set("version", publishedVersion.id);
						}
						return `${getLink(
							linkToTemplate(organizationName, templateName),
						)}/workspace?${params.toString()}`;
					})()}
					isBuilding={
						createTemplateVersionMutation.isPending ||
						uploadFileMutation.isPending ||
						activeTemplateVersion.job.status === "running" ||
						activeTemplateVersion.job.status === "pending"
					}
					canPublish={
						activeTemplateVersion.job.status === "succeeded" &&
						templateQuery.data.active_version_id !== activeTemplateVersion.id
					}
					resources={resourcesQuery.data}
					buildLogs={logs}
					isPromptingMissingVariables={isMissingVariablesDialogOpen}
					missingVariables={missingVariables}
					onSubmitMissingVariableValues={async (values) => {
						if (!uploadFileMutation.data) {
							return;
						}
						const newVersion = await createTemplateVersionMutation.mutateAsync({
							provisioner: "terraform",
							storage_method: "file",
							tags: {},
							template_id: templateQuery.data.id,
							file_id: uploadFileMutation.data.hash,
							user_variable_values: values,
						});
						onBuildEnds(newVersion);
						setIsMissingVariablesDialogOpen(false);
					}}
					onCancelSubmitMissingVariableValues={() => {
						setIsMissingVariablesDialogOpen(false);
					}}
					provisionerTags={provisionerTags}
					onUpdateProvisionerTags={(tags) => {
						setProvisionerTags(tags);
					}}
				/>
			)}
		</>
	);
};

const useMissingVariables = (templateVersion: TemplateVersion | undefined) => {
	const isRequiringVariables =
		templateVersion?.job.error_code === "REQUIRED_TEMPLATE_VARIABLES";
	const { data: variables } = useQuery({
		...templateVersionVariables(templateVersion?.id ?? ""),
		enabled: isRequiringVariables,
	});
	const [isMissingVariablesDialogOpen, setIsMissingVariablesDialogOpen] =
		useState(false);

	useEffect(() => {
		if (isRequiringVariables) {
			setIsMissingVariablesDialogOpen(true);
		}
	}, [isRequiringVariables]);

	return {
		missingVariables: isRequiringVariables ? variables : undefined,
		isMissingVariablesDialogOpen,
		setIsMissingVariablesDialogOpen,
	};
};

const publishVersion = async (options: {
	version: TemplateVersion;
	data: PatchTemplateVersionRequest;
	isActiveVersion: boolean;
}) => {
	const { version, data, isActiveVersion } = options;
	const haveChanges =
		data.name !== version.name || data.message !== version.message;
	const publishActions: Promise<unknown>[] = [];

	if (haveChanges) {
		publishActions.push(API.patchTemplateVersion(version.id, data));
	}

	if (version.template_id && isActiveVersion) {
		publishActions.push(
			API.updateActiveTemplateVersion(version.template_id, {
				id: version.id,
			}),
		);
	}

	return Promise.all(publishActions);
};

export default TemplateVersionEditorPage;
