import { cn } from "cn";
import {
	EllipsisVerticalIcon,
	MessagesSquareIcon,
	PencilIcon,
	PlayIcon,
	TrashIcon,
} from "lucide-react";
import { useId, useRef } from "react";
import { useIsMutating, useMutation, useQueryClient } from "react-query";
import { Link } from "react-router";
import { getErrorMessage, isApiError } from "#/api/errors";
import {
	chatAutomationMutationFilter,
	chatAutomationPermissionKey,
	runChatAutomation,
	updateChatAutomation,
} from "#/api/queries/chatAutomations";
import type {
	AuthorizationResponse,
	ChatAutomation,
} from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { Spinner } from "#/components/Spinner/Spinner";
import { Switch } from "#/components/Switch/Switch";
import { TableCell } from "#/components/Table/Table";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { LinkWithSearch } from "../components/LinkWithSearch";
import { buildAgentAutomationEditPath } from "../utils/navigation";

type AutomationListVariant = "list" | "card";

type AutomationActionsProps = {
	automation: ChatAutomation;
	permissions: AuthorizationResponse | undefined;
	isCheckingPermissions: boolean;
	onMenuTrigger: React.ReactEventHandler<HTMLButtonElement>;
	onDeleteAutomation: (automation: ChatAutomation) => void;
} & (
	| { variant: AutomationListVariant; onFocusLost: () => void }
	| { variant: "editor"; onFocusLost?: never }
);

const getActionDisabledReason = (
	hasPermissions: boolean,
	isCheckingPermissions: boolean,
	isPending: boolean,
) => {
	if (!hasPermissions) {
		return isCheckingPermissions
			? "Checking permissions…"
			: "Permissions unavailable.";
	}
	if (isPending) {
		return "An automation action is in progress.";
	}
	return undefined;
};

const getRunDisabledReason = (automation: ChatAutomation, canRun: boolean) => {
	if (!canRun) {
		return "Only the owner can run this automation.";
	}
	if (automation.kind !== "schedule") {
		return "Event automations run when an event arrives.";
	}
	if (!automation.enabled) {
		return "Enable this automation first.";
	}
	return undefined;
};

/** Keeps each automation's actions pending until its server state is refreshed. */
export const AutomationActions: React.FC<AutomationActionsProps> = ({
	automation,
	permissions,
	isCheckingPermissions,
	onMenuTrigger,
	onDeleteAutomation,
	onFocusLost,
	variant,
}) => {
	const queryClient = useQueryClient();
	const mutationFilter = chatAutomationMutationFilter(automation);
	const isPending = useIsMutating(mutationFilter) > 0;
	const deleteSelectedRef = useRef(false);
	const triggerRef = useRef<HTMLButtonElement>(null);
	const runMutation = useMutation({
		...runChatAutomation(queryClient, automation),
		onSuccess: (result) => {
			if (result.outcome === "accepted") {
				toast.success("Automation run accepted.");
				return;
			}
			const options = {
				description:
					result.reason.replaceAll("_", " ") || "No reason was provided.",
			};
			if (result.outcome === "skipped") {
				toast.warning("Automation run skipped.", options);
			} else {
				toast.error("Automation run refused.", options);
			}
		},
		onError: (error) => {
			toast.error(
				getErrorMessage(error, "Could not confirm the automation run."),
				{
					description:
						!isApiError(error) || error.response.status >= 500
							? "The run may have started. Retrying could run it twice."
							: undefined,
				},
			);
		},
	});
	const canRun = permissions?.[chatAutomationPermissionKey(automation, "run")];
	const canUpdate =
		permissions?.[chatAutomationPermissionKey(automation, "update")];
	const canDelete =
		permissions?.[chatAutomationPermissionKey(automation, "delete")];
	const hasPermissions = [canRun, canUpdate, canDelete].every(
		(permission) => permission !== undefined,
	);
	const unavailableReason = getActionDisabledReason(
		hasPermissions,
		isCheckingPermissions,
		isPending,
	);
	const runDisabledReason =
		unavailableReason || getRunDisabledReason(automation, Boolean(canRun));
	const menu = (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<Button
					ref={triggerRef}
					size="icon"
					variant="subtle"
					type="button"
					aria-label={
						variant === "editor"
							? "Automation actions"
							: `More actions for ${automation.name}`
					}
					aria-busy={isPending}
					onPointerDown={onMenuTrigger}
					onKeyDown={onMenuTrigger}
				>
					<Spinner loading={isPending} size="sm" aria-hidden="true">
						<EllipsisVerticalIcon aria-hidden="true" />
					</Spinner>
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent
				align="end"
				onCloseAutoFocus={(event) => {
					if (deleteSelectedRef.current) {
						deleteSelectedRef.current = false;
						event.preventDefault();
						// The menu must release focus before the dialog takes it.
						onDeleteAutomation(automation);
					} else if (
						onFocusLost &&
						!triggerRef.current?.isConnected &&
						document.activeElement === document.body
					) {
						event.preventDefault();
						onFocusLost();
					}
				}}
			>
				<AutomationMenuItem
					icon={<PlayIcon />}
					label="Run now"
					disabledReason={runDisabledReason}
					onSelect={() => {
						if (!queryClient.isMutating(mutationFilter)) {
							runMutation.mutate();
						}
					}}
				/>
				{automation.target_mode === "existing_chat" &&
					automation.target_chat && (
						<DropdownMenuItem asChild>
							<Link
								// The unsaved changes dialog needs a focus target that survives menu dismissal.
								onClick={() => triggerRef.current?.focus()}
								to={`/agents/${encodeURIComponent(automation.target_chat.id)}`}
							>
								<MessagesSquareIcon />
								View chat
							</Link>
						</DropdownMenuItem>
					)}
				{variant !== "editor" && (
					<DropdownMenuItem asChild>
						<LinkWithSearch pathname={buildAgentAutomationEditPath(automation)}>
							<PencilIcon />
							Edit
						</LinkWithSearch>
					</DropdownMenuItem>
				)}
				<DropdownMenuSeparator />
				<AutomationMenuItem
					className="text-content-destructive focus:text-content-destructive"
					icon={<TrashIcon />}
					label="Delete…"
					disabledReason={
						unavailableReason ||
						(!canDelete
							? "You do not have permission to delete this automation."
							: undefined)
					}
					onSelect={() => {
						if (!queryClient.isMutating(mutationFilter)) {
							deleteSelectedRef.current = true;
						}
					}}
				/>
			</DropdownMenuContent>
		</DropdownMenu>
	);
	if (variant === "editor") {
		return menu;
	}
	return (
		<AutomationListActions
			automation={automation}
			variant={variant}
			menu={menu}
			canUpdate={Boolean(canUpdate)}
			unavailableReason={unavailableReason}
		/>
	);
};

type AutomationListActionsProps = {
	variant: AutomationListVariant;
	menu: React.ReactNode;
	automation: ChatAutomation;
	canUpdate: boolean;
	unavailableReason: string | undefined;
};

const AutomationListActions: React.FC<AutomationListActionsProps> = ({
	automation,
	variant,
	menu,
	canUpdate,
	unavailableReason,
}) => {
	const queryClient = useQueryClient();
	const mutationFilter = chatAutomationMutationFilter(automation);
	const updateOptions = updateChatAutomation(
		queryClient,
		automation.organization_id,
		automation.id,
	);
	const updateMutation = useMutation({
		...updateOptions,
		onSuccess: async (updated, ...args) => {
			await updateOptions.onSuccess?.(updated, ...args);
			toast.success(
				updated.enabled ? "Automation enabled." : "Automation disabled.",
			);
		},
		onError: (error) => {
			toast.error(getErrorMessage(error, "Failed to update automation."));
		},
	});
	const checked = updateMutation.isPending
		? (updateMutation.variables.enabled ?? automation.enabled)
		: automation.enabled;
	const updateDisabledReason =
		unavailableReason ||
		(!canUpdate
			? "You do not have permission to update this automation."
			: undefined);

	const toggle = (
		<Tooltip>
			<TooltipTrigger asChild>
				<Switch
					aria-label={`Enabled for ${automation.name}`}
					aria-disabled={Boolean(updateDisabledReason)}
					aria-busy={updateMutation.isPending}
					checked={checked}
					// TooltipTrigger otherwise overrides the switch's data-state.
					data-state={checked ? "checked" : "unchecked"}
					onCheckedChange={(enabled) => {
						if (
							!updateDisabledReason &&
							!queryClient.isMutating(mutationFilter)
						) {
							updateMutation.mutate({ enabled });
						}
					}}
				/>
			</TooltipTrigger>
			<TooltipContent>
				{updateDisabledReason ??
					(automation.enabled ? "Disable automation" : "Enable automation")}
			</TooltipContent>
		</Tooltip>
	);
	if (variant === "card") {
		return (
			<div className="flex items-center gap-1">
				<label className="flex items-center gap-2 text-xs font-medium text-content-secondary">
					Enabled
					{toggle}
				</label>
				{menu}
			</div>
		);
	}
	return (
		<>
			<TableCell className="w-0">{toggle}</TableCell>
			<TableCell className="w-0 pl-0">{menu}</TableCell>
		</>
	);
};

type AutomationMenuItemProps = {
	className?: string;
	icon: React.ReactNode;
	label: string;
	disabledReason: string | undefined;
	onSelect: () => void;
};

const AutomationMenuItem: React.FC<AutomationMenuItemProps> = ({
	className,
	icon,
	label,
	disabledReason,
	onSelect,
}) => {
	const descriptionId = useId();
	return (
		<DropdownMenuItem
			className={cn(
				"aria-disabled:opacity-100 aria-disabled:text-content-secondary",
				className,
			)}
			aria-label={label}
			aria-describedby={disabledReason ? descriptionId : undefined}
			aria-disabled={Boolean(disabledReason)}
			onSelect={(event) => {
				if (disabledReason) {
					event.preventDefault();
					return;
				}
				onSelect();
			}}
		>
			{icon}
			<div className="flex min-w-0 flex-col">
				<span>{label}</span>
				{disabledReason && (
					<span
						id={descriptionId}
						className="max-w-52 whitespace-normal text-xs font-normal text-content-secondary"
					>
						{disabledReason}
					</span>
				)}
			</div>
		</DropdownMenuItem>
	);
};
