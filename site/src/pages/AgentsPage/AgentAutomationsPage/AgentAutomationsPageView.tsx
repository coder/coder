import cronstrue from "cronstrue";
import {
	CalendarClockIcon,
	CircleDotIcon,
	EllipsisVerticalIcon,
	MessagesSquareIcon,
	PencilIcon,
	PlayIcon,
	PlusIcon,
	RadioIcon,
	TrashIcon,
	UserIcon,
} from "lucide-react";
import { useRef, useState } from "react";
import { Link } from "react-router";
import type { ChatAutomation, Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import {
	extractFreeText,
	filterOptionsByText,
} from "#/components/Filter/FilterCombobox/filterQuery";
import type {
	FilterCategory,
	FilterOption,
} from "#/components/Filter/FilterCombobox/types";
import { parseFilterQuery } from "#/components/Filter/filterQuery";
import { RetryButton } from "#/components/RetryButton/RetryButton";
import {
	StatusIndicator,
	StatusIndicatorDot,
} from "#/components/StatusIndicator/StatusIndicator";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TableLoader } from "#/components/TableLoader/TableLoader";
import { SectionHeader } from "../components/SectionHeader";

const automationOwnerName = (owner: ChatAutomation["owner"]) =>
	owner.name || owner.username || "Unknown";

const automationStatus = (automation: ChatAutomation) =>
	automation.enabled ? "enabled" : "disabled";

const triggerLabel = (automation: ChatAutomation) => {
	if (automation.kind === "mcp_event") {
		return "MCP event";
	}
	return automation.schedule_cron
		? cronstrue.toString(automation.schedule_cron, {
				throwExceptionOnParseError: false,
			})
		: "Schedule unavailable";
};

const automationStatuses = {
	enabled: { label: "Enabled", variant: "success" },
	disabled: { label: "Disabled", variant: "inactive" },
} as const;

const statusOptions: readonly FilterOption[] = Object.entries(
	automationStatuses,
).map(([value, { label, variant }]) => ({
	label,
	value,
	startIcon: <StatusIndicatorDot variant={variant} size="md" />,
}));

type AgentAutomationsPageViewProps = {
	automations: readonly ChatAutomation[];
	organizations: readonly Organization[];
	isLoading: boolean;
	loadErrors: readonly {
		organization: Organization;
		error: unknown;
		isRetrying: boolean;
	}[];
	onRetry: (organizationId: string) => void;
	onMenuTrigger: React.ReactEventHandler<HTMLButtonElement>;
	onDeleteAutomation: (automation: ChatAutomation) => void;
};

/** Renders a filterable automation list alongside per-organization load errors. */
export const AgentAutomationsPageView: React.FC<
	AgentAutomationsPageViewProps
> = ({
	automations,
	organizations,
	isLoading,
	loadErrors,
	onRetry,
	onMenuTrigger,
	onDeleteAutomation,
}) => {
	const [filterQuery, setFilterQuery] = useState("");
	const ownersByUsername = new Map(
		automations.map(({ owner }) => [owner.username, owner]),
	);
	const ownerOptions: readonly FilterOption[] = Array.from(
		ownersByUsername.values(),
		(owner) => {
			const ownerName = automationOwnerName(owner);
			return {
				label: ownerName,
				value: owner.username,
				startIcon: (
					<Avatar size="sm" fallback={ownerName} src={owner.avatar_url} />
				),
			};
		},
	);
	const filterCategories: readonly FilterCategory[] = [
		{
			key: "owner",
			optionsKey: `automations.owner.${JSON.stringify([...ownersByUsername.values()])}`,
			label: "Owner",
			singleSelect: true,
			icon: <UserIcon />,
			getOptions: async (query) => [
				...filterOptionsByText(ownerOptions, query),
			],
		},
		{
			key: "status",
			optionsKey: "automations.status",
			label: "Status",
			singleSelect: true,
			icon: <CircleDotIcon />,
			inlineOptions: true,
			inlineOptionsIcons: true,
			getOptions: async (query) => [
				...filterOptionsByText(statusOptions, query),
			],
		},
	];
	const filterValues = parseFilterQuery(filterQuery);
	const normalizedQuery = extractFreeText(filterQuery, [
		"owner",
		"status",
	]).toLocaleLowerCase("en-US");
	const filteredAutomations = automations.filter((automation) => {
		const matchesSearch = [
			automation.name,
			automation.prompt,
			automationOwnerName(automation.owner),
			`${triggerLabel(automation)} ${automation.schedule_time_zone ?? ""}`,
			automation.event?.event_name ?? "",
		].some((value) =>
			value.toLocaleLowerCase("en-US").includes(normalizedQuery),
		);
		const matchesStatus =
			filterValues.status === undefined ||
			automationStatus(automation) === filterValues.status;
		const matchesOwner =
			filterValues.owner === undefined ||
			automation.owner.username === filterValues.owner;

		return matchesSearch && matchesStatus && matchesOwner;
	});
	const hasActiveFilters = filterQuery.trim() !== "";

	return (
		<div className="flex flex-col gap-8">
			<SectionHeader
				label="Automations"
				description="Manage automations for your agents."
				badge={<Badge variant="purple">Experimental</Badge>}
				action={
					<Button asChild>
						<Link to="/agents/automations/new">
							<PlusIcon />
							Create automation
						</Link>
					</Button>
				}
			/>
			<div className="flex flex-col gap-4">
				<p className="m-0 text-sm text-content-secondary">
					This preview supports creating scheduled automations and viewing or
					deleting automations. Editing, manual runs, and changing an existing
					automation’s enabled state are not available in this UI yet.
				</p>
				{loadErrors.map(({ organization, error, isRetrying }) => (
					<div key={organization.id} className="flex flex-col gap-2">
						<p className="m-0 text-sm text-content-secondary">
							Could not load automations for{" "}
							{organization.display_name || organization.name}.
						</p>
						<ErrorAlert
							error={error}
							showDebugDetail={false}
							actions={
								<RetryButton
									size="sm"
									variant="outline"
									aria-label={`Retry loading automations for ${organization.display_name || organization.name}`}
									isRetrying={isRetrying}
									onRetry={() => onRetry(organization.id)}
								/>
							}
						/>
					</div>
				))}
				<FilterCombobox
					value={filterQuery}
					onChange={setFilterQuery}
					categories={filterCategories}
					placeholder="Search and filter automations…"
					className="w-full min-w-0 self-start sm:w-auto sm:min-w-lg sm:max-w-full"
				/>
				{(automations.length > 0 || isLoading || loadErrors.length === 0) && (
					<Table
						aria-label="Automations"
						wrapperProps={{
							tabIndex: 0,
							role: "region",
							"aria-label": "Automations table",
						}}
					>
						<TableHeader>
							<TableRow>
								<TableHead>Status</TableHead>
								<TableHead>Name</TableHead>
								<TableHead>Owner</TableHead>
								{organizations.length > 1 && (
									<TableHead>Organization</TableHead>
								)}
								<TableHead>Trigger</TableHead>
								<TableHead>
									<span className="sr-only">Actions</span>
								</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody size="lg">
							{filteredAutomations.length === 0 &&
								!isLoading &&
								(hasActiveFilters || loadErrors.length === 0) && (
									<TableEmpty
										message={
											hasActiveFilters
												? "No matching automations"
												: "No automations yet"
										}
										description={
											hasActiveFilters
												? "Try adjusting your search or filters."
												: "Your automations will appear here."
										}
									/>
								)}
							{filteredAutomations.map((automation) => (
								<AutomationRow
									key={automation.id}
									automation={automation}
									organization={organizations.find(
										(org) => org.id === automation.organization_id,
									)}
									showOrganization={organizations.length > 1}
									onMenuTrigger={onMenuTrigger}
									onDeleteAutomation={onDeleteAutomation}
								/>
							))}
							{isLoading && <TableLoader />}
						</TableBody>
					</Table>
				)}
			</div>
		</div>
	);
};

type AutomationRowProps = {
	automation: ChatAutomation;
	organization: Organization | undefined;
	showOrganization: boolean;
	onMenuTrigger: React.ReactEventHandler<HTMLButtonElement>;
	onDeleteAutomation: (automation: ChatAutomation) => void;
};

const AutomationRow: React.FC<AutomationRowProps> = ({
	automation,
	organization,
	showOrganization,
	onMenuTrigger,
	onDeleteAutomation,
}) => {
	const deleteSelectedRef = useRef(false);
	const status = automationStatuses[automationStatus(automation)];
	const ownerName = automationOwnerName(automation.owner);

	return (
		<TableRow>
			<TableCell className="w-0">
				<StatusIndicator
					variant={status.variant}
					className="text-content-primary"
				>
					<StatusIndicatorDot />
					{status.label}
				</StatusIndicator>
			</TableCell>
			<TableCell className="w-full min-w-48 max-w-0">
				<div className="truncate text-content-primary" title={automation.name}>
					{automation.name}
				</div>
				<p className="m-0 truncate" title={automation.prompt}>
					{automation.prompt}
				</p>
			</TableCell>
			<TableCell className="w-40 max-w-40">
				<div className="flex items-center gap-2">
					<Avatar
						size="sm"
						fallback={ownerName}
						src={automation.owner.avatar_url}
					/>
					<span className="truncate text-content-primary">{ownerName}</span>
				</div>
			</TableCell>
			{showOrganization && (
				<TableCell className="max-w-40 truncate">
					{organization?.display_name || organization?.name || "Unknown"}
				</TableCell>
			)}
			<TableCell className="min-w-48 max-w-64">
				<div className="flex items-start gap-3">
					{automation.kind === "mcp_event" ? (
						<RadioIcon className="mt-0.5 size-4 shrink-0" />
					) : (
						<CalendarClockIcon className="mt-0.5 size-4 shrink-0" />
					)}
					<div className="min-w-0">
						<div className="text-content-primary">
							{triggerLabel(automation)}
						</div>
						<div className="break-words">
							{automation.kind === "mcp_event"
								? automation.event?.event_name || "Event unavailable"
								: automation.schedule_time_zone || "Unknown time zone"}
						</div>
					</div>
				</div>
			</TableCell>
			<TableCell className="w-0">
				<DropdownMenu>
					<DropdownMenuTrigger asChild>
						<Button
							size="icon"
							variant="subtle"
							aria-label={`More actions for ${automation.name}`}
							onPointerDown={onMenuTrigger}
							onKeyDown={onMenuTrigger}
						>
							<EllipsisVerticalIcon aria-hidden="true" />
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
							}
						}}
					>
						<DropdownMenuItem disabled>
							<PlayIcon />
							Run now
						</DropdownMenuItem>
						{automation.target_mode === "existing_chat" &&
							automation.target_chat && (
								<DropdownMenuItem asChild>
									<Link
										to={`/agents/${encodeURIComponent(automation.target_chat.id)}`}
									>
										<MessagesSquareIcon />
										View chat
									</Link>
								</DropdownMenuItem>
							)}
						<DropdownMenuItem disabled>
							<PencilIcon />
							Edit
						</DropdownMenuItem>
						<DropdownMenuSeparator />
						<DropdownMenuItem
							className="text-content-destructive focus:text-content-destructive"
							onSelect={() => {
								deleteSelectedRef.current = true;
							}}
						>
							<TrashIcon />
							Delete&hellip;
						</DropdownMenuItem>
					</DropdownMenuContent>
				</DropdownMenu>
			</TableCell>
		</TableRow>
	);
};
