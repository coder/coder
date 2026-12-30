import { useState } from "react";
import { useQuery } from "react-query";
import { meAISpend, meOrganizationsAISpend } from "#/api/queries/users";
import type * as TypesGen from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import {
	getMemberOrganizations,
	useDashboard,
} from "#/modules/dashboard/useDashboard";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import {
	getWorkspaceQuotaPresentation,
	useWorkspaceQuotaUsage,
} from "#/modules/dashboard/useWorkspaceQuotaUsage";
import { SeverityBadge, severityIndicators } from "./severityIndicators";
import { UserDropdownContent } from "./UserDropdownContent";
import { UserDropdownPremiumTrialCTA } from "./UserDropdownPremiumTrialCTA";
import { UserDropdownUsageDetails } from "./UserDropdownUsageDetails";
import { getSpendSeverity, getUserMenuSpend } from "./viewedSpend";

type UserDropdownProps = {
	user: TypesGen.User;
	buildInfo?: TypesGen.BuildInfoResponse;
	supportLinks: readonly TypesGen.LinkConfig[];
	codernautsEnabled?: boolean;
	onSignOut: () => void;
	canViewLicenses: boolean;
	avatarSize: "sm" | "lg";
};

export const UserDropdown: React.FC<UserDropdownProps> = ({
	buildInfo,
	user,
	supportLinks,
	codernautsEnabled,
	onSignOut,
	canViewLicenses,
	avatarSize,
}) => {
	const aibridgeVisible = Boolean(useFeatureVisibility().aibridge);
	const { organizations: dashboardOrganizations } = useDashboard();
	const userOrganizations = getMemberOrganizations(
		dashboardOrganizations,
		user,
	);
	const siteWideQuery = useQuery({
		...meAISpend(),
		enabled: aibridgeVisible,
	});
	const byOrganizationQuery = useQuery({
		...meOrganizationsAISpend(),
		enabled: aibridgeVisible,
	});
	const [selectedOrgId, setSelectedOrgId] = useState<string>();

	// A failed poll keeps the last spend and the open selector on screen, with
	// the error beside them.
	const menuSpend = aibridgeVisible
		? getUserMenuSpend(
				siteWideQuery.data,
				byOrganizationQuery.data,
				selectedOrgId,
			)
		: undefined;
	const selectedOrganization = getSelectedOrganization(
		userOrganizations,
		selectedOrgId,
		menuSpend,
	);
	const workspaceUsageQuery = useWorkspaceQuotaUsage(
		selectedOrganization?.name ?? "",
		user.username,
		{ includeCountWhenUnused: true },
	);
	const workspaceUsage = getWorkspaceUsage(workspaceUsageQuery);
	const hasWorkspaceInfo = hasWorkspaceQuotaInfo(workspaceUsageQuery);
	const spend = menuSpend?.spend ?? null;
	const error = getSpendError(
		menuSpend,
		byOrganizationQuery.error,
		siteWideQuery.error,
	);
	const indicator = severityIndicators[getSpendSeverity(spend)];

	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<button
					type="button"
					className="relative bg-transparent cursor-pointer p-0"
				>
					<UserDropdownTriggerContent
						user={user}
						avatarSize={avatarSize}
						indicator={indicator}
					/>
				</button>
			</DropdownMenuTrigger>

			<DropdownMenuContent align="end" className="w-65">
				<UserDropdownContent
					user={user}
					buildInfo={buildInfo}
					profileExtra={
						<UserDropdownUsageDetails
							userOrganizations={userOrganizations}
							selectedOrganization={selectedOrganization}
							onSelectedOrgIdChange={setSelectedOrgId}
							menuSpend={menuSpend}
							spend={spend}
							spendError={error}
							workspaceQuota={workspaceUsageQuery.quota}
							workspaceUsage={workspaceUsage}
							hasWorkspaceInfo={hasWorkspaceInfo}
						/>
					}
					supportLinks={supportLinks}
					codernautsEnabled={codernautsEnabled}
					onSignOut={onSignOut}
					trialCta={
						<UserDropdownPremiumTrialCTA canViewLicenses={canViewLicenses} />
					}
				/>
			</DropdownMenuContent>
		</DropdownMenu>
	);
};

type UserDropdownTriggerContentProps = {
	user: TypesGen.User;
	avatarSize: "sm" | "lg";
	indicator:
		| React.ComponentProps<typeof SeverityBadge>["indicator"]
		| undefined;
};

const UserDropdownTriggerContent: React.FC<UserDropdownTriggerContentProps> = ({
	user,
	avatarSize,
	indicator,
}) => (
	<>
		<Avatar fallback={user.username} src={user.avatar_url} size={avatarSize} />
		<span className="sr-only">
			{indicator ? `User menu. ${indicator.label}` : "User menu"}
		</span>
		{indicator && (
			<SeverityBadge
				indicator={indicator}
				className="absolute -top-2 -right-2"
			/>
		)}
	</>
);

function getSelectedOrganization(
	organizations: readonly TypesGen.Organization[],
	selectedOrgId: string | undefined,
	menuSpend: ReturnType<typeof getUserMenuSpend>,
) {
	return (
		organizations.find((organization) => organization.id === selectedOrgId) ??
		menuSpend?.orgSelection?.shown.organization ??
		organizations.find((organization) => organization.is_default) ??
		organizations[0]
	);
}

function getWorkspaceUsage(query: ReturnType<typeof useWorkspaceQuotaUsage>) {
	if (
		query.quota === undefined ||
		query.isQuotaError ||
		query.isWorkspaceCountError ||
		query.workspaceCount === undefined
	) {
		return undefined;
	}
	return getWorkspaceQuotaPresentation(query.quota, query.workspaceCount);
}

function hasWorkspaceQuotaInfo(
	query: ReturnType<typeof useWorkspaceQuotaUsage>,
): boolean {
	return (
		query.quota !== undefined &&
		!query.isQuotaError &&
		!query.isWorkspaceCountError &&
		query.workspaceCount !== undefined &&
		(query.quota.budget > 0 || query.workspaceCount > 0)
	);
}

function getSpendError(
	menuSpend: ReturnType<typeof getUserMenuSpend>,
	organizationError: unknown,
	siteWideError: unknown,
) {
	return menuSpend?.orgSelection ? organizationError : siteWideError;
}
