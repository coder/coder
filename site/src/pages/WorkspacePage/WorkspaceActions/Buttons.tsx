import {
	BanIcon,
	PlayIcon,
	PowerIcon,
	RotateCcwIcon,
	SquareIcon,
	StarIcon,
	StarOffIcon,
} from "lucide-react";
import type { Workspace, WorkspaceBuildParameter } from "#/api/typesGenerated";
import { TopbarButton } from "#/components/FullPageLayout/Topbar";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { BuildParametersPopover } from "./BuildParametersPopover";

export type ActionButtonProps = {
	loading?: boolean;
	handleAction: (buildParameters?: WorkspaceBuildParameter[]) => void;
	disabled?: boolean;
	tooltipText?: string;
	isRunning?: boolean;
	requireActiveVersion?: boolean;
};

export const UpdateButton: React.FC<ActionButtonProps> = ({
	handleAction,
	disabled,
	loading,
	isRunning,
	requireActiveVersion,
}) => {
	return (
		<Tooltip>
			<TooltipTrigger asChild>
				<TopbarButton
					data-testid="workspace-update-button"
					disabled={disabled || loading}
					onClick={() => handleAction()}
				>
					{requireActiveVersion ? <PlayIcon /> : <RotateCcwIcon />}
					{loading ? (
						<>Updating&hellip;</>
					) : isRunning ? (
						<>Update and restart&hellip;</>
					) : (
						<>Update and start&hellip;</>
					)}
				</TopbarButton>
			</TooltipTrigger>
			<TooltipContent side="bottom" className="max-w-xs">
				{requireActiveVersion
					? "This template requires automatic updates on workspace startup. Contact your administrator if you want to preserve the template version."
					: isRunning
						? "Stop workspace and restart it with the latest template version."
						: "Start workspace with the latest template version."}
			</TooltipContent>
		</Tooltip>
	);
};

export const ActivateButton: React.FC<ActionButtonProps> = ({
	handleAction,
	loading,
}) => {
	return (
		<TopbarButton disabled={loading} onClick={() => handleAction()}>
			<PowerIcon />
			{loading ? <>Activating&hellip;</> : "Activate"}
		</TopbarButton>
	);
};

type ActionButtonPropsWithWorkspace = ActionButtonProps & {
	workspace: Workspace;
};

export const StartButton: React.FC<ActionButtonPropsWithWorkspace> = ({
	handleAction,
	workspace,
	loading,
	disabled,
	tooltipText,
}) => {
	let mainButton = (
		<TopbarButton
			data-testid="workspace-start"
			onClick={() => handleAction()}
			disabled={disabled || loading}
		>
			<PlayIcon />
			{loading ? <>Starting&hellip;</> : "Start"}
		</TopbarButton>
	);

	if (tooltipText) {
		mainButton = (
			<Tooltip>
				<TooltipTrigger asChild>{mainButton}</TooltipTrigger>
				<TooltipContent side="bottom" className="max-w-xs">
					{tooltipText}
				</TooltipContent>
			</Tooltip>
		);
	}

	return (
		<div className="flex gap-1 items-center">
			{mainButton}
			<BuildParametersPopover
				label="Start with build parameters"
				workspace={workspace}
				disabled={loading}
			/>
		</div>
	);
};

export const StopButton: React.FC<ActionButtonProps> = ({
	handleAction,
	disabled,
	loading,
}) => {
	return (
		<TopbarButton
			disabled={disabled || loading}
			onClick={() => handleAction()}
			data-testid="workspace-stop-button"
		>
			<SquareIcon />
			{loading ? <>Stopping&hellip;</> : "Stop"}
		</TopbarButton>
	);
};

export const RestartButton: React.FC<ActionButtonPropsWithWorkspace> = ({
	handleAction,
	loading,
	workspace,
}) => {
	return (
		<div className="flex gap-1 items-center">
			<TopbarButton
				onClick={() => handleAction()}
				data-testid="workspace-restart-button"
				disabled={loading}
			>
				<RotateCcwIcon />
				{loading ? <>Restarting&hellip;</> : <>Restart&hellip;</>}
			</TopbarButton>
			<BuildParametersPopover
				label="Restart with build parameters"
				workspace={workspace}
				disabled={loading}
			/>
		</div>
	);
};

export const CancelButton: React.FC<ActionButtonProps> = ({ handleAction }) => {
	return (
		<TopbarButton onClick={() => handleAction()}>
			<BanIcon />
			Cancel
		</TopbarButton>
	);
};

type DisabledButtonProps = {
	label: string;
};

export const DisabledButton: React.FC<DisabledButtonProps> = ({ label }) => {
	return (
		<TopbarButton disabled>
			<BanIcon />
			{label}
		</TopbarButton>
	);
};

type FavoriteButtonProps = {
	onToggle: (workspaceID: string) => void;
	workspaceID: string;
	isFavorite: boolean;
};

export const FavoriteButton: React.FC<FavoriteButtonProps> = ({
	onToggle,
	workspaceID,
	isFavorite,
}) => {
	return (
		<TopbarButton onClick={() => onToggle(workspaceID)}>
			{isFavorite ? <StarOffIcon /> : <StarIcon />}
			{isFavorite ? "Unfavorite" : "Favorite"}
		</TopbarButton>
	);
};
