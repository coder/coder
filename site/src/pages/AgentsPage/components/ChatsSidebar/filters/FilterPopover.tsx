import { cn } from "cn";
import {
	CalendarIcon,
	DotIcon,
	FilterIcon,
	type LucideIcon,
	MessagesSquareIcon,
	RotateCcwIcon,
} from "lucide-react";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuCheckboxItem,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuLabel,
	DropdownMenuRadioGroup,
	DropdownMenuRadioItem,
	DropdownMenuSeparator,
	DropdownMenuSub,
	DropdownMenuSubContent,
	DropdownMenuSubTrigger,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import {
	AGENT_CHAT_STATUS_ORDER,
	AGENT_PR_STATUS_ORDER,
	AGENT_SOURCE_ORDER,
	AGENT_WORKSPACE_FILTER_ORDER,
	type AgentChatStatusFilter,
	type AgentPRStatusFilter,
	type AgentSidebarFilters,
	type AgentSidebarGroupBy,
	type AgentSourceFilter,
	type AgentWorkspaceFilter,
	DEFAULT_AGENT_SIDEBAR_FILTERS,
	getSidebarChatListInput,
} from "../../../utils/agentSidebarFilters";
import { getChatStatusDisplay } from "../tree/statusConfig";

const PR_STATUS_LABELS: Record<AgentPRStatusFilter, string> = {
	draft: "Draft",
	open: "Open",
	merged: "Merged",
	closed: "Closed",
	none: "No PR",
};

const GROUP_OPTIONS: readonly Readonly<{
	value: AgentSidebarGroupBy;
	label: string;
	icon: LucideIcon;
}>[] = [
	{ value: "date", label: "Date", icon: CalendarIcon },
	{ value: "chat_status", label: "Status", icon: MessagesSquareIcon },
];

const SOURCE_LABELS: Record<AgentSourceFilter, string> = {
	created_by_me: "Created by me",
	shared_with_me: "Shared with me",
};

const CHAT_STATUS_OPTIONS = AGENT_CHAT_STATUS_ORDER.map((status) => ({
	value: status,
	label: getChatStatusDisplay(status).label,
}));

const SOURCE_OPTIONS = AGENT_SOURCE_ORDER.map((source) => ({
	value: source,
	label: SOURCE_LABELS[source],
}));

const WORKSPACE_LABELS: Record<AgentWorkspaceFilter, string> = {
	attached: "Attached",
	none: "No workspace",
};

type FilterPopoverProps = {
	readonly filters: AgentSidebarFilters;
	readonly onFiltersChange: (filters: AgentSidebarFilters) => void;
	readonly triggerRef?: (element: HTMLButtonElement | null) => void;
};

const haveSameSelections = <T extends string>(
	left: readonly T[],
	right: readonly T[],
): boolean => {
	return (
		left.length === right.length && left.every((value) => right.includes(value))
	);
};

// Selecting a value would otherwise dismiss the menu before the next toggle.
const keepMenuOpen = (event: Event) => {
	event.preventDefault();
};

const FilterSubmenuCheckboxItem: React.FC<
	React.ComponentProps<typeof DropdownMenuCheckboxItem>
> = ({ className, ...props }) => (
	<DropdownMenuCheckboxItem
		className={cn(
			"pl-9 pr-2 [&>span]:left-2 [&>span]:right-auto [&>span]:size-icon-sm [&>span]:rounded-xs [&>span]:border [&>span]:border-border-control [&>span]:bg-surface-primary",
			"data-[state=checked]:[&>span]:border-surface-invert-primary data-[state=checked]:[&>span]:bg-surface-invert-primary data-[state=checked]:[&>span]:text-content-invert",
			"[&>span_svg]:stroke-[2.5]",
			className,
		)}
		{...props}
	/>
);

const FilterSubmenu: React.FC<{
	readonly label: string;
	readonly summary?: boolean;
	readonly children: React.ReactNode;
}> = ({ label, summary, children }) => (
	<DropdownMenuSub>
		<DropdownMenuSubTrigger>
			<span className="min-w-0 flex-1 truncate">{label}</span>
			{summary ? (
				<span className="max-w-36 truncate font-normal -mr-2">
					<DotIcon />
				</span>
			) : null}
		</DropdownMenuSubTrigger>
		<DropdownMenuSubContent className="min-w-48">
			{children}
		</DropdownMenuSubContent>
	</DropdownMenuSub>
);

export const FilterPopover: React.FC<FilterPopoverProps> = ({
	filters,
	onFiltersChange,
	triggerRef,
}) => {
	const setGroupBy = (value: string) => {
		if (value !== "date" && value !== "chat_status") {
			return;
		}
		onFiltersChange({ ...filters, groupBy: value });
	};

	const setPRStatus = (status: AgentPRStatusFilter, checked: boolean) => {
		const selected = new Set(filters.prStatuses);
		if (checked) {
			selected.add(status);
		} else {
			selected.delete(status);
		}
		onFiltersChange({
			...filters,
			prStatuses: AGENT_PR_STATUS_ORDER.filter((value) => selected.has(value)),
		});
	};

	const setChatStatus = (status: AgentChatStatusFilter, checked: boolean) => {
		const selected = new Set(filters.chatStatuses);
		if (checked) {
			selected.add(status);
		} else {
			selected.delete(status);
		}
		onFiltersChange({
			...filters,
			chatStatuses:
				selected.size === 0
					? DEFAULT_AGENT_SIDEBAR_FILTERS.chatStatuses
					: AGENT_CHAT_STATUS_ORDER.filter((value) => selected.has(value)),
		});
	};

	const setSource = (source: AgentSourceFilter, checked: boolean) => {
		const nextSources = checked
			? AGENT_SOURCE_ORDER.filter(
					(value) => value === source || filters.sources.includes(value),
				)
			: filters.sources.filter((value) => value !== source);

		onFiltersChange({
			...filters,
			sources:
				nextSources.length === 0
					? DEFAULT_AGENT_SIDEBAR_FILTERS.sources
					: nextSources,
		});
	};

	const setWorkspace = (workspace: AgentWorkspaceFilter, checked: boolean) => {
		const selected = new Set(filters.workspaces);
		if (checked) {
			selected.add(workspace);
		} else {
			selected.delete(workspace);
		}
		onFiltersChange({
			...filters,
			workspaces: AGENT_WORKSPACE_FILTER_ORDER.filter((value) =>
				selected.has(value),
			),
		});
	};

	const prSummary = !haveSameSelections(
		filters.prStatuses,
		DEFAULT_AGENT_SIDEBAR_FILTERS.prStatuses,
	);
	const chatSummary = !haveSameSelections(
		filters.chatStatuses,
		DEFAULT_AGENT_SIDEBAR_FILTERS.chatStatuses,
	);
	const sourceSummary = !haveSameSelections(
		filters.sources,
		DEFAULT_AGENT_SIDEBAR_FILTERS.sources,
	);
	const workspaceSummary =
		getSidebarChatListInput(filters).workspace !== undefined;
	const modifiedFilterCount = [
		prSummary,
		chatSummary,
		sourceSummary,
		workspaceSummary,
		filters.unread,
		filters.archiveStatus !== DEFAULT_AGENT_SIDEBAR_FILTERS.archiveStatus,
	].filter(Boolean).length;

	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<Button
					ref={triggerRef}
					variant="subtle"
					size="icon"
					aria-label="Filter agents"
				>
					<FilterIcon />
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent
				align="start"
				side="bottom"
				aria-label="Filter agents"
				className="min-w-56"
			>
				<DropdownMenuSub>
					<DropdownMenuSubTrigger>
						<div className="flex items-center justify-between gap-2 flex-1">
							<span>Grouped by</span>
							<span className="text-content-primary">
								{GROUP_OPTIONS.find((o) => o.value === filters.groupBy)?.label}
							</span>
						</div>
					</DropdownMenuSubTrigger>
					<DropdownMenuSubContent>
						<DropdownMenuRadioGroup
							value={filters.groupBy}
							onValueChange={setGroupBy}
						>
							{GROUP_OPTIONS.map((option) => {
								const Icon = option.icon;
								return (
									<DropdownMenuRadioItem
										key={option.value}
										value={option.value}
										className="gap-2 [&>svg]:size-icon-sm"
										onSelect={keepMenuOpen}
									>
										<Icon />
										{option.label}
									</DropdownMenuRadioItem>
								);
							})}
						</DropdownMenuRadioGroup>
					</DropdownMenuSubContent>
				</DropdownMenuSub>

				<DropdownMenuSeparator />

				<DropdownMenuLabel>
					<span>
						{modifiedFilterCount === 1 ? "Filter" : "Filters"}
						{modifiedFilterCount > 0 && ` (${modifiedFilterCount})`}
					</span>
				</DropdownMenuLabel>
				<FilterSubmenu label="PR status" summary={prSummary}>
					{AGENT_PR_STATUS_ORDER.map((status) => (
						<FilterSubmenuCheckboxItem
							key={status}
							checked={filters.prStatuses.includes(status)}
							onCheckedChange={(checked) =>
								setPRStatus(status, checked === true)
							}
							onSelect={keepMenuOpen}
						>
							{PR_STATUS_LABELS[status]}
						</FilterSubmenuCheckboxItem>
					))}
				</FilterSubmenu>

				<FilterSubmenu label="Chat status" summary={chatSummary}>
					{CHAT_STATUS_OPTIONS.map((option) => (
						<FilterSubmenuCheckboxItem
							key={option.value}
							checked={filters.chatStatuses.includes(option.value)}
							onCheckedChange={(checked) =>
								setChatStatus(option.value, checked === true)
							}
							onSelect={keepMenuOpen}
						>
							{option.label}
						</FilterSubmenuCheckboxItem>
					))}
				</FilterSubmenu>

				<FilterSubmenu label="Source" summary={sourceSummary}>
					{SOURCE_OPTIONS.map((option) => (
						<FilterSubmenuCheckboxItem
							key={option.value}
							checked={filters.sources.includes(option.value)}
							onCheckedChange={(checked) =>
								setSource(option.value, checked === true)
							}
							onSelect={keepMenuOpen}
						>
							{option.label}
						</FilterSubmenuCheckboxItem>
					))}
				</FilterSubmenu>

				<FilterSubmenu label="Workspace" summary={workspaceSummary}>
					{AGENT_WORKSPACE_FILTER_ORDER.map((value) => (
						<FilterSubmenuCheckboxItem
							key={value}
							checked={filters.workspaces.includes(value)}
							onCheckedChange={(checked) =>
								setWorkspace(value, checked === true)
							}
							onSelect={keepMenuOpen}
						>
							{WORKSPACE_LABELS[value]}
						</FilterSubmenuCheckboxItem>
					))}
				</FilterSubmenu>

				<DropdownMenuCheckboxItem
					checked={filters.unread}
					onCheckedChange={(checked) =>
						onFiltersChange({ ...filters, unread: checked === true })
					}
					onSelect={keepMenuOpen}
					className="[&>span]:right-3.5"
				>
					Unread
				</DropdownMenuCheckboxItem>
				<DropdownMenuRadioGroup
					aria-label="Chat archive status"
					value={filters.archiveStatus}
					onValueChange={(value) => {
						if (value === "active" || value === "archived") {
							onFiltersChange({ ...filters, archiveStatus: value });
						}
					}}
					className="mt-2 flex gap-1 rounded-sm bg-surface-secondary"
				>
					{["active", "archived"].map((status) => (
						<DropdownMenuRadioItem
							key={status}
							value={status}
							onSelect={keepMenuOpen}
							className="flex-1 justify-center rounded-sm px-2 py-0.5 data-[state=checked]:bg-surface-tertiary focus-visible:ring-2 focus-visible:ring-content-link [&>span]:hidden"
						>
							{status === "active" ? "Active" : "Archived"}
						</DropdownMenuRadioItem>
					))}
				</DropdownMenuRadioGroup>
				<DropdownMenuSeparator />
				<DropdownMenuItem
					className="justify-center"
					disabled={modifiedFilterCount === 0}
					onSelect={(event) => {
						keepMenuOpen(event);
						onFiltersChange({
							...DEFAULT_AGENT_SIDEBAR_FILTERS,
							groupBy: filters.groupBy,
						});
					}}
				>
					<RotateCcwIcon />
					Reset filters
				</DropdownMenuItem>
			</DropdownMenuContent>
		</DropdownMenu>
	);
};
