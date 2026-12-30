import { getErrorMessage } from "#/api/errors";
import type {
	MinimalOrganization,
	UserOrganizationAISpend,
	WorkspaceQuota,
} from "#/api/typesGenerated";
import { DropdownMenuSeparator } from "#/components/DropdownMenu/DropdownMenu";
import type { WorkspaceQuotaPresentation } from "#/modules/dashboard/useWorkspaceQuotaUsage";
import { UserDropdownAISpend } from "./UserDropdownAISpend";
import { UserDropdownOrgSelect } from "./UserDropdownOrgSelect";
import { UserDropdownWorkspaceUsage } from "./UserDropdownWorkspaceUsage";
import type { getUserMenuSpend, ViewedSpend } from "./viewedSpend";

type UserDropdownUsageDetailsProps = {
	userOrganizations: readonly MinimalOrganization[];
	selectedOrganization: MinimalOrganization | undefined;
	onSelectedOrgIdChange: (orgId: string) => void;
	menuSpend: ReturnType<typeof getUserMenuSpend>;
	spend: ViewedSpend | null;
	spendError: unknown;
	workspaceQuota: WorkspaceQuota | undefined;
	workspaceUsage: WorkspaceQuotaPresentation | undefined;
	hasWorkspaceInfo: boolean;
};

export const UserDropdownUsageDetails: React.FC<
	UserDropdownUsageDetailsProps
> = (props) => {
	const showProfile = Boolean(
		props.menuSpend?.orgSelection || props.spend || props.hasWorkspaceInfo,
	);
	if (!showProfile) {
		return null;
	}

	return (
		<>
			<DropdownMenuSeparator />
			<OrganizationSelect {...props} />
			<AISpendDetails {...props} />
			<WorkspaceQuotaDetails {...props} />
		</>
	);
};

const OrganizationSelect: React.FC<UserDropdownUsageDetailsProps> = ({
	userOrganizations,
	selectedOrganization,
	onSelectedOrgIdChange,
	menuSpend,
	hasWorkspaceInfo,
}) => {
	const spendOrganizations = menuSpend?.orgSelection?.organizations;
	const organizations =
		spendOrganizations?.map((entry) => entry.organization) ?? userOrganizations;
	const showOrgSelect =
		selectedOrganization !== undefined &&
		((menuSpend?.orgSelection !== undefined && organizations.length > 1) ||
			(hasWorkspaceInfo && userOrganizations.length > 1));

	if (!showOrgSelect || !selectedOrganization) {
		return null;
	}

	const spendByOrganization = new Map(
		spendOrganizations?.map((entry): [string, UserOrganizationAISpend] => [
			entry.organization.id,
			entry,
		]) ?? [],
	);
	return (
		<UserDropdownOrgSelect
			organizations={organizations}
			selected={selectedOrganization}
			spendByOrganization={spendByOrganization}
			onSelectedOrgIdChange={onSelectedOrgIdChange}
		/>
	);
};

const AISpendDetails: React.FC<UserDropdownUsageDetailsProps> = ({
	menuSpend,
	spend,
	spendError,
}) => {
	if (!menuSpend || (!menuSpend.orgSelection && !spend)) {
		return null;
	}

	return (
		<>
			{spend ? (
				<UserDropdownAISpend
					{...spend}
					perOrganization={Boolean(menuSpend.orgSelection)}
					periodStart={menuSpend.period.period_start}
					periodEnd={menuSpend.period.period_end}
				/>
			) : (
				<div className="px-2 py-2 text-xs text-content-secondary">
					AI spend unavailable
				</div>
			)}
			{spendError && (
				<div className="px-2 pb-2 text-xs text-content-secondary">
					Couldn't refresh AI spend:{" "}
					{getErrorMessage(spendError, "Unknown error")}
				</div>
			)}
		</>
	);
};

const WorkspaceQuotaDetails: React.FC<UserDropdownUsageDetailsProps> = ({
	workspaceQuota,
	workspaceUsage,
	hasWorkspaceInfo,
}) => {
	if (!hasWorkspaceInfo || !workspaceQuota || !workspaceUsage) {
		return null;
	}

	return (
		<UserDropdownWorkspaceUsage
			{...workspaceUsage}
			budget={workspaceQuota.budget}
		/>
	);
};
