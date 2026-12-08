import {
	CircleAlertIcon,
	EllipsisVerticalIcon,
	LockIcon,
	PinIcon,
	PinOffIcon,
	UsersIcon,
} from "lucide-react";
import { useId, useRef } from "react";
import { Link, type To } from "react-router";
import type { ChatProjectWithSummary } from "#/api/queries/chatProjects";
import type { ChatProject, ChatProjectSummary } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { relativeTime, shortRelativeTime } from "#/utils/time";
import { ChatProjectIcon } from "../components/ChatProjectIcon";
import { ProjectActionsMenuItems } from "../components/ChatsSidebar/chats/ProjectActionsMenuItems";
import { getChatStatusDisplay } from "../components/ChatsSidebar/tree/statusConfig";
import { formatProjectMembers } from "../components/ProjectPage/projectAccess";

type ProjectCardProps = {
	readonly summary: ChatProjectWithSummary;
	readonly to: To;
	readonly onPin: () => void;
	readonly onUnpin: () => void;
	readonly pinPending: boolean;
	readonly onEdit: (returnFocusTo: HTMLElement | null) => void;
	readonly onDelete: (returnFocusTo: HTMLElement | null) => void;
};

const runningStatus = getChatStatusDisplay("running");

export const ProjectCard: React.FC<ProjectCardProps> = ({
	summary,
	to,
	onPin,
	onUnpin,
	pinPending,
	onEdit,
	onDelete,
}) => {
	const { project, pinned, last_activity_at } = summary;
	const descriptionId = useId();
	return (
		<div className="group relative flex min-w-0 flex-col gap-3 rounded-lg border border-solid border-border bg-surface-secondary p-4 hover:bg-surface-tertiary has-[a:focus-visible]:ring-2 has-[a:focus-visible]:ring-content-link">
			<div className="flex size-8 shrink-0 items-center justify-center rounded-md border border-solid border-border bg-surface-secondary">
				<ChatProjectIcon project={project} className="size-4" />
			</div>
			<div className="flex flex-col gap-1">
				<h2 className="m-0 truncate text-sm font-semibold">
					<Link
						to={to}
						aria-describedby={descriptionId}
						title={project.name}
						className="text-content-primary no-underline outline-hidden after:absolute after:inset-0 after:rounded-lg"
					>
						{project.name}
					</Link>
				</h2>
				{project.description && (
					<p className="m-0 line-clamp-2 text-sm text-content-secondary wrap-anywhere">
						{project.description}
					</p>
				)}
			</div>
			<span id={descriptionId} hidden>
				{describeProject(summary)}
			</span>
			<div className="mt-auto flex items-center gap-3 text-xs text-content-secondary">
				<ActivityLabel summary={summary} />
				<ProjectMembers project={project} />
				{last_activity_at && (
					<time
						dateTime={last_activity_at}
						data-pixel="ignore"
						className="ml-auto shrink-0 tabular-nums"
					>
						<span aria-hidden="true">
							{shortRelativeTime(last_activity_at)}
						</span>
						<span className="sr-only">{relativeTime(last_activity_at)}</span>
					</time>
				)}
			</div>
			<ProjectCardActions
				project={project}
				pinned={pinned}
				pinPending={pinPending}
				onPin={onPin}
				onUnpin={onUnpin}
				onEdit={onEdit}
				onDelete={onDelete}
			/>
		</div>
	);
};

type ProjectCardActionsProps = Omit<ProjectCardProps, "summary" | "to"> & {
	readonly project: ChatProject;
	readonly pinned: boolean;
};

const ProjectCardActions: React.FC<ProjectCardActionsProps> = ({
	project,
	pinned,
	pinPending,
	onPin,
	onUnpin,
	onEdit,
	onDelete,
}) => {
	const actionsButtonRef = useRef<HTMLButtonElement>(null);
	// Edit and Delete open their dialog after the menu closes, or the closing
	// menu takes focus back from the dialog.
	const openPickedDialogRef = useRef<typeof onEdit>(undefined);
	return (
		<div className="absolute top-4 right-4 z-10 flex h-8 items-center">
			{pinned ? (
				<Tooltip>
					<TooltipTrigger asChild>
						<Button
							variant="subtle"
							size="icon"
							aria-label={`Unpin ${project.name}`}
							className="group/pin size-7 px-0"
							onClick={() => {
								onUnpin();
								actionsButtonRef.current?.focus();
							}}
						>
							<PinIcon className="group-hover/pin:hidden group-focus-visible/pin:hidden" />
							<PinOffIcon className="hidden group-hover/pin:block group-focus-visible/pin:block" />
						</Button>
					</TooltipTrigger>
					<TooltipContent side="bottom" align="end">
						Unpin project
					</TooltipContent>
				</Tooltip>
			) : (
				// Holds the pin's place so a double-click on Unpin misses the card link.
				<span className="flex size-7 items-center justify-center">
					<Spinner loading={pinPending} label={`Pinning ${project.name}`} />
				</span>
			)}
			<DropdownMenu>
				<DropdownMenuTrigger asChild>
					<Button
						ref={actionsButtonRef}
						variant="subtle"
						size="icon"
						aria-label={`Open project actions for ${project.name}`}
						className="size-7 px-0"
					>
						<EllipsisVerticalIcon />
					</Button>
				</DropdownMenuTrigger>
				<DropdownMenuContent
					align="end"
					onCloseAutoFocus={(event) => {
						const openDialog = openPickedDialogRef.current;
						openPickedDialogRef.current = undefined;
						if (openDialog) {
							event.preventDefault();
							openDialog(actionsButtonRef.current);
						}
					}}
				>
					<ProjectActionsMenuItems
						Item={DropdownMenuItem}
						Separator={DropdownMenuSeparator}
						onPin={pinned || pinPending ? undefined : onPin}
						onUnpin={pinned ? onUnpin : undefined}
						permissions={project.permissions}
						onEdit={() => {
							openPickedDialogRef.current = onEdit;
						}}
						onDelete={() => {
							openPickedDialogRef.current = onDelete;
						}}
					/>
				</DropdownMenuContent>
			</DropdownMenu>
		</div>
	);
};

type ProjectMembersProps = {
	readonly project: ChatProject;
};

const ownerOnlyLabel = "Only you";

const isOwnerOnly = (project: ChatProject) =>
	project.member_count === 1 && project.group_count === 0;

const ProjectMembers: React.FC<ProjectMembersProps> = ({ project }) => {
	if (isOwnerOnly(project)) {
		return (
			<span className="flex shrink-0 items-center">
				<LockIcon aria-hidden="true" className="size-3.5" />
				<span className="sr-only">{ownerOnlyLabel}</span>
			</span>
		);
	}
	return (
		<span className="flex min-w-0 items-center gap-1">
			<UsersIcon aria-hidden="true" className="size-3.5 shrink-0" />
			<span className="truncate tabular-nums">
				{formatProjectMembers(project)}
			</span>
		</span>
	);
};

const UnreadDot: React.FC = () => (
	<span className="size-2 rounded-full bg-content-link" />
);

type Activity = {
	readonly Icon?: React.ComponentType<{ className?: string }>;
	readonly iconClassName?: string;
	readonly label: string;
	readonly description: string;
};

const chatsNoun = (count: number) => (count === 1 ? "chat" : "chats");

const getActivity = ({
	own_chat_count,
	own_needs_attention,
	own_running,
	own_unread_count,
}: ChatProjectSummary): Activity => {
	if (own_needs_attention) {
		return {
			Icon: CircleAlertIcon,
			iconClassName: "text-highlight-orange",
			label: "Needs attention",
			description: "Needs attention",
		};
	}
	if (own_running) {
		return {
			Icon: runningStatus.icon,
			iconClassName: runningStatus.className,
			label: "Thinking",
			description: "Thinking",
		};
	}
	if (own_unread_count > 0) {
		return {
			Icon: UnreadDot,
			label: `${own_unread_count} unread`,
			description: `${own_unread_count} unread ${chatsNoun(own_unread_count)}`,
		};
	}
	if (own_chat_count > 0) {
		return {
			label: `${own_chat_count} read`,
			description: `${own_chat_count} read ${chatsNoun(own_chat_count)}`,
		};
	}
	return { label: "No chats", description: "No chats" };
};

const describeProject = (summary: ChatProjectWithSummary): string => {
	const { project, pinned, last_activity_at } = summary;
	const parts = [
		getActivity(summary).description,
		isOwnerOnly(project) ? ownerOnlyLabel : formatProjectMembers(project),
	];
	if (pinned) {
		parts.unshift("Pinned");
	}
	if (last_activity_at) {
		parts.push(`Last activity ${relativeTime(last_activity_at)}`);
	}
	return `${parts.join(". ")}.`;
};

type ActivityLabelProps = {
	readonly summary: ChatProjectSummary;
};

const ActivityLabel: React.FC<ActivityLabelProps> = ({ summary }) => {
	const { Icon, iconClassName, label } = getActivity(summary);
	return (
		<span className="flex min-w-0 items-center gap-1">
			{Icon && (
				<span aria-hidden="true" className="flex shrink-0 [&>svg]:size-3.5">
					<Icon className={iconClassName} />
				</span>
			)}
			<span className="truncate">{label}</span>
		</span>
	);
};
