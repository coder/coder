import { useRef, useState } from "react";
import {
	useMutation,
	useMutationState,
	useQuery,
	useQueryClient,
} from "react-query";
import { useLocation } from "react-router";
import { getErrorMessage } from "#/api/errors";
import {
	type ChatProjectWithSummary,
	chatProjectSummaries,
	chatProjects,
	createChatProject,
	deleteChatProject,
	joinChatProjectSummaries,
	pinChatProject,
	unpinChatProject,
	updateChatProject,
} from "#/api/queries/chatProjects";
import type { ChatProject } from "#/api/typesGenerated";
import { DeleteDialog } from "#/components/Dialog/DeleteDialog/DeleteDialog";
import { toast } from "#/components/Toaster/toast";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useSearchParamsKey } from "#/hooks/useSearchParamsKey";
import {
	getDefaultOrganizationId,
	useDashboard,
} from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import { draftStorageKeys } from "../components/AgentCreateForm";
import { AgentPageHeader } from "../components/AgentPageHeader";
import {
	ChatProjectDialog,
	type ChatProjectFormValues,
} from "../components/ChatsSidebar/dialogs/ChatProjectDialog";
import { normalizeLocationSearch } from "../components/ChatsSidebar/locationSearch";
import { type ProjectsByTab, ProjectsPageView } from "./ProjectsPageView";

const tabSearchParam = "tab";

type DialogState = { readonly project?: ChatProject; readonly open: boolean };

// Unpins and reorders share the pin mutation key.
const isPinVariables = (
	variables: unknown,
): variables is { readonly project: ChatProject } =>
	typeof variables === "object" && variables !== null && "project" in variables;

const compareNames = (a: ChatProjectWithSummary, b: ChatProjectWithSummary) =>
	a.project.name.localeCompare(b.project.name, "en-US", {
		sensitivity: "accent",
	});

const activityTime = (summary: ChatProjectWithSummary) =>
	summary.last_activity_at ? Date.parse(summary.last_activity_at) : 0;

const compareSummaries = (
	a: ChatProjectWithSummary,
	b: ChatProjectWithSummary,
) => {
	if (a.pinned !== b.pinned) {
		return a.pinned ? -1 : 1;
	}
	if (a.pinned) {
		return a.pin_order - b.pin_order || compareNames(a, b);
	}
	return activityTime(b) - activityTime(a) || compareNames(a, b);
};

const getProjectsByTab = (
	summaries: readonly ChatProjectWithSummary[],
	userId: string,
): ProjectsByTab => {
	const sorted = summaries.toSorted(compareSummaries);
	return {
		yours: sorted.filter((summary) => summary.project.owner_id === userId),
		shared: sorted.filter((summary) => summary.project.owner_id !== userId),
	};
};

const ProjectsPage: React.FC = () => {
	const { user } = useAuthenticated();
	const { organizations } = useDashboard();
	const location = useLocation();
	const queryClient = useQueryClient();
	const tabState = useSearchParamsKey({ key: tabSearchParam, replace: false });
	const projectsQuery = useQuery(chatProjects());
	const summariesQuery = useQuery(chatProjectSummaries());

	const createMutation = useMutation(createChatProject(queryClient));
	const updateMutation = useMutation(updateChatProject(queryClient));
	// Dialogs keep their project after closing so the exit animation does not
	// render empty.
	const [projectDialog, setProjectDialog] = useState<DialogState>({
		open: false,
	});
	const [deleteDialog, setDeleteDialog] = useState<DialogState>({
		open: false,
	});

	const newProjectButtonRef = useRef<HTMLButtonElement>(null);
	const returnFocusRef = useRef<HTMLElement | null>(null);

	const deleteMutation = useMutation({
		...deleteChatProject(queryClient),
		onSuccess: (_data, project) => {
			const draftKeys = draftStorageKeys(project.id);
			localStorage.removeItem(draftKeys.text);
			localStorage.removeItem(draftKeys.attachments);
			returnFocusRef.current = newProjectButtonRef.current;
			setDeleteDialog({ project, open: false });
		},
		onError: (error) => {
			toast.error(getErrorMessage(error, "Failed to delete project."));
		},
	});

	const pinOptions = pinChatProject(queryClient);
	const pinMutation = useMutation({
		...pinOptions,
		onError: (error) => {
			toast.error(getErrorMessage(error, "Failed to pin project."));
		},
	});
	const unpinOptions = unpinChatProject(queryClient);
	const unpinMutation = useMutation({
		...unpinOptions,
		onError: (error, project, context) => {
			unpinOptions.onError?.(error, project, context);
			toast.error(getErrorMessage(error, "Failed to unpin project."));
		},
	});
	const pendingPinIds = new Set(
		useMutationState({
			filters: { mutationKey: pinOptions.mutationKey, status: "pending" },
			select: ({ state: { variables } }) =>
				isPinVariables(variables) ? variables.project.id : undefined,
		}).filter((id) => id !== undefined),
	);
	// isPending updates a render late, so a fast double-click would unpin twice.
	const unpinningIdRef = useRef<string | undefined>(undefined);

	// The dialogs have no trigger for Radix to refocus on close.
	const returnFocus = (event: Event) => {
		event.preventDefault();
		returnFocusRef.current?.focus();
	};

	const linkSearchParams = new URLSearchParams(location.search);
	linkSearchParams.delete(tabSearchParam);
	const forwardedSearch = normalizeLocationSearch(linkSearchParams.toString());
	const projectsByTab =
		projectsQuery.data && summariesQuery.data
			? getProjectsByTab(
					joinChatProjectSummaries(projectsQuery.data, summariesQuery.data),
					user.id,
				)
			: undefined;
	const projectMutation = projectDialog.project
		? updateMutation
		: createMutation;

	const openProjectDialog = (
		project: ChatProject | undefined,
		returnFocusTo: HTMLElement | null,
	) => {
		returnFocusRef.current = returnFocusTo;
		createMutation.reset();
		updateMutation.reset();
		setProjectDialog({ project, open: true });
	};
	const closeProjectDialog = () => {
		setProjectDialog((current) => ({ ...current, open: false }));
	};
	const handleProjectSubmit = async ({
		organizationId,
		...request
	}: ChatProjectFormValues) => {
		const { project } = projectDialog;
		if (project) {
			await updateMutation.mutateAsync({ project, request });
		} else if (organizationId) {
			await createMutation.mutateAsync({ organizationId, request });
		}
		closeProjectDialog();
	};

	return (
		<>
			<title>{pageTitle("Projects", "Agents")}</title>
			<AgentPageHeader
				// The layout hides the chat list here on mobile.
				mobileBack={{
					to: { pathname: "/agents", search: forwardedSearch },
					label: "Back",
					alignWithChatTopBar: true,
				}}
				mobileTitle="Projects"
				floating
			/>
			<ProjectsPageView
				tab={tabState.value === "shared" ? "shared" : "yours"}
				onTabChange={(tab) =>
					tab === "shared" ? tabState.setValue(tab) : tabState.deleteValue()
				}
				projects={projectsByTab}
				error={projectsQuery.error ?? summariesQuery.error}
				onRetry={() => {
					// Refetching a query with no data clears its error, unmounting Retry.
					newProjectButtonRef.current?.focus();
					projectsQuery.refetch();
					summariesQuery.refetch();
				}}
				projectLinkSearch={forwardedSearch}
				newProjectButtonRef={newProjectButtonRef}
				onCreateProject={() =>
					openProjectDialog(undefined, newProjectButtonRef.current)
				}
				onPin={(project) => pinMutation.mutate({ project })}
				pendingPinIds={pendingPinIds}
				onUnpin={(project) => {
					if (unpinningIdRef.current === project.id) return;
					unpinningIdRef.current = project.id;
					unpinMutation.mutate(project, {
						onSettled: () => {
							unpinningIdRef.current = undefined;
						},
					});
				}}
				onEdit={openProjectDialog}
				onDelete={(project, returnFocusTo) => {
					returnFocusRef.current = returnFocusTo;
					setDeleteDialog({ project, open: true });
				}}
			/>
			<ChatProjectDialog
				organizations={organizations}
				initialOrganizationId={
					getDefaultOrganizationId(organizations) ?? organizations[0]?.id
				}
				project={projectDialog.project}
				open={projectDialog.open}
				onOpenChange={(open) => {
					if (!open) closeProjectDialog();
				}}
				onCloseAutoFocus={returnFocus}
				isSubmitting={projectMutation.isPending}
				error={projectMutation.error}
				onSubmit={handleProjectSubmit}
			/>
			<DeleteDialog
				isOpen={deleteDialog.open}
				onConfirm={() =>
					deleteDialog.project && deleteMutation.mutate(deleteDialog.project)
				}
				onCancel={() => {
					if (!deleteMutation.isPending) {
						setDeleteDialog((current) => ({ ...current, open: false }));
					}
				}}
				onCloseAutoFocus={returnFocus}
				entity="project"
				name={deleteDialog.project?.name ?? ""}
				confirmLoading={deleteMutation.isPending}
				info="Its memories and instructions will be deleted. Chats in it, including chats started by people it is shared with, will be kept and move back to each owner's Chats list."
			/>
		</>
	);
};

export default ProjectsPage;
