import { useEffect, useRef, useState } from "react";
import {
	mutationOptions,
	type QueryClient,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { useOutletContext, useParams } from "react-router";
import type { UrlTransform } from "streamdown";
import { getErrorMessage, getErrorStatus, isApiError } from "#/api/errors";
import { chatProviderConfigs } from "#/api/queries/aiProviders";
import {
	chatProjectSkills,
	chatProjectSkillsKey,
	chatProjectUsability,
	usableChatProjectSkills,
} from "#/api/queries/chatProjectSkills";
import { chatProject } from "#/api/queries/chatProjects";
import {
	chatModels,
	clearChat,
	compactChat,
	createChatMessage,
	deleteChatQueuedMessage,
	editChatMessage,
	editChatQueuedMessage,
	getOpenChatPollInterval,
	interruptChat,
	invalidateChatEntity,
	mcpServerConfigs,
	openChat,
	patchChatEntity,
	promoteChatQueuedMessage,
	updateChatPlanMode,
	updateChatWorkspace,
	updateInfiniteChatsCache,
	userChatDebugLogging,
} from "#/api/queries/chats";
import {
	organizationSkillPreferences,
	organizationSkills,
} from "#/api/queries/organizationSkills";
import { userSkills } from "#/api/queries/userSkills";
import { preferenceSettings } from "#/api/queries/users";
import { workspaceById, workspaceByIdKey } from "#/api/queries/workspaces";
import type * as TypesGen from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { useProxy } from "#/contexts/ProxyContext";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useAIGatewayEnabled } from "#/hooks/useEmbeddedMetadata";
import {
	getDefaultOrganizationName,
	useDashboard,
} from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import { rewriteLocalhostURL } from "#/utils/portForward";
import {
	MessageScroller,
	useMessageScrollerContext,
} from "#/vendor/message-scroller";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import type { ChatMessageInputRef } from "../components/AgentChatInput";
import {
	type ChatDetailError,
	getPersistedDetailError,
	isChatHookDeniedResponse,
	isChatHookDispatchFailedResponse,
} from "../components/ChatConversation/chatError";
import { getWorkspaceAgent } from "../components/ChatConversation/chatHelpers";
import {
	type ChatStore,
	selectChatStatus,
	selectHasMoreMessages,
	selectMessagesByID,
	selectQueuedMessages,
	useChatSelector,
	useChatStore,
} from "../components/ChatConversation/chatStore";
import { queuedPromptKey } from "../components/ChatConversation/messageHelpers";
import { submitChatTurn } from "../components/ChatConversation/submitChatTurn";
import { useChatToolInvalidations } from "../components/ChatConversation/useChatToolInvalidations";
import { useWorkspaceWatch } from "../components/ChatConversation/useWorkspaceWatch";
import { isChatAgentBindingUnresolved } from "../components/ChatConversation/watchedWorkspace";
import { workspaceSkillsFromChat } from "../components/ChatPageContent";
import { getModelSelectorHelp } from "../components/ModelSelectorHelp";
import { useAgentChatPanelPreference } from "../components/RightPanel/useAgentChatPanelPreference";
import {
	type SendChatTurnOptions,
	useConversationEditingState,
} from "../hooks/useConversationEditingState";
import { useGitWatcher } from "../hooks/useGitWatcher";
import {
	type ComposerMode,
	useQueuedMessageEdit,
} from "../hooks/useQueuedMessageEdit";
import {
	draftInputStorageKeyPrefix,
	parseStoredDraft,
} from "../utils/draftStorage";
import {
	getDefaultMCPSelection,
	getSavedMCPSelection,
	saveMCPSelection,
} from "../utils/mcpSelection";
import {
	countConfiguredProviderConfigs,
	getModelSelectorPlaceholder,
	getUnsupportedProviderNames,
	getUsableDefaultModelIDForOrganization,
	hasUserFixableProviders,
	isUnavailableHistoricalModelID,
	resolveModelOptionId,
	resolveModelSelector,
} from "../utils/modelOptions";
import { resolveReasoningEffort } from "../utils/reasoningEffort";
import { activeOrganizationSkills } from "../utils/skills";
import { AgentChatPageErrorView } from "./AgentChatPageErrorView";
import {
	AgentChatPageLoadingView,
	AgentChatPageNotFoundView,
	AgentChatPageView,
} from "./AgentChatPageView";

const AGENT_BINDING_REPAIR_POLL_MS = 30_000;

const reportQueuedEditError = async (
	request: () => Promise<unknown>,
	failureMessage: string,
) => {
	try {
		await request();
	} catch (error) {
		toast.error(
			getErrorStatus(error) === 404
				? "Queued message was already sent or removed."
				: getErrorMessage(error, failureMessage),
		);
		throw error;
	}
};

const chatCompactionOptions = (
	queryClient: QueryClient,
	chatId: string,
	store: ChatStore,
) => {
	const options = compactChat(queryClient, chatId);
	return mutationOptions({
		...options,
		onMutate: (_source: "button" | "command") =>
			store.getSnapshot().clientError,
		onSuccess: (_chat, _source, previousError) => {
			options.onSuccess();
			// A different request may have failed while compaction was in flight.
			if (store.getSnapshot().clientError === previousError) {
				store.clearClientError();
			}
		},
		onError: (error) =>
			toast.error(getErrorMessage(error, "Failed to compact chat.")),
	});
};

const AgentChatPage: React.FC = () => {
	const { agentId } = useParams() as { agentId: string };
	const {
		chatErrorReasons,
		setChatErrorReason,
		clearChatErrorReason,
		onChatReady,
	} = useOutletContext<AgentsPageOutletContext>();
	const queryClient = useQueryClient();
	const { permissions, user: currentUser } = useAuthenticated();
	const { organizations, experiments } = useDashboard();
	const organizationName = getDefaultOrganizationName(organizations);
	const [selectedModel, setSelectedModel] = useState("");
	const [selectedReasoningEffort, setSelectedReasoningEffort] = useState("");
	const isEditReasoningEffortDirtyRef = useRef(false);
	const isEditModelDirtyRef = useRef(false);
	const chatInputRef = useRef<ChatMessageInputRef | null>(null);
	const inputValueRef = useRef(
		parseStoredDraft(
			localStorage.getItem(`${draftInputStorageKeyPrefix}${agentId}`),
		).text,
	);

	const { showSidebarPanel, handleSetShowSidebarPanel } =
		useAgentChatPanelPreference();

	const chatQuery = useQuery({
		...openChat(agentId),
		// Poll while the chat runs (this override replaces openChat's
		// interval, and queued_for_capacity depends on the poll) or while
		// the binding is unresolved: repair happens on chat reads and watch
		// events cannot be relied on for retries because an idle workspace
		// publishes none.
		refetchInterval: ({ state }) => {
			const openPollMs = getOpenChatPollInterval(state.data);
			if (openPollMs !== false) {
				return openPollMs;
			}
			const workspaceId = state.data?.workspace_id;
			const workspace = workspaceId
				? queryClient.getQueryData<TypesGen.Workspace>(
						workspaceByIdKey(workspaceId),
					)
				: undefined;
			return isChatAgentBindingUnresolved(workspace, state.data?.agent_id)
				? AGENT_BINDING_REPAIR_POLL_MS
				: false;
		},
		refetchIntervalInBackground: false,
	});
	const chatOrganizationId = chatQuery.data?.organization_id ?? "";
	const workspaceId = chatQuery.data?.workspace_id;
	const chatAgentId = chatQuery.data?.agent_id;
	const workspaceQuery = useQuery({
		...workspaceById(workspaceId ?? ""),
		enabled: Boolean(workspaceId),
	});
	const workspace = workspaceQuery.data;

	const modelsQuery = useQuery(chatModels(chatOrganizationId));
	const models = modelsQuery.data?.models ?? [];
	const chatProviderConfigsQuery = useQuery({
		...chatProviderConfigs(),
		enabled: permissions.editDeploymentConfig,
	});
	const userDebugLoggingQuery = useQuery(userChatDebugLogging());
	// The timeline folds steps by preference, so a cold load waits for it here
	// rather than painting rows unfolded and then collapsing them.
	const preferencesQuery = useQuery(preferenceSettings());
	const mcpServersQuery = useQuery({
		...mcpServerConfigs(chatOrganizationId),
		enabled: Boolean(chatOrganizationId),
	});
	const isDefaultChatOrganization = organizations.some(
		(organization) =>
			organization.id === chatOrganizationId && organization.is_default,
	);
	const desktopEnabled = experiments.includes("chat-virtual-desktop");
	const debugLoggingEnabled = Boolean(
		userDebugLoggingQuery.data?.debug_logging_enabled,
	);

	// MCP server selection state.
	const mcpServers = mcpServersQuery.data ?? [];
	const [selectedMCPServerIds, setSelectedMCPServerIds] = useState<
		string[] | null
	>(null);

	const handleMCPSelectionChange = (ids: string[]) => {
		setSelectedMCPServerIds(ids);
		if (chatOrganizationId) {
			saveMCPSelection(chatOrganizationId, ids, mcpServers);
		}
	};

	const {
		options: modelOptions,
		isModelCatalogLoading,
		modelCatalog,
		hasConfiguredModels,
	} = resolveModelSelector(chatOrganizationId, modelsQuery);
	const isModelDataPending = chatOrganizationId === "" || isModelCatalogLoading;
	const providerCount =
		permissions.editDeploymentConfig &&
		chatProviderConfigsQuery.data &&
		modelsQuery.data
			? countConfiguredProviderConfigs(
					chatProviderConfigsQuery.data,
					modelsQuery.data,
				)
			: undefined;
	const modelCount = modelsQuery.data ? modelOptions.length : undefined;
	const unsupportedProviderNames = getUnsupportedProviderNames(
		modelsQuery.data,
	);

	useWorkspaceWatch({
		workspaceId,
		agentId,
		chatAgentId,
	});
	const workspaceAgent = getWorkspaceAgent(workspace, chatAgentId);
	const { proxy } = useProxy();

	const chat = chatQuery.data;
	const isArchived = Boolean(chat?.archived);
	const isViewerNotOwner =
		chat !== undefined && currentUser.id !== chat.owner_id;
	const planModeEnabled = chat?.plan_mode === "plan";

	// Initialize MCP selection from chat record or defaults.
	const effectiveMCPServerIds = (() => {
		if (selectedMCPServerIds !== null) {
			return selectedMCPServerIds;
		}
		// If the chat has MCP server IDs recorded (even empty, meaning
		// the user deliberately opted out), use those.
		if (chat?.mcp_server_ids) {
			return chat.mcp_server_ids;
		}
		const saved = chatOrganizationId
			? getSavedMCPSelection(
					chatOrganizationId,
					mcpServers,
					isDefaultChatOrganization,
				)
			: null;
		if (saved !== null) {
			return saved;
		}
		// Otherwise, compute defaults from server availability.
		return getDefaultMCPSelection(mcpServers);
	})();

	const chatLastModelConfigID = chat?.last_model_config_id;

	// Destructure mutation results directly so the React Compiler
	// tracks stable primitives/functions instead of the whole result
	// object (TanStack Query v5 recreates it every render via object
	// spread). Keeping no intermediate variable prevents future code
	// from accidentally closing over the unstable object.
	const { isPending: isSendPending, mutateAsync: sendMessage } = useMutation(
		createChatMessage(queryClient, agentId),
	);
	const { isPending: isEditPending, mutateAsync: editMessage } = useMutation(
		editChatMessage(queryClient, agentId),
	);
	const { isPending: isInterruptPending, mutateAsync: interrupt } = useMutation(
		interruptChat(queryClient, agentId),
	);
	const { isPending: isClearPending, mutateAsync: clearChatContext } =
		useMutation(clearChat(queryClient, agentId));

	const personalSkillsQuery = useQuery({
		...userSkills(),
		staleTime: 60_000,
	});
	const organizationSkillsQuery = useQuery({
		...organizationSkills(chatOrganizationId),
		enabled: Boolean(chatOrganizationId),
		staleTime: 60_000,
	});
	const organizationSkillPreferencesQuery = useQuery({
		...organizationSkillPreferences(chatOrganizationId),
		enabled: Boolean(chatOrganizationId),
		staleTime: 60_000,
	});
	const chatProjectId = chatQuery.data?.project_id;
	const hasChatProject = Boolean(chatOrganizationId && chatProjectId);
	const projectSkillsQuery = useQuery({
		...chatProjectSkills(chatOrganizationId, chatProjectId ?? ""),
		enabled: hasChatProject,
		staleTime: 60_000,
	});
	const chatProjectQuery = useQuery({
		...chatProject(chatProjectId),
		enabled: hasChatProject,
	});
	const projectUsability = chatProjectUsability(
		chatProjectQuery,
		projectSkillsQuery.error,
	);
	const chatWorkspaceSkills = workspaceSkillsFromChat(chatQuery.data);
	const { mutateAsync: deleteQueuedMessage } = useMutation(
		deleteChatQueuedMessage(queryClient, agentId),
	);
	const { mutateAsync: promoteQueuedMessage } = useMutation(
		promoteChatQueuedMessage(queryClient, agentId),
	);
	const {
		isPending: isSaveQueuedPending,
		mutateAsync: requestQueuedMessageSave,
	} = useMutation(editChatQueuedMessage(queryClient, agentId));
	// Marker requests must not mark the composer pending, so they use a
	// separate mutation instance.
	const { mutateAsync: requestQueuedMessageEditing } = useMutation(
		editChatQueuedMessage(queryClient, agentId),
	);
	const updateChatWorkspaceBase = updateChatWorkspace(queryClient);
	const {
		isPending: isUpdateChatWorkspacePending,
		mutate: updateChatWorkspaceMutate,
	} = useMutation({
		...updateChatWorkspaceBase,
		onError: (error, variables, context) => {
			updateChatWorkspaceBase.onError(error, variables, context);
			toast.error(getErrorMessage(error, "Failed to update workspace."));
		},
	});

	const updateChatPlanModeBase = updateChatPlanMode(queryClient);
	const {
		isPending: isUpdateChatPlanModePending,
		mutate: updateChatPlanModeMutate,
	} = useMutation({
		...updateChatPlanModeBase,
		onError: (error, variables, context) => {
			updateChatPlanModeBase.onError(error, variables, context);
			toast.error(getErrorMessage(error, "Failed to update plan mode."));
		},
	});
	const setCachedChatPlanMode = (
		chatId: string,
		planMode?: TypesGen.ChatPlanMode,
	) => {
		updateInfiniteChatsCache(queryClient, (chats) =>
			chats.map((chat) =>
				chat.id === chatId ? { ...chat, plan_mode: planMode } : chat,
			),
		);
		patchChatEntity(queryClient, chatId, (previousChat) =>
			previousChat ? { ...previousChat, plan_mode: planMode } : previousChat,
		);
	};

	const aiGatewayDisabled = !useAIGatewayEnabled();
	const {
		store,
		loadStatus,
		loadError,
		retryLoad,
		fetchMoreMessages,
		isFetchingMoreMessages,
		hasFetchMoreError,
	} = useChatStore({
		chatID: agentId,
		setChatErrorReason,
		clearChatErrorReason,
		aiGatewayDisabled,
	});
	const {
		isPending: isCompactPending,
		variables: compactSource,
		mutate: requestCompact,
		mutateAsync: requestCompactAsync,
	} = useMutation(chatCompactionOptions(queryClient, agentId, store));
	const liveChatStatus =
		useChatSelector(store, selectChatStatus) ?? chat?.status ?? null;
	const hasMoreMessages = useChatSelector(store, selectHasMoreMessages);
	const persistedError = getPersistedDetailError({
		chatStatus: liveChatStatus,
		chatRecord: chat,
		cachedError: chatErrorReasons[agentId],
	});

	// Git watcher: runs regardless of sidebar visibility, but only
	// connects when the workspace agent is in the "connected" state
	// to avoid an infinite reconnect loop against a missing agent.
	const gitWatcher = useGitWatcher({
		chatId: agentId,
		agentStatus: workspaceAgent?.status,
	});

	// Detect completed chat tool results so sidebar data stays in sync
	// with the server state those tools may have changed.
	useChatToolInvalidations({
		store,
		chatID: agentId,
		organizationName,
		username: currentUser.username,
	});

	// Validate explicit and historical choices against organization options.
	// Prefer the usable organization default before another organization model.
	const effectiveSelectedModel = (() => {
		const resolvedSelectedModel = resolveModelOptionId(
			selectedModel,
			modelOptions,
		);
		if (resolvedSelectedModel) {
			return resolvedSelectedModel;
		}

		const resolvedChatModel = resolveModelOptionId(
			chatLastModelConfigID,
			modelOptions,
		);
		if (resolvedChatModel) {
			return resolvedChatModel;
		}

		return (
			getUsableDefaultModelIDForOrganization(
				models,
				modelOptions,
				chatOrganizationId,
			) ||
			modelOptions[0]?.id ||
			""
		);
	})();
	const hasModelOptions = modelOptions.length > 0;
	const hasResolvedModelData =
		!isModelDataPending && Boolean(modelsQuery.data) && !modelsQuery.error;
	const hasUnavailableHistoricalModel =
		hasResolvedModelData &&
		isUnavailableHistoricalModelID(chatLastModelConfigID, modelOptions);
	const hasUserFixableModelProviders = hasUserFixableProviders(modelCatalog);
	const unavailableModelNotice = hasUnavailableHistoricalModel
		? hasModelOptions
			? "The model used by this chat is not available. A usable model is selected for new messages."
			: hasUserFixableModelProviders
				? "The model used by this chat is not available. Add your API key in provider settings to enable models."
				: "The model used by this chat is not available. Generation is disabled because no usable model is available."
		: hasResolvedModelData && !hasModelOptions
			? hasUserFixableModelProviders
				? "No usable chat model is available. Add your API key in provider settings to enable models."
				: "No usable chat model is currently available. Generation is disabled."
			: undefined;

	const effectiveModelOption = modelOptions.find(
		(option) => option.id === effectiveSelectedModel,
	);
	const effectiveReasoningEffort = effectiveModelOption
		? resolveReasoningEffort(
				selectedReasoningEffort || chat?.last_reasoning_effort,
				effectiveModelOption.reasoningEfforts,
				effectiveModelOption.reasoningEffortDefault,
			)
		: undefined;

	const modelSelectorPlaceholder = getModelSelectorPlaceholder(
		modelOptions,
		isModelDataPending,
		hasConfiguredModels,
		modelCatalog,
	);
	const modelSelectorHelp = getModelSelectorHelp({
		isModelCatalogLoading: isModelDataPending,
		hasModelOptions,
		hasConfiguredModels,
		hasUserFixableModelProviders,
	});
	const isSubmissionPending = [
		isSendPending,
		isEditPending,
		isSaveQueuedPending,
		isInterruptPending,
		isCompactPending,
		isClearPending,
	].some(Boolean);
	const isChatSettingsPending =
		isUpdateChatPlanModePending || isUpdateChatWorkspacePending;
	const isInputDisabled =
		!hasModelOptions ||
		isArchived ||
		isChatSettingsPending ||
		isViewerNotOwner ||
		aiGatewayDisabled;
	const canUpdateChatWorkspace = !isArchived && !isViewerNotOwner;
	const selectedWorkspaceId = chatQuery.data?.workspace_id ?? null;
	const handlePlanModeToggle = (enabled: boolean) => {
		if (enabled === planModeEnabled) {
			return;
		}
		updateChatPlanModeMutate({
			chatId: agentId,
			planMode: enabled ? "plan" : undefined,
		});
	};

	const handleRequestError = (error: unknown): void => {
		if (!isApiError(error)) {
			return;
		}
		// The request may have invoked a project skill removed elsewhere.
		if (chatProjectId) {
			void queryClient.invalidateQueries({
				queryKey: chatProjectSkillsKey(chatProjectId),
			});
		}
		const detail = error.response?.data?.detail?.trim() || undefined;
		const kind = isChatHookDeniedResponse(error.response?.data)
			? "hook_denied"
			: isChatHookDispatchFailedResponse(error.response?.data)
				? "hook_dispatch_failed"
				: "generic";
		const reason: ChatDetailError = {
			kind,
			message: getErrorMessage(error, "An unexpected error occurred."),
			...(detail ? { detail } : {}),
		};
		store.setClientError(reason);
		setChatErrorReason(agentId, reason);
	};

	const handleInterrupt = () => {
		if (isInterruptPending) {
			return;
		}
		void interrupt();
	};

	const handleWorkspaceChange = (nextWorkspaceId: string | null) => {
		if (nextWorkspaceId === selectedWorkspaceId) {
			return;
		}
		updateChatWorkspaceMutate({
			chatId: agentId,
			workspaceId: nextWorkspaceId,
		});
	};

	const requestDeleteQueuedMessage = async (id: number) => {
		try {
			await store.runPendingAction(
				{ kind: "deleteQueued", queuedMessageID: id },
				() => deleteQueuedMessage(id),
			);
		} catch (error) {
			toast.error(
				getErrorMessage(error, "Failed to delete the queued message."),
			);
		}
	};

	const { preparePin } = useMessageScrollerContext();
	const requestPromoteQueuedMessage = async (id: number) => {
		store.clearClientError();
		clearChatErrorReason(agentId);
		const finishPin = preparePin();
		try {
			await store.runPendingAction(
				{ kind: "promoteQueued", queuedMessageID: id },
				() => promoteQueuedMessage(id),
			);
		} catch (error) {
			finishPin(undefined);
			handleRequestError(error);
			return;
		}
		finishPin(queuedPromptKey(id));
	};

	const saveQueuedMessage = (
		id: number,
		req: TypesGen.EditChatQueuedMessageRequest,
	) =>
		reportQueuedEditError(
			() => requestQueuedMessageSave({ queuedMessageId: id, req }),
			"Failed to save the queued message.",
		);
	const setQueuedMessageEditing = (id: number, editing: boolean) =>
		store.runPendingAction(
			{ kind: "editQueued", queuedMessageID: id, editing },
			() =>
				reportQueuedEditError(
					() =>
						requestQueuedMessageEditing({
							queuedMessageId: id,
							req: { editing },
						}),
					editing
						? "Failed to start editing the queued message."
						: "Failed to cancel the edit.",
				),
		);

	const isOwner = chat !== undefined && !isViewerNotOwner;
	const [composerMode, setComposerMode] = useState<ComposerMode>("follow");
	const {
		markedID,
		composerTarget,
		handleEditQueuedMessage,
		handleEndQueuedMessageEdit: requestEndQueuedMessageEdit,
	} = useQueuedMessageEdit({
		store,
		composerMode,
		setComposerMode,
		isOwner,
		setQueuedMessageEditing,
	});

	const composerTargetContent = useChatSelector(store, (s) => {
		if (composerTarget === null) {
			return undefined;
		}
		if (composerTarget.kind === "queued") {
			return selectQueuedMessages(s).find((row) => row.id === composerTarget.id)
				?.content;
		}
		return selectMessagesByID(s).get(composerTarget.id)?.content;
	});

	const editing = useConversationEditingState({
		chatID: agentId,
		onSend: handleSend,
		chatInputRef,
		inputValueRef,
		composerMode,
		setComposerMode,
		target: composerTarget,
		targetContent: composerTargetContent,
		onLoadedTargetChange: () => {
			isEditReasoningEffortDirtyRef.current = false;
			isEditModelDirtyRef.current = false;
		},
	});

	// Closes the composer's edit of the row and discards its typed text; the
	// server acts on the row's saved content.
	const closeQueuedEditOf = (id: number) => {
		if (composerTarget?.kind === "queued" && composerTarget.id === id) {
			editing.handleCancelEdit();
		}
	};
	// reportQueuedEditError reports a failure, and the row then shows as
	// under edit again.
	const handleEndQueuedMessageEdit = (id: number) => {
		closeQueuedEditOf(id);
		return requestEndQueuedMessageEdit(id).catch(() => undefined);
	};
	const handleDeleteQueuedMessage = (id: number) => {
		closeQueuedEditOf(id);
		return requestDeleteQueuedMessage(id);
	};
	const handlePromoteQueuedMessage = (id: number) => {
		closeQueuedEditOf(id);
		return requestPromoteQueuedMessage(id);
	};

	const handleCancelEdit = () => {
		if (composerTarget?.kind === "queued") {
			void handleEndQueuedMessageEdit(composerTarget.id);
			return;
		}
		if (composerTarget?.kind === "history" && isOwner && markedID !== null) {
			editing.handleCancelEdit({ kind: "queued", id: markedID });
			return;
		}
		editing.handleCancelEdit();
	};

	const handleBeginHistoryEdit = (messageId: number) => {
		setComposerMode({ kind: "history", id: messageId });
	};

	const chatTitle = chatQuery.data?.title;

	// Signal ready only after the store has synced fetched messages,
	// so the DOM actually contains them when the parent scrolls.
	const chatReadyFiredRef = useRef<string | null>(null);
	useEffect(() => {
		if (chatReadyFiredRef.current === agentId || loadStatus !== "success") {
			return;
		}
		chatReadyFiredRef.current = agentId;
		onChatReady();
	}, [onChatReady, loadStatus, agentId]);

	// Primitives extracted from proxy/workspace so the compiler
	// tracks stable strings, not object identity.
	const proxyHost = proxy.preferredWildcardHostname;
	const agentName = workspaceAgent?.name;
	const wsName = workspace?.name;
	const wsOwner = workspace?.owner_name;
	const urlTransform: UrlTransform = (url) => {
		if (!proxyHost || !agentName || !wsName || !wsOwner) {
			return url;
		}
		return rewriteLocalhostURL(url, proxyHost, agentName, wsName, wsOwner);
	};

	const chatTurnDeps = {
		preparePin,
		isSubmissionPending,
		hasModelOptions,
		isEditReasoningEffortDirtyRef,
		isEditModelDirtyRef,
		// chatd skips disabled skills and, while members can opt out, skills
		// they turned off, so neither shadows a built-in command. A list with
		// no data stays unknown, even after an error.
		personalSkills: personalSkillsQuery.data?.filter((skill) => skill.enabled),
		organizationSkills: activeOrganizationSkills(
			organizationSkillsQuery.data,
			organizationSkillPreferencesQuery.data,
		),
		// Unlike the lists above, losing the use of the project means no
		// project skills, even if some loaded earlier, because chatd then
		// runs turns without them.
		projectSkills: hasChatProject
			? usableChatProjectSkills(
					projectUsability,
					projectSkillsQuery.data?.filter((skill) => skill.enabled),
				)
			: [],
		workspaceSkills: chatWorkspaceSkills,
		compact: () => requestCompactAsync("command"),
		clearChatContext,
		store,
		agentId,
		clearChatErrorReason,
		effectiveSelectedModel,
		modelOptions,
		effectiveReasoningEffort,
		mcpServerIds: effectiveMCPServerIds,
		editMessage,
		saveQueuedMessage,
		sendMessage,
		onRequestError: handleRequestError,
		invalidateChat: (chatId: string) => {
			void invalidateChatEntity(queryClient, chatId);
		},
		setCachedChatPlanMode,
	};

	async function handleSend(options: SendChatTurnOptions) {
		await submitChatTurn({
			...chatTurnDeps,
			...options,
			composerParts: editing.chatInputRef.current?.getContentParts() ?? [],
		});
	}

	const handleSendAskUserQuestionResponse = async (message: string) => {
		await submitChatTurn({
			...chatTurnDeps,
			message,
		});
	};

	const handleImplementPlan = async () => {
		await submitChatTurn({
			...chatTurnDeps,
			message: "Implement the plan.",
			clearPlanMode: true,
		});
	};

	const isWaitingForPreferences =
		preferencesQuery.isLoading &&
		!chatQuery.isLoadingError &&
		loadStatus !== "error";

	return (
		<>
			<title>
				{chatTitle ? pageTitle(chatTitle, "Agents") : pageTitle("Agents")}
			</title>
			{chatQuery.isLoading ||
			loadStatus === "pending" ||
			isWaitingForPreferences ? (
				<AgentChatPageLoadingView
					inputRef={editing.chatInputRef}
					initialValue={editing.editorInitialValue}
					initialEditorState={editing.initialEditorState}
					remountKey={editing.remountKey}
					onContentChange={editing.handleLoadingDraftChange}
					// The loading view drops sends, so keep the composer disabled
					// until the transcript can mount.
					isInputDisabled={isInputDisabled || preferencesQuery.isLoading}
					effectiveSelectedModel={effectiveSelectedModel}
					setSelectedModel={setSelectedModel}
					modelOptions={modelOptions}
					modelSelectorPlaceholder={modelSelectorPlaceholder}
					hasModelOptions={hasModelOptions}
					isModelCatalogLoading={isModelDataPending}
					planModeEnabled={planModeEnabled}
					onPlanModeToggle={handlePlanModeToggle}
					showRightPanel={showSidebarPanel}
				/>
			) : chatQuery.isLoadingError || loadStatus === "error" ? (
				getErrorStatus(chatQuery.error) === 404 ? (
					<AgentChatPageNotFoundView />
				) : (
					<AgentChatPageErrorView
						error={chatQuery.isLoadingError ? chatQuery.error : loadError}
						onRetry={() => {
							if (chatQuery.isLoadingError) {
								void chatQuery.refetch();
							}
							retryLoad();
						}}
					/>
				)
			) : !chat ? (
				<AgentChatPageNotFoundView />
			) : (
				<AgentChatPageView
					chat={chat}
					persistedError={persistedError}
					workspace={workspace}
					workspaceAgent={workspaceAgent}
					isWorkspaceUnavailable={workspaceQuery.isError}
					store={store}
					editing={{ ...editing, handleBeginHistoryEdit, handleCancelEdit }}
					effectiveSelectedModel={effectiveSelectedModel}
					setSelectedModel={(model) => {
						setSelectedModel(model);
						if (editing.editingTarget !== null) {
							isEditModelDirtyRef.current = true;
						}
					}}
					modelOptions={modelOptions}
					modelCatalog={modelCatalog}
					modelSelectorPlaceholder={modelSelectorPlaceholder}
					modelSelectorHelp={modelSelectorHelp}
					modelCatalogError={modelsQuery.error}
					unavailableModelNotice={unavailableModelNotice}
					reasoningEffort={effectiveReasoningEffort}
					onReasoningEffortChange={(value) => {
						setSelectedReasoningEffort(value);
						if (editing.editingTarget !== null) {
							isEditReasoningEffortDirtyRef.current = true;
						}
					}}
					canConfigureAgentSetup={permissions.editDeploymentConfig}
					providerCount={providerCount}
					modelCount={modelCount}
					unsupportedProviderNames={unsupportedProviderNames}
					aiGatewayDisabled={aiGatewayDisabled}
					hasModelOptions={hasModelOptions}
					isModelCatalogLoading={isModelDataPending}
					onPlanModeToggle={handlePlanModeToggle}
					isInputDisabled={isInputDisabled}
					isSubmissionPending={isSubmissionPending}
					isInterruptPending={isInterruptPending}
					onWorkspaceChange={
						canUpdateChatWorkspace ? handleWorkspaceChange : undefined
					}
					isWorkspaceLoading={isUpdateChatWorkspacePending}
					showSidebarPanel={showSidebarPanel}
					onSetShowSidebarPanel={handleSetShowSidebarPanel}
					debugLoggingEnabled={debugLoggingEnabled}
					openPreviewEnabled={experiments.includes("open-preview")}
					gitWatcher={gitWatcher}
					turnActions={{
						onInterrupt: handleInterrupt,
						compaction: {
							onCompact: () => requestCompact("button"),
							isButtonPending: isCompactPending && compactSource === "button",
						},
					}}
					handleDeleteQueuedMessage={handleDeleteQueuedMessage}
					handlePromoteQueuedMessage={handlePromoteQueuedMessage}
					handleEditQueuedMessage={handleEditQueuedMessage}
					handleEndQueuedMessageEdit={handleEndQueuedMessageEdit}
					queuedMessageUnderEditID={markedID}
					onImplementPlan={handleImplementPlan}
					onSendAskUserQuestionResponse={handleSendAskUserQuestionResponse}
					urlTransform={urlTransform}
					hasMoreMessages={hasMoreMessages}
					isFetchingMoreMessages={isFetchingMoreMessages}
					hasFetchMoreError={hasFetchMoreError}
					onFetchMoreMessages={fetchMoreMessages}
					desktopChatId={desktopEnabled ? agentId : undefined}
					mcpServers={mcpServers}
					selectedMCPServerIds={effectiveMCPServerIds}
					onMCPSelectionChange={handleMCPSelectionChange}
				/>
			)}
		</>
	);
};

// Keyed so that navigating between agents (changing the :agentId param)
// fully remounts the component, resetting all internal state (drafts,
// editing, queries, scroller) cleanly.
const KeyedAgentChatPage: React.FC = () => {
	const { agentId } = useParams<{ agentId: string }>();
	if (!agentId) {
		return <AgentChatPageNotFoundView />;
	}
	return (
		<MessageScroller.Provider
			key={agentId}
			autoScroll
			defaultScrollPosition="end"
		>
			<AgentChatPage />
		</MessageScroller.Provider>
	);
};

export default KeyedAgentChatPage;
