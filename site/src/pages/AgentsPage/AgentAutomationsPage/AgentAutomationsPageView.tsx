import { Building2Icon, CircleDotIcon, PlusIcon, UserIcon } from "lucide-react";
import { useQueryClient } from "react-query";
import type {
	AuthorizationResponse,
	ChatAutomation,
	Organization,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import { filterOptionsByText } from "#/components/Filter/FilterCombobox/filterQuery";
import type {
	FilterCategory,
	FilterOption,
} from "#/components/Filter/FilterCombobox/types";
import { toOrganizationFilterOptions } from "#/components/Filter/organizationOptions";
import {
	getMeUserFilterOptions,
	getUserFilterOptions,
} from "#/components/Filter/userOptions";
import { Loader } from "#/components/Loader/Loader";
import { PaginationAmount } from "#/components/PaginationWidget/PaginationAmount";
import { RetryButton } from "#/components/RetryButton/RetryButton";
import { StatusIndicatorDot } from "#/components/StatusIndicator/StatusIndicator";
import {
	Table,
	TableBody,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TableLoader } from "#/components/TableLoader/TableLoader";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { mobileViewportMediaQuery } from "#/utils/mobile";
import { AgentPageTitleBar } from "../components/AgentPageTitleBar";
import { LinkWithSearch } from "../components/LinkWithSearch";
import { SectionHeader } from "../components/SectionHeader";
import { AutomationActions } from "./AutomationActions";
import { AutomationItem } from "./AutomationItem";

const statusOptions: readonly FilterOption[] = [
	{
		label: "Enabled",
		value: "enabled",
		startIcon: <StatusIndicatorDot variant="success" />,
	},
	{
		label: "Disabled",
		value: "disabled",
		startIcon: <StatusIndicatorDot variant="inactive" />,
	},
];

type AgentAutomationsPageViewProps = {
	filter: Pick<UseFilterResult, "query" | "update">;
	now: number;
	automations: readonly ChatAutomation[];
	organizations: readonly Organization[];
	permissions: AuthorizationResponse | undefined;
	isCheckingPermissions: boolean;
	permissionsError: unknown;
	onRetryPermissions: () => void;
	onFocusLost: () => void;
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

type AutomationsFilterProps = Pick<
	AgentAutomationsPageViewProps,
	"filter" | "organizations"
>;

const AutomationsFilter: React.FC<AutomationsFilterProps> = ({
	filter,
	organizations,
}) => {
	const { user: me, permissions } = useAuthenticated();
	const queryClient = useQueryClient();
	const organizationOptions = toOrganizationFilterOptions(organizations);
	const filterCategories: readonly FilterCategory[] = [
		{
			key: "owner",
			optionsKey: `automations.owner.${me.id}.${permissions.viewAllUsers}`,
			label: "Owner",
			singleSelect: true,
			icon: <UserIcon />,
			getOptions: permissions.viewAllUsers
				? (query) => getUserFilterOptions(query, me, queryClient)
				: (query) => getMeUserFilterOptions(query, me),
		},
		{
			key: "organization",
			optionsKey: `automations.organization.${organizationOptions.map(({ value }) => value).join(",")}`,
			label: "Organization",
			icon: <Building2Icon />,
			multiSelect: true,
			hideWhenSingleOption: true,
			getOptions: async (query) =>
				filterOptionsByText(organizationOptions, query),
		},
		{
			key: "status",
			optionsKey: "automations.status",
			label: "Status",
			singleSelect: true,
			icon: <CircleDotIcon />,
			inlineOptions: true,
			inlineOptionsIcons: true,
			getOptions: async (query) => filterOptionsByText(statusOptions, query),
		},
	];
	return (
		<FilterCombobox
			value={filter.query}
			onChange={filter.update}
			categories={filterCategories}
			placeholder="Search and filter automations…"
			className="w-full min-w-0 self-start sm:w-auto sm:min-w-lg sm:max-w-full"
		/>
	);
};

/** Renders a filterable automation list alongside per-organization load errors. */
export const AgentAutomationsPageView: React.FC<
	AgentAutomationsPageViewProps
> = ({
	filter,
	now,
	automations,
	organizations,
	permissions,
	isCheckingPermissions,
	permissionsError,
	onRetryPermissions,
	onFocusLost,
	isLoading,
	loadErrors,
	onRetry,
	onMenuTrigger,
	onDeleteAutomation,
}) => {
	const isMobile = useMediaQuery(mobileViewportMediaQuery);
	const organizationsById = new Map(organizations.map((org) => [org.id, org]));
	return (
		<div className="flex flex-col gap-2 sm:gap-8">
			<AutomationsHeader isMobile={isMobile} />
			<div className="flex flex-col gap-4 max-sm:px-3 max-sm:pb-4">
				<AutomationErrors
					loadErrors={loadErrors}
					onRetry={onRetry}
					permissionsError={permissionsError}
					isCheckingPermissions={isCheckingPermissions}
					onRetryPermissions={onRetryPermissions}
				/>
				<AutomationsFilter filter={filter} organizations={organizations} />
				{(automations.length > 0 || isLoading || loadErrors.length === 0) && (
					<AutomationResults
						isMobile={isMobile}
						isFiltered={filter.query.trim() !== ""}
						isLoading={isLoading}
						count={automations.length}
						showCount={!isLoading && loadErrors.length === 0}
					>
						{automations.map((automation) => (
							<AutomationItem
								key={automation.id}
								automation={automation}
								organization={organizationsById.get(automation.organization_id)}
								showOrganization={organizations.length > 1}
								now={now}
								isMobile={isMobile}
								onFocusLost={onFocusLost}
								actions={
									<AutomationActions
										variant={isMobile ? "card" : "list"}
										automation={automation}
										permissions={permissions}
										isCheckingPermissions={isCheckingPermissions}
										onMenuTrigger={onMenuTrigger}
										onDeleteAutomation={onDeleteAutomation}
										onFocusLost={onFocusLost}
									/>
								}
							/>
						))}
					</AutomationResults>
				)}
			</div>
		</div>
	);
};

type AutomationErrorsProps = Pick<
	AgentAutomationsPageViewProps,
	| "loadErrors"
	| "onRetry"
	| "permissionsError"
	| "isCheckingPermissions"
	| "onRetryPermissions"
>;

const AutomationErrors: React.FC<AutomationErrorsProps> = ({
	loadErrors,
	onRetry,
	permissionsError,
	isCheckingPermissions,
	onRetryPermissions,
}) => (
	<>
		{Boolean(permissionsError) && (
			<div role="alert" className="flex flex-col gap-2">
				<p className="m-0 text-sm text-content-secondary">
					Could not load automation permissions.
				</p>
				<ErrorAlert
					role="none"
					error={permissionsError}
					showDebugDetail={false}
					actions={
						<RetryButton
							size="sm"
							variant="outline"
							aria-label="Retry loading automation permissions"
							isRetrying={isCheckingPermissions}
							onRetry={onRetryPermissions}
						/>
					}
				/>
			</div>
		)}
		{loadErrors.map(({ organization, error, isRetrying }) => (
			<div key={organization.id} role="alert" className="flex flex-col gap-2">
				<p className="m-0 text-sm text-content-secondary">
					Could not load automations for{" "}
					{organization.display_name || organization.name}.
				</p>
				<ErrorAlert
					role="none"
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
	</>
);

type AutomationsHeaderProps = { isMobile: boolean };

const AutomationsHeader: React.FC<AutomationsHeaderProps> = ({ isMobile }) => {
	const badge = (
		<Badge variant="purple" className="max-sm:h-6 max-sm:text-2xs">
			Experimental
		</Badge>
	);
	const action = (
		<Button
			asChild
			variant={isMobile ? "outline" : "default"}
			size={isMobile ? "icon" : "lg"}
		>
			<LinkWithSearch
				pathname="/agents/automations/new"
				aria-label="Create automation"
			>
				<PlusIcon />
				{!isMobile && "Create automation"}
			</LinkWithSearch>
		</Button>
	);
	if (isMobile) {
		return (
			<AgentPageTitleBar className="flex items-center gap-2 max-sm:pl-12 max-sm:pr-3">
				<h2 className="m-0 text-2xl font-semibold text-content-primary max-[360px]:text-xl">
					Automations
				</h2>
				{badge}
				<div className="ml-auto">{action}</div>
			</AgentPageTitleBar>
		);
	}
	return (
		<SectionHeader
			label={<span className="block text-2xl font-semibold">Automations</span>}
			description="Manage automations for your agents."
			badge={badge}
			action={action}
		/>
	);
};

type AutomationResultsProps = {
	isMobile: boolean;
	isFiltered: boolean;
	isLoading: boolean;
	count: number;
	showCount: boolean;
	children: React.ReactNode;
};

const AutomationResults: React.FC<AutomationResultsProps> = ({
	isMobile,
	isFiltered,
	isLoading,
	count,
	showCount,
	children,
}) => {
	const isEmpty = count === 0 && !isLoading;
	const empty = isFiltered
		? {
				message: "No matching automations",
				description: "Try adjusting your search or filters.",
			}
		: {
				message: "No automations yet",
				description: "Your automations will appear here.",
			};
	if (isMobile) {
		if (isEmpty) return <EmptyState {...empty} />;
		return (
			<>
				{showCount && (
					<PaginationAmount
						paginationUnitLabel={{
							singular: "automation",
							plural: "automations",
						}}
						limit={count}
						totalRecords={count}
						currentOffsetStart={1}
						className="h-auto max-sm:mb-2"
					/>
				)}
				{/* Keep list semantics in Safari. The flex items suppress the markers. */}
				<ul
					aria-label="Automations"
					className="m-0 flex list-disc flex-col gap-3 p-0 empty:hidden"
				>
					{children}
				</ul>
				{isLoading && <Loader label="Loading automations" />}
			</>
		);
	}
	return (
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
					<TableHead>Name</TableHead>
					<TableHead>Owner</TableHead>
					<TableHead>Schedule</TableHead>
					<TableHead>Last run</TableHead>
					<TableHead>Enabled</TableHead>
					<TableHead>
						<span className="sr-only">Actions</span>
					</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody size="lg">
				{isEmpty && <TableEmpty {...empty} />}
				{children}
				{isLoading && <TableLoader />}
			</TableBody>
		</Table>
	);
};
