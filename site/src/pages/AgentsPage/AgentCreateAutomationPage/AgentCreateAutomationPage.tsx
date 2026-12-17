import { type FormikProps, useFormik } from "formik";
import { ArrowLeftIcon } from "lucide-react";
import { useRef, useState } from "react";
import {
	useInfiniteQuery,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { Link, Navigate, useNavigate } from "react-router";
import {
	type ApiErrorResponse,
	isApiError,
	mapApiErrorToFieldErrors,
} from "#/api/errors";
import { createChatAutomation } from "#/api/queries/chatAutomations";
import { chatProjects } from "#/api/queries/chatProjects";
import { chatModels, infiniteChats } from "#/api/queries/chats";
import type {
	ChatAutomation,
	CreateChatAutomationRequest,
	Organization,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { RetryButton } from "#/components/RetryButton/RetryButton";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";
import { Switch } from "#/components/Switch/Switch";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import {
	getDefaultOrganizationId,
	useDashboard,
} from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import { timeZones } from "#/utils/timeZones";
import { AgentPageHeader } from "../components/AgentPageHeader";
import { SectionHeader } from "../components/SectionHeader";
import { editAutomationPath } from "../utils/automationRoutes";
import { resolveModelSelector } from "../utils/modelOptions";
import {
	AgentCreateAutomationForm,
	type CreateAutomationFormValues,
} from "./AgentCreateAutomationForm";

const validateAutomationText = (values: CreateAutomationFormValues) => {
	const errors: Partial<Record<keyof CreateAutomationFormValues, string>> = {};
	const name = values.name.trim();
	if (!name) {
		errors.name = "Enter a name.";
	} else if (Array.from(name).length > 128) {
		errors.name = "Use 128 characters or fewer.";
	} else if (name.includes("\0")) {
		errors.name = "The name cannot contain null characters.";
	}
	if (!values.prompt.trim()) {
		errors.prompt = "Enter a prompt.";
	} else if (new TextEncoder().encode(values.prompt).length > 131_072) {
		errors.prompt = "Use a prompt of 131,072 bytes or fewer.";
	} else if (values.prompt.includes("\0")) {
		errors.prompt = "The prompt cannot contain null characters.";
	}
	return errors;
};

const validate = (values: CreateAutomationFormValues) => {
	const errors = validateAutomationText(values);
	if (!values.organization_id) {
		errors.organization_id = "Select an organization.";
	}
	if (values.target_mode === "new_chat") {
		if (!values.new_chat_model_config_id) {
			errors.new_chat_model_config_id = "Select a model.";
		}
	} else if (!values.target_chat_id) {
		errors.target_chat_id = "Select a chat.";
	}
	if (values.schedule_cron.trim().split(/\s+/).length !== 5) {
		errors.schedule_cron = "Enter a five-field cron expression.";
	}
	if (!timeZones.includes(values.schedule_time_zone)) {
		errors.schedule_time_zone = "Select a time zone.";
	}
	return errors;
};

/** Loads the choices used to display automation settings. */
export const useAutomationResources = (
	values: CreateAutomationFormValues,
	enabled: boolean,
) => {
	const { user } = useAuthenticated();
	const selectingNewChat = values.target_mode === "new_chat";
	const modelsQuery = useQuery({
		...chatModels(values.organization_id),
		enabled: enabled && selectingNewChat,
	});
	const { options: modelOptions } = resolveModelSelector(
		values.organization_id,
		modelsQuery,
	);
	const projectsQuery = useQuery({
		...chatProjects(),
		enabled: enabled && selectingNewChat,
	});
	const projects = (projectsQuery.data ?? []).filter(
		(project) => project.organization_id === values.organization_id,
	);
	const chatsQuery = useInfiniteQuery({
		...infiniteChats({ sources: ["created_by_me"] }),
		enabled: enabled && !selectingNewChat,
	});
	const chats = (chatsQuery.data?.pages.flat() ?? []).filter(
		(chat) =>
			chat.organization_id === values.organization_id &&
			chat.owner_id === user.id &&
			!chat.parent_chat_id &&
			!chat.archived,
	);
	const resourceQueries = selectingNewChat
		? [
				{ name: "models", query: modelsQuery },
				{ name: "projects", query: projectsQuery },
			]
		: [{ name: "chats", query: chatsQuery }];
	return {
		modelsQuery,
		projectsQuery,
		chatsQuery,
		modelOptions,
		projects,
		chats,
		resourceQueries,
	};
};

const validateResources = (
	values: CreateAutomationFormValues,
	{
		modelOptions,
		projects,
		chats,
	}: Pick<
		ReturnType<typeof useAutomationResources>,
		"modelOptions" | "projects" | "chats"
	>,
	canCreate: boolean,
) => {
	const errors: Partial<Record<keyof CreateAutomationFormValues, string>> = {};
	if (!canCreate) {
		errors.organization_id = "Select an accessible organization.";
	}
	if (values.target_mode === "new_chat") {
		if (
			!modelOptions.some(
				(option) => option.id === values.new_chat_model_config_id,
			)
		) {
			errors.new_chat_model_config_id =
				"Select an available model in this organization.";
		}
		if (
			values.project_id &&
			!projects.some((project) => project.id === values.project_id)
		) {
			errors.project_id = "Select an available project or none.";
		}
	} else if (!chats.some((chat) => chat.id === values.target_chat_id)) {
		errors.target_chat_id =
			"Select one of your active chats in this organization.";
	}
	return errors;
};

const AgentCreateAutomationPage: React.FC = () => {
	const { organizations, experiments } = useDashboard();
	const enabled = experiments.includes("chat-automations");
	const queryClient = useQueryClient();
	const createMutation = useMutation(createChatAutomation(queryClient));
	const submissionInFlight = useRef(false);
	const [submitError, setSubmitError] = useState<ApiErrorResponse>();
	const [created, setCreated] = useState<ChatAutomation>();

	const form = useFormik<CreateAutomationFormValues>({
		initialValues: {
			organization_id:
				getDefaultOrganizationId(organizations) ?? organizations[0]?.id ?? "",
			name: "",
			prompt: "",
			target_mode: "new_chat",
			schedule_cron: "0 9 * * 1-5",
			schedule_time_zone: "UTC",
			target_chat_id: "",
			new_chat_model_config_id: "",
			project_id: "",
		},
		validateOnMount: true,
		validate,
		onSubmit: (values, helpers) => {
			if (submissionInFlight.current) {
				return;
			}
			const errors = validateResources(
				values,
				resources,
				enabled && Boolean(organization),
			);
			if (Object.keys(errors).length > 0) {
				helpers.setErrors(errors);
				helpers.setSubmitting(false);
				return;
			}

			const req: CreateChatAutomationRequest = {
				name: values.name.trim(),
				prompt: values.prompt,
				target_mode: values.target_mode,
				schedule_cron: values.schedule_cron.trim(),
				schedule_time_zone: values.schedule_time_zone,
				...(values.target_mode === "new_chat"
					? {
							new_chat_model_config_id: values.new_chat_model_config_id,
							...(values.project_id && { project_id: values.project_id }),
						}
					: {
							target_chat_id: values.target_chat_id,
						}),
			};
			submissionInFlight.current = true;
			setSubmitError(undefined);
			createMutation.mutate(
				{ organizationId: values.organization_id, req },
				{
					onSuccess: (response) => {
						setCreated(response);
						helpers.resetForm();
					},
					onError: (error) => {
						if (isApiError(error)) {
							helpers.setErrors(mapApiErrorToFieldErrors(error.response.data));
							setSubmitError({
								message: error.response.data.message,
								detail: error.response.data.detail,
							});
						} else {
							setSubmitError({
								message: "Could not confirm automation creation.",
								detail:
									"Check the automations list before retrying. The request may have succeeded.",
							});
						}
					},
					onSettled: () => {
						submissionInFlight.current = false;
						helpers.setSubmitting(false);
						createMutation.reset();
					},
				},
			);
		},
	});
	const organization = organizations.find(
		(item) => item.id === form.values.organization_id,
	);
	const resources = useAutomationResources(
		form.values,
		enabled && Boolean(organization) && !created,
	);
	const isPending = createMutation.isPending || form.isSubmitting;

	if (!enabled) {
		return <Navigate to="/agents" replace />;
	}

	if (created) return <Navigate to={editAutomationPath(created)} replace />;
	return (
		<ScrollArea className="min-h-0 flex-1" viewportClassName="[&>div]:block!">
			<title>{pageTitle("Create automation", "Agents")}</title>
			<AgentPageHeader
				mobileBack={{ to: "/agents/automations", label: "Automations" }}
			/>
			<div className="p-4 pt-8 pb-12 sm:pt-10">
				<AutomationSetupSection
					resourcesValid={
						Object.keys(
							validateResources(form.values, resources, Boolean(organization)),
						).length === 0
					}
					form={form}
					organizations={organizations}
					resources={resources}
					isPending={isPending}
					submitError={submitError}
				/>
			</div>
			<AutomationLeaveDialog isPending={isPending} isDirty={form.dirty} />
		</ScrollArea>
	);
};

type AutomationSetupSectionProps = {
	automation?: ChatAutomation;
	resourcesValid: boolean;
	form: FormikProps<CreateAutomationFormValues>;
	organizations: readonly Organization[];
	resources: ReturnType<typeof useAutomationResources>;
	isPending: boolean;
	submitError: unknown;
};

/** Shared create and edit layout for automation settings. */
export const AutomationSetupSection: React.FC<AutomationSetupSectionProps> = ({
	automation,
	resourcesValid,
	form,
	organizations,
	resources,
	isPending,
	submitError,
}) => {
	const navigate = useNavigate();
	const {
		modelsQuery,
		projectsQuery,
		chatsQuery,
		modelOptions,
		projects,
		chats,
		resourceQueries,
	} = resources;

	return (
		<section className="mx-auto flex w-full max-w-3xl flex-col gap-6">
			<Button
				asChild
				variant="subtle"
				className="-ml-3 hidden self-start sm:inline-flex"
			>
				<Link to="/agents/automations">
					<ArrowLeftIcon />
					Back to automations
				</Link>
			</Button>
			<div className="sm:pb-6">
				<SectionHeader
					level="title"
					label={
						automation ? (
							<span className="wrap-anywhere">{automation.name}</span>
						) : (
							"Create automation"
						)
					}
					action={
						automation && (
							<label
								htmlFor="automation-enabled"
								className="ml-auto flex shrink-0 items-center gap-2 self-center text-sm font-medium"
							>
								<Switch
									id="automation-enabled"
									checked={form.values.enabled}
									disabled={isPending}
									onCheckedChange={(value) =>
										void form.setFieldValue("enabled", value)
									}
								/>
								Enable
							</label>
						)
					}
					description={
						automation
							? undefined
							: "New automations are enabled by default and run on their schedule. Runs may be skipped if the chat worker is unavailable or the chat is busy."
					}
				/>
			</div>
			{!automation && organizations.length === 0 ? (
				<p className="m-0 text-sm text-content-secondary">
					You need access to an organization to create an automation.
				</p>
			) : (
				<>
					{resourceQueries.map(({ name, query }) =>
						query.error ? (
							<ErrorAlert
								key={name}
								error={query.error}
								showDebugDetail={false}
								actions={
									!isPending && (
										<RetryButton
											aria-label={`Retry loading ${name}`}
											isRetrying={query.isFetching}
											onRetry={() => void query.refetch()}
										/>
									)
								}
							/>
						) : null,
					)}
					<AgentCreateAutomationForm
						automation={automation}
						resourcesValid={resourcesValid}
						form={form}
						organizations={organizations}
						modelOptions={modelOptions}
						projects={projects}
						chats={chats}
						loadingModels={modelsQuery.isLoading}
						loadingProjects={projectsQuery.isLoading}
						loadingChats={chatsQuery.isLoading}
						hasMoreChats={chatsQuery.hasNextPage}
						loadingMoreChats={chatsQuery.isFetchingNextPage}
						onLoadMoreChats={() => void chatsQuery.fetchNextPage()}
						isPending={isPending}
						submitError={submitError}
						onCancel={() => navigate("/agents/automations")}
					/>
				</>
			)}
		</section>
	);
};

type AutomationLeaveDialogProps = {
	editing?: boolean;
	isPending: boolean;
	isDirty: boolean;
};

/** Protects drafts and pending saves during navigation. */
export const AutomationLeaveDialog: React.FC<AutomationLeaveDialogProps> = ({
	editing,
	isPending,
	isDirty,
}) => {
	const leaveTriggerRef = useRef<HTMLElement | null>(null);
	const leavePrompt = useUnsavedChangesPrompt(isPending || isDirty);
	return (
		<ConfirmDialog
			open={leavePrompt.isOpen}
			title={
				isPending
					? editing
						? "Saving automation"
						: "Creating automation"
					: "Leave this page?"
			}
			description={
				isPending
					? "Wait for the automation to finish saving before leaving."
					: "Your automation has not been saved. Leave anyway?"
			}
			hideCancel={false}
			cancelText="Stay"
			confirmText="Leave"
			disabled={isPending}
			onClose={leavePrompt.onCancel}
			onConfirm={leavePrompt.onConfirm}
			onOpenAutoFocus={() => {
				leaveTriggerRef.current =
					document.activeElement instanceof HTMLElement
						? document.activeElement
						: null;
			}}
			onCloseAutoFocus={(event) => {
				const target = leaveTriggerRef.current;
				if (target?.isConnected) {
					event.preventDefault();
					target.focus();
				}
			}}
		/>
	);
};

export default AgentCreateAutomationPage;
