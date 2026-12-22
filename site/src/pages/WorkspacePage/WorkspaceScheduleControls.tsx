import { cn } from "cn";
import type { Dayjs } from "dayjs";
import { ClockIcon, MinusIcon, PlusIcon } from "lucide-react";
import { useState } from "react";
import { useMutation, useQueryClient } from "react-query";
import { Link as RouterLink } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	updateDeadline,
	workspaceByOwnerAndNameKey,
} from "#/api/queries/workspaces";
import type { Template, Workspace } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { TopbarData, TopbarIcon } from "#/components/FullPageLayout/Topbar";
import { Link, type LinkProps } from "#/components/Link/Link";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useDebouncedFunction } from "#/hooks/debounce";
import { useTime } from "#/hooks/useTime";
import { getWorkspaceActivityStatus } from "#/modules/workspaces/activity";
import {
	autostartDisplay,
	autostopDisplay,
	getDeadline,
	getMaxDeadline,
	getMaxDeadlineChange,
	getMinDeadline,
	isRequiredStopSoon,
} from "#/utils/schedule";
import { isWorkspaceOn } from "#/utils/workspace";

type WorkspaceScheduleContainerProps = {
	children?: React.ReactNode;
	onClickIcon?: () => void;
};

const WorkspaceScheduleContainer: React.FC<WorkspaceScheduleContainerProps> = ({
	children,
	onClickIcon,
}) => {
	const icon = (
		<TopbarIcon>
			<ClockIcon aria-label="Schedule" className="size-icon-sm" />
		</TopbarIcon>
	);

	return (
		<TopbarData>
			<Tooltip>
				<TooltipTrigger asChild>
					{onClickIcon ? (
						<button
							type="button"
							data-testid="schedule-icon-button"
							onClick={onClickIcon}
							className={cn(
								"flex items-center bg-transparent p-0",
								"[font-size:inherit] leading-[inherit] cursor-pointer",
							)}
						>
							{icon}
						</button>
					) : (
						icon
					)}
				</TooltipTrigger>
				<TooltipContent side="bottom">Schedule</TooltipContent>
			</Tooltip>
			{children}
		</TopbarData>
	);
};

type WorkspaceScheduleControlsProps = {
	workspace: Workspace;
	template: Template;
	canUpdateSchedule: boolean;
};

export const WorkspaceScheduleControls: React.FC<
	WorkspaceScheduleControlsProps
> = ({ workspace, template, canUpdateSchedule }) => {
	if (!shouldDisplayScheduleControls(workspace)) {
		return null;
	}

	return (
		<div
			className="flex items-center gap-3 [font-variant-numeric:tabular-nums]"
			data-testid="schedule-controls"
		>
			{isWorkspaceOn(workspace) ? (
				<AutostopDisplay
					key={workspace.latest_build.id}
					workspace={workspace}
					template={template}
					canUpdateSchedule={canUpdateSchedule}
				/>
			) : (
				<WorkspaceScheduleContainer>
					<ScheduleSettingsLink>
						Starts at {autostartDisplay(workspace.autostart_schedule)}
					</ScheduleSettingsLink>
				</WorkspaceScheduleContainer>
			)}
		</div>
	);
};

function useDeadlineEditor(workspace: Workspace) {
	const queryClient = useQueryClient();
	const queryKey = workspaceByOwnerAndNameKey(
		workspace.owner_name,
		workspace.name,
	);
	const [pendingDeadline, setPendingDeadline] = useState<Dayjs>();

	const updateDeadlineMutation = useMutation({
		...updateDeadline(workspace),
		onSuccess: () => {
			toast.success(
				`Shutdown time for "${workspace.name}" updated successfully.`,
			);
			return queryClient.invalidateQueries({ queryKey, exact: true });
		},
		onError: (error) => {
			toast.error(
				getErrorMessage(
					error,
					`Failed to update shutdown time for "${workspace.name}". Please try again.`,
				),
				{
					description: getErrorDetail(error),
				},
			);
		},
		onSettled: () => setPendingDeadline(undefined),
	});
	const { debounced: saveDeadline } = useDebouncedFunction((value: Dayjs) => {
		// Keep edits across navigation, but never apply them to a replacement build.
		const current = queryClient.getQueryData<Workspace>(queryKey);
		if (current && current.latest_build.id !== workspace.latest_build.id) {
			return;
		}
		updateDeadlineMutation.mutate(value);
	}, 500);

	const handleDeadlineChange = (newDeadline: Dayjs) => {
		if (updateDeadlineMutation.isPending) {
			return;
		}
		setPendingDeadline(newDeadline);
		saveDeadline(newDeadline);
	};

	return {
		deadline: pendingDeadline ?? getDeadline(workspace),
		change: pendingDeadline
			? undefined
			: workspace.latest_build.deadline_change,
		pending: updateDeadlineMutation.isPending || undefined,
		handleDeadlineChange,
	};
}

const AutostopDisplay: React.FC<WorkspaceScheduleControlsProps> = ({
	workspace,
	template,
	canUpdateSchedule,
}) => {
	const { deadline, change, pending, handleDeadlineChange } =
		useDeadlineEditor(workspace);
	const activityStatus = useTime(() => getWorkspaceActivityStatus(workspace));
	const requiredStopAt =
		activityStatus === "connected" && isRequiredStopSoon(workspace)
			? workspace.latest_build.max_deadline
			: undefined;

	const [showControlsAnyway, setShowControlsAnyway] = useState(false);
	let onClickScheduleIcon: (() => void) | undefined;

	if (activityStatus === "connected") {
		onClickScheduleIcon = () => setShowControlsAnyway((it) => !it);

		if (!showControlsAnyway && !requiredStopAt) {
			return <WorkspaceScheduleContainer onClickIcon={onClickScheduleIcon} />;
		}
	}

	const { message, tooltip, danger } = autostopDisplay({
		deadline,
		template,
		requiredStopAt,
		autostopEnabled: Boolean(workspace.ttl_ms),
		change,
	});
	const display = (
		<ScheduleSettingsLink
			data-testid="schedule-controls-autostop"
			className={cn(danger && "text-content-destructive!")}
		>
			{message}
		</ScheduleSettingsLink>
	);

	const deadlineMinusEnabled =
		getMaxDeadlineChange(deadline, getMinDeadline()) >= 1;
	const deadlinePlusEnabled =
		getMaxDeadlineChange(getMaxDeadline(workspace), deadline) >= 1;
	const controls = canUpdateSchedule && (
		<div className="flex items-center gap-1">
			<Tooltip>
				<TooltipTrigger asChild>
					<Button
						disabled={!deadlineMinusEnabled}
						aria-disabled={pending}
						variant="outline"
						size="icon"
						onClick={() => {
							handleDeadlineChange(deadline.subtract(1, "h"));
						}}
					>
						<MinusIcon />
						<span className="sr-only">Subtract 1 hour from deadline</span>
					</Button>
				</TooltipTrigger>
				<TooltipContent side="bottom">
					Subtract 1 hour from deadline
				</TooltipContent>
			</Tooltip>
			<Tooltip>
				<TooltipTrigger asChild>
					<Button
						disabled={!deadlinePlusEnabled}
						aria-disabled={pending}
						variant="outline"
						size="icon"
						onClick={() => {
							handleDeadlineChange(deadline.add(1, "h"));
						}}
					>
						<PlusIcon />
						<span className="sr-only">Add 1 hour to deadline</span>
					</Button>
				</TooltipTrigger>
				<TooltipContent side="bottom">Add 1 hour to deadline</TooltipContent>
			</Tooltip>
		</div>
	);

	if (tooltip) {
		return (
			<WorkspaceScheduleContainer onClickIcon={onClickScheduleIcon}>
				<Tooltip>
					<TooltipTrigger asChild>{display}</TooltipTrigger>
					<TooltipContent side="bottom" className="max-w-xs">
						{tooltip}
					</TooltipContent>
				</Tooltip>
				{controls}
			</WorkspaceScheduleContainer>
		);
	}

	return (
		<WorkspaceScheduleContainer onClickIcon={onClickScheduleIcon}>
			{display}
			{controls}
		</WorkspaceScheduleContainer>
	);
};

const ScheduleSettingsLink: React.FC<LinkProps> = ({
	children,
	className,
	...props
}) => {
	return (
		<Link
			className={cn(
				"first-letter:uppercase pl-0 hover:no-underline text-content-link text-xs",
				className,
			)}
			showExternalIcon={false}
			{...props}
			asChild
		>
			<RouterLink to="settings/schedule">{children}</RouterLink>
		</Link>
	);
};

const hasDeadline = (workspace: Workspace): boolean => {
	return Boolean(workspace.latest_build.deadline);
};

const hasAutoStart = (workspace: Workspace): boolean => {
	return Boolean(workspace.autostart_schedule);
};

const shouldDisplayScheduleControls = (workspace: Workspace): boolean => {
	const willAutoStop = isWorkspaceOn(workspace) && hasDeadline(workspace);
	const willAutoStart = !isWorkspaceOn(workspace) && hasAutoStart(workspace);
	return willAutoStop || willAutoStart;
};
