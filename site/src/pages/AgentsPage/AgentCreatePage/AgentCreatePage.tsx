import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	Link as RouterLink,
	useLocation,
	useNavigate,
	useOutletContext,
	useParams,
	useSearchParams,
} from "react-router";
import { getErrorMessage, isApiError } from "#/api/errors";
import { chatProjectSkillsKey } from "#/api/queries/chatProjectSkills";
import { chatProject } from "#/api/queries/chatProjects";
import {
	archiveChat,
	createChat,
	createChatMessageByChatId,
} from "#/api/queries/chats";
import {
	workspaceBuildById,
	workspaceBuildLogs,
} from "#/api/queries/workspaceBuilds";
import { workspaces } from "#/api/queries/workspaces";
import type * as TypesGen from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { Loader } from "#/components/Loader/Loader";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import { useWebpushNotifications } from "#/contexts/useWebpushNotifications";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useAIGatewayEnabled } from "#/hooks/useEmbeddedMetadata";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { debugWorkspaceBuildSearchParam } from "#/modules/workspaces/workspaceBuildDebugLink";
import { mobileViewportMediaQuery } from "#/utils/mobile";
import { isUUID } from "#/utils/uuid";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import {
	AgentCreateForm,
	type AgentCreatePrefill,
	type CreateChatOptions,
} from "../components/AgentCreateForm";
import { AgentCreateFormFrame } from "../components/AgentCreateFormFrame";
import { AgentPageHeader } from "../components/AgentPageHeader";
import { ChimeButton } from "../components/ChimeButton";
import { ProjectPage } from "../components/ProjectPage/ProjectPage";
import { WebPushButton } from "../components/WebPushButton";
import { isAbortError } from "../utils/chatAttachments";
import {
	buildChatInputContent,
	toWorkspaceFileReferencePart,
} from "../utils/chatInputContent";
import { getChimeEnabled, setChimeEnabled } from "../utils/chime";
import { hasHighlightComposerState } from "../utils/composerHighlight";
import { type DeepLinkState, readDeepLinkState } from "../utils/deepLinkState";
import {
	buildAgentChatPath,
	buildAgentProjectPath,
	hasNewChatComposerIntent,
	newChatSearchParam,
	promptSearchParam,
} from "../utils/navigation";
import {
	debugWorkspaceBuildLogsFileName,
	debugWorkspaceBuildPrompt,
	formatWorkspaceBuildLogsForDebug,
} from "../utils/workspaceBuildDebug";

type DebugWorkspaceBuildAlertProps = {
	error: unknown;
	build: TypesGen.WorkspaceBuild | undefined;
};

const DebugWorkspaceBuildAlert: React.FC<DebugWorkspaceBuildAlertProps> = ({
	error,
	build,
}) => {
	const alert = error ? (
		<Alert severity="error" prominent>
			<AlertTitle>Could not load the workspace build or its logs</AlertTitle>
			<AlertDescription>
				{getErrorMessage(error, "The request failed.")}
			</AlertDescription>
		</Alert>
	) : build && build.job.status !== "failed" ? (
		<Alert severity="info">
			<AlertTitle>Nothing to debug</AlertTitle>
			<AlertDescription>
				Build #{build.build_number} of workspace {build.workspace_owner_name}/
				{build.workspace_name} has not failed (status: {build.job.status}).
			</AlertDescription>
		</Alert>
	) : null;
	return alert ? (
		<div className="mx-auto w-full max-w-3xl px-4 pt-4">{alert}</div>
	) : null;
};

const isConflictError = (error: unknown) =>
	isApiError(error) && error.response.status === 409;

const useNewChatComposerState = () => {
	const location = useLocation();
	const isMobile = useMediaQuery(mobileViewportMediaQuery);
	// The highlight state persists on its history entry, so only a location
	// key that differs from the one at mount is a fresh New chat click.
	// Mounting on that entry (a reload, or Back to it) must not replay it.
	const [mountLocationKey] = useState(location.key);
	const isNewChatComposerScreen = hasNewChatComposerIntent(
		location.search,
		location.state,
	);
	const shouldHighlight =
		(isMobile && isNewChatComposerScreen) ||
		(hasHighlightComposerState(location.state) &&
			location.key !== mountLocationKey);
	return {
		isNewChatComposerScreen,
		isMobileNewChatScreen: isMobile && isNewChatComposerScreen,
		composerHighlightKey: shouldHighlight ? location.key : undefined,
	};
};

const getFormRemountKey = ({
	debugPrefillKey,
	linkPrompt,
	isNewChatComposerScreen,
}: {
	debugPrefillKey: string | undefined;
	linkPrompt: string | undefined;
	isNewChatComposerScreen: boolean;
}): string => {
	if (debugPrefillKey !== undefined) {
		return debugPrefillKey;
	}
	if (linkPrompt !== undefined) {
		return `prompt:${linkPrompt}`;
	}
	return isNewChatComposerScreen ? "new" : "draft";
};

const withoutNewChatParam = (search: string): string => {
	const searchParams = new URLSearchParams(search);
	searchParams.delete(newChatSearchParam);
	return searchParams.toString();
};

type ProjectMobileHeaderOptions = {
	projectId: string | undefined;
	project: TypesGen.ChatProject | undefined;
	isMobileNewChatScreen: boolean;
	forwardedSearch: string;
};

const getProjectMobileHeader = ({
	projectId,
	project,
	isMobileNewChatScreen,
	forwardedSearch,
}: ProjectMobileHeaderOptions): Pick<
	React.ComponentProps<typeof AgentPageHeader>,
	"mobileBack" | "mobileTitle" | "hideMobileActions"
> => {
	if (projectId === undefined) {
		return {};
	}
	// The layout hides the chat list on project routes on mobile, so the
	// loading, error and not-found states need the way back too.
	const isProjectPage = project !== undefined && !isMobileNewChatScreen;
	return {
		mobileBack: {
			to:
				project && isMobileNewChatScreen
					? {
							pathname: buildAgentProjectPath({ projectId }),
							search: withoutNewChatParam(forwardedSearch),
						}
					: { pathname: "/agents", search: forwardedSearch },
			label: "Back",
			alignWithChatTopBar: true,
		},
		// The project page puts its own title and actions menu in this row.
		mobileTitle: isProjectPage ? undefined : (project?.name ?? "Project"),
		hideMobileActions: true,
	};
};

type ProjectContentProps = {
	project: TypesGen.ChatProject;
	isMobileNewChatScreen: boolean;
	children: React.ReactNode;
};

/** Shows the project page, or only its composer on mobile after New. */
const ProjectContent: React.FC<ProjectContentProps> = ({
	project,
	isMobileNewChatScreen,
	children,
}) => {
	const { onStartNewChat, onNewChatPointerActivation } =
		useOutletContext<AgentsPageOutletContext | undefined>() ?? {};
	if (isMobileNewChatScreen) {
		return (
			<AgentCreateFormFrame isProjectPage isNewChatComposerScreen>
				{children}
			</AgentCreateFormFrame>
		);
	}
	return (
		<ProjectPage
			project={project}
			onNewChat={onStartNewChat ? () => onStartNewChat(project.id) : undefined}
			onNewChatPointerActivation={onNewChatPointerActivation}
		>
			{children}
		</ProjectPage>
	);
};

const AgentCreatePage: React.FC = () => {
	const { projectId } = useParams<{ projectId?: string }>();
	// Remount per project so the create mutation's pending and error state do
	// not carry over. A create still in flight opens its chat on success, as
	// from /agents; if it fails after the page unmounts, its error and the
	// typed message are lost.
	return <AgentCreatePageContent key={projectId} projectId={projectId} />;
};

type AgentCreatePageContentProps = {
	readonly projectId: string | undefined;
};

const AgentCreatePageContent: React.FC<AgentCreatePageContentProps> = ({
	projectId,
}) => {
	const queryClient = useQueryClient();
	const location = useLocation();
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const { permissions } = useAuthenticated();
	const { experiments } = useDashboard();
	const projectQuery = useQuery({
		...chatProject(projectId),
		enabled: projectId !== undefined,
	});
	const project = projectQuery.data ?? undefined;
	// null also covers a project that exists but is not in this user's list.
	// A cached list can predate the project, so wait for the refetch.
	const isProjectMissing =
		projectId !== undefined &&
		projectQuery.data === null &&
		projectQuery.isFetchedAfterMount &&
		!projectQuery.error;
	// A failed background refetch keeps the cached project usable.
	const projectLookupError =
		projectId !== undefined && !project && projectQuery.error
			? projectQuery.error
			: undefined;
	const aiGatewayDisabled = !useAIGatewayEnabled();
	const workspacesQuery = useQuery(workspaces({ q: "owner:me", limit: 0 }));
	const createMutation = useMutation(createChat(queryClient));
	const sendFirstMessageMutation = useMutation(
		createChatMessageByChatId(queryClient),
	);
	const archiveMutation = useMutation(archiveChat(queryClient));
	// Cleanup for a shell chat whose deferred uploads or first message
	// failed. The primary failure is already toasted by the caller, so
	// this only adds the cleanup outcome.
	const archiveUnusedChat = (chatId: string) => {
		archiveMutation.mutate(chatId, {
			onError: (error) => {
				toast.error(
					getErrorMessage(error, "Failed to clean up the unused chat."),
				);
			},
		});
	};
	// Resolves true when the chat already holds the first message. A
	// failed send can still commit server-side; the chat then left the
	// idle state and archiving it returns 409.
	const archiveChatAfterFailedSend = async (chatId: string) => {
		try {
			await archiveMutation.mutateAsync(chatId);
		} catch (error) {
			if (isConflictError(error)) {
				return true;
			}
			toast.error(
				getErrorMessage(error, "Failed to clean up the unused chat."),
			);
		}
		return false;
	};
	const webPush = useWebpushNotifications();
	const [chimeEnabled, setChimeEnabledState] = useState(getChimeEnabled);

	const {
		isNewChatComposerScreen,
		isMobileNewChatScreen,
		composerHighlightKey,
	} = useNewChatComposerState();

	const linkState = readDeepLinkState(location.state);
	const debugLinkParam = searchParams.get(debugWorkspaceBuildSearchParam);
	const debugLinkValue = debugLinkParam ?? linkState.debugWorkspaceBuildId;
	const debugBuildId =
		debugLinkValue !== undefined &&
		isUUID(debugLinkValue) &&
		experiments.includes("enable-ai-workspace-debug")
			? debugLinkValue
			: null;
	const promptParam = searchParams.get(promptSearchParam);
	const promptValue = promptParam ?? linkState.prompt;
	// The debug link wins when both are present.
	const linkPrompt =
		debugBuildId === null && promptValue?.trim() ? promptValue : undefined;
	// Navigations from this page forward this, not location.search: the
	// router commits the replace below in a transition, so the user can act
	// while location.search still holds the link parameters.
	const forwardedSearchParams = new URLSearchParams(searchParams);
	forwardedSearchParams.delete(debugWorkspaceBuildSearchParam);
	forwardedSearchParams.delete(promptSearchParam);
	const forwardedSearch = forwardedSearchParams.toString();
	// One navigation removes both parameters: separate navigations would each
	// rebuild the URL from the same snapshot and restore the other parameter.
	useEffect(() => {
		if (debugLinkParam === null && promptParam === null) {
			return;
		}
		const state: DeepLinkState | undefined =
			debugBuildId !== null
				? { debugWorkspaceBuildId: debugBuildId }
				: linkPrompt !== undefined
					? { prompt: linkPrompt }
					: undefined;
		navigate(
			{ pathname: location.pathname, search: forwardedSearch },
			{ replace: true, state },
		);
	}, [
		debugLinkParam,
		promptParam,
		debugBuildId,
		linkPrompt,
		location.pathname,
		navigate,
		forwardedSearch,
	]);
	const debugBuildQuery = useQuery({
		...workspaceBuildById(debugBuildId ?? ""),
		enabled: debugBuildId !== null,
		// A reconnect refetch after a load error would replace the composer the
		// user may already be using with the prefilled form.
		refetchOnReconnect: false,
	});
	const debugBuild = debugBuildQuery.data;
	const debugBuildFailed = debugBuild?.job.status === "failed";
	const debugBuildLogsQuery = useQuery({
		...workspaceBuildLogs(debugBuildId ?? ""),
		// The logs query never refetches, so fetch only once the build has failed.
		enabled: debugBuildFailed,
	});
	const prefillError = debugBuildQuery.error ?? debugBuildLogsQuery.error;
	const debugPrefill: AgentCreatePrefill | undefined =
		debugBuild && debugBuildFailed && debugBuildLogsQuery.data
			? {
					message: debugWorkspaceBuildPrompt(debugBuild),
					attachment: {
						name: debugWorkspaceBuildLogsFileName(debugBuild),
						text: formatWorkspaceBuildLogsForDebug(
							debugBuild,
							debugBuildLogsQuery.data,
						),
					},
				}
			: undefined;
	const prefill: AgentCreatePrefill | undefined =
		debugPrefill ??
		(linkPrompt
			? {
					message: linkPrompt,
					warning:
						"Use caution before running this prompt. Malicious content could trick Coder Agents into attempting harmful actions or sharing your data.",
				}
			: undefined);
	// Hold the form until the prefill is ready: AgentCreateForm reads message
	// and attachment only on mount.
	const isPrefillLoading =
		debugBuildId !== null &&
		prefillError === null &&
		(debugBuild === undefined ||
			(debugBuildFailed && debugBuildLogsQuery.data === undefined));
	const handleCreateChat = async (options: CreateChatOptions) => {
		try {
			await createChatAndNavigate(options);
		} catch (error) {
			// The request may have invoked a project skill removed elsewhere.
			if (options.projectId) {
				void queryClient.invalidateQueries({
					queryKey: chatProjectSkillsKey(options.projectId),
				});
			}
			throw error;
		}
	};

	const createChatAndNavigate = async ({
		message,
		composerParts,
		fileIDs,
		workspaceId,
		model,
		reasoningEffort,
		mcpServerIds,
		organizationId,
		projectId: formProjectId,
		planMode,
		uploadWorkspaceFiles,
	}: CreateChatOptions) => {
		const content = buildChatInputContent({ message, composerParts }).content;
		if (fileIDs) {
			for (const fileID of fileIDs) {
				content.push({ type: "file", file_id: fileID });
			}
		}
		const createRequest: TypesGen.CreateChatRequest = {
			organization_id: organizationId,
			// Workspace files need the chat ID to upload, so the chat is
			// created idle without content and the first message follows
			// after the uploads land.
			content: uploadWorkspaceFiles ? [] : content,
			workspace_id: workspaceId,
			mcp_server_ids:
				mcpServerIds && mcpServerIds.length > 0 ? mcpServerIds : undefined,
			plan_mode: planMode === "plan" ? "plan" : undefined,
			client_type: "ui",
			...(model ? { model_config_id: model } : {}),
			...(reasoningEffort ? { reasoning_effort: reasoningEffort } : {}),
			...(formProjectId ? { project_id: formProjectId } : {}),
		};
		const createdChat = await createMutation.mutateAsync(createRequest);

		if (uploadWorkspaceFiles) {
			let uploaded: Awaited<ReturnType<typeof uploadWorkspaceFiles>>;
			try {
				uploaded = await uploadWorkspaceFiles(createdChat.id);
			} catch (error) {
				// The empty chat never started generating, so archiving it
				// right away is the cleanup path; retry creates a fresh one.
				archiveUnusedChat(createdChat.id);
				if (!isAbortError(error)) {
					toast.error(
						getErrorMessage(error, "Failed to upload files to the workspace."),
					);
				}
				throw error;
			}
			const failedCount = uploaded.filter(
				(upload) => upload.status !== "uploaded" || !upload.response,
			).length;
			if (failedCount > 0) {
				archiveUnusedChat(createdChat.id);
				toast.error(
					`${failedCount} file${failedCount > 1 ? "s" : ""} failed to upload to the workspace. Remove or retry the failed files, then send again.`,
				);
				throw new Error("workspace file upload failed");
			}
			for (const upload of uploaded) {
				if (!upload.response) {
					continue;
				}
				content.push(
					toWorkspaceFileReferencePart({
						path: upload.response.path,
						name: upload.response.name,
						size: upload.response.size,
						mediaType: upload.response.media_type,
						workspaceId: upload.response.workspace_id,
					}),
				);
			}
			// All entries removed mid-upload leaves nothing to say; the
			// idle chat behaves like a plain empty create.
			if (content.length > 0) {
				// Built outside the try block: React Compiler does not
				// support value blocks inside try/catch.
				const firstMessageReq: TypesGen.CreateChatMessageRequest = {
					content,
					mcp_server_ids:
						mcpServerIds && mcpServerIds.length > 0 ? mcpServerIds : undefined,
					plan_mode: planMode === "plan" ? "plan" : undefined,
					...(model ? { model_config_id: model } : {}),
					...(reasoningEffort ? { reasoning_effort: reasoningEffort } : {}),
				};
				const firstMessage = {
					chatId: createdChat.id,
					req: firstMessageReq,
				};
				let sendFailed = false;
				let sendError: unknown;
				try {
					await sendFirstMessageMutation.mutateAsync(firstMessage);
				} catch (error) {
					sendFailed = true;
					sendError = error;
				}
				// Without the message the fresh chat is an empty shell, so
				// archive it and stay on the composer with the draft intact;
				// a retry re-creates the chat and re-uploads.
				if (sendFailed && !(await archiveChatAfterFailedSend(createdChat.id))) {
					toast.error(
						getErrorMessage(sendError, "Failed to send the message."),
					);
					throw sendError;
				}
			}
		}

		navigate({
			pathname: buildAgentChatPath({ chatId: createdChat.id }),
			search: withoutNewChatParam(forwardedSearch),
		});
	};

	const toggleChime = () => {
		const next = !chimeEnabled;
		setChimeEnabledState(next);
		setChimeEnabled(next);
	};

	const toggleNotifications = async () => {
		try {
			if (webPush.subscribed) {
				await webPush.unsubscribe();
			} else {
				await webPush.subscribe();
			}
		} catch (error) {
			const action = webPush.subscribed ? "disable" : "enable";
			toast.error(getErrorMessage(error, `Failed to ${action} notifications.`));
		}
	};

	const form = (
		<AgentCreateForm
			fillWidth={project !== undefined}
			key={getFormRemountKey({
				debugPrefillKey: debugPrefill ? (debugBuildId ?? "debug") : undefined,
				linkPrompt,
				isNewChatComposerScreen,
			})}
			project={project}
			onCreateChat={handleCreateChat}
			isCreating={createMutation.isPending}
			createError={createMutation.error}
			canCreateChat={permissions.createChat}
			canConfigureAgentSetup={permissions.editDeploymentConfig}
			aiGatewayDisabled={aiGatewayDisabled}
			workspaceCount={workspacesQuery.data?.count}
			// Chats can't use a workspace whose template the user can't read.
			workspaceOptions={(workspacesQuery.data?.workspaces ?? []).filter(
				(w) => w.template_loaded,
			)}
			workspacesError={workspacesQuery.error}
			isWorkspacesLoading={workspacesQuery.isLoading}
			prefill={prefill}
			highlightKey={composerHighlightKey}
		/>
	);

	return (
		<>
			<AgentPageHeader
				{...getProjectMobileHeader({
					projectId,
					project,
					isMobileNewChatScreen,
					forwardedSearch,
				})}
				floating={project !== undefined}
			>
				<ChimeButton enabled={chimeEnabled} onToggle={toggleChime} />
				<WebPushButton webPush={webPush} onToggle={toggleNotifications} />
			</AgentPageHeader>
			<DebugWorkspaceBuildAlert error={prefillError} build={debugBuild} />
			{isProjectMissing ? (
				<div className="flex flex-1 flex-col items-center justify-center gap-2 px-6 text-center text-content-secondary">
					<p className="m-0">Project not found</p>
					<Link asChild showExternalIcon={false}>
						<RouterLink to="/agents">Start a new chat</RouterLink>
					</Link>
				</div>
			) : projectLookupError ? (
				<Alert
					severity="error"
					prominent
					className="mx-auto mt-4 w-full max-w-3xl"
					actions={
						<Button
							size="sm"
							variant="outline"
							disabled={projectQuery.isFetching}
							onClick={() => void projectQuery.refetch()}
						>
							<Spinner loading={projectQuery.isFetching} />
							Retry
						</Button>
					}
				>
					<AlertTitle>Failed to load project</AlertTitle>
					<AlertDescription>
						{getErrorMessage(
							projectLookupError,
							"The project could not be loaded.",
						)}
					</AlertDescription>
				</Alert>
			) : projectId !== undefined && !project ? (
				// Without the project, the form would show the plain composer and
				// the user's own organization.
				<Loader className="flex-1" label="Loading project" />
			) : isPrefillLoading ? (
				<Loader className="flex-1" label="Loading workspace build logs" />
			) : project ? (
				<ProjectContent
					project={project}
					isMobileNewChatScreen={isMobileNewChatScreen}
				>
					{form}
				</ProjectContent>
			) : (
				<AgentCreateFormFrame
					isProjectPage={projectId !== undefined}
					isNewChatComposerScreen={isNewChatComposerScreen}
				>
					{form}
				</AgentCreateFormFrame>
			)}
		</>
	);
};

export default AgentCreatePage;
