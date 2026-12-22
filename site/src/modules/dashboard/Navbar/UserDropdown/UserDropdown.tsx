import { cn } from "cn";
import { useState } from "react";
import { useQuery } from "react-query";
import { getErrorMessage } from "#/api/errors";
import { meAISpend, meOrganizationsAISpend } from "#/api/queries/users";
import type * as TypesGen from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import { SeverityBadge, severityIndicators } from "./severityIndicators";
import { UserDropdownAISpend } from "./UserDropdownAISpend";
import { UserDropdownContent } from "./UserDropdownContent";
import { UserDropdownOrgSelect } from "./UserDropdownOrgSelect";
import { UserDropdownPremiumTrialCTA } from "./UserDropdownPremiumTrialCTA";
import { getSpendSeverity, getUserMenuSpend } from "./viewedSpend";

type UserDropdownProps = {
	user: TypesGen.User;
	buildInfo?: TypesGen.BuildInfoResponse;
	supportLinks: readonly TypesGen.LinkConfig[];
	codernautsEnabled?: boolean;
	onSignOut: () => void;
	canViewLicenses: boolean;
	avatarSize?: "sm" | "lg" | "responsive";
};

export const UserDropdown: React.FC<UserDropdownProps> = ({
	buildInfo,
	user,
	supportLinks,
	codernautsEnabled,
	onSignOut,
	canViewLicenses,
	avatarSize = "lg",
}) => {
	const aibridgeVisible = Boolean(useFeatureVisibility().aibridge);
	const isDesktop = useMediaQuery("(min-width: 768px)");
	const menuSupportLinks = supportLinks.filter(
		(link) => !isDesktop || link.location !== "navbar",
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
	const spend = menuSpend?.spend ?? null;
	const error = menuSpend?.orgSelection
		? byOrganizationQuery.error
		: siteWideQuery.error;
	const indicator = severityIndicators[getSpendSeverity(spend)];
	const isSmallAvatar =
		avatarSize === "sm" || (avatarSize === "responsive" && !isDesktop);

	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<button
					type="button"
					className={cn(
						"relative bg-transparent cursor-pointer p-0",
						isSmallAvatar &&
							"size-6 rounded-sm focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link",
					)}
				>
					<Avatar
						fallback={user.username}
						src={user.avatar_url}
						size={isSmallAvatar ? "sm" : "lg"}
						className={isSmallAvatar ? "rounded-sm" : undefined}
					/>
					<span className="sr-only">
						{indicator ? `User menu. ${indicator.label}` : "User menu"}
					</span>
					{indicator && (
						<SeverityBadge
							indicator={indicator}
							className="absolute -top-2 -right-2"
						/>
					)}
				</button>
			</DropdownMenuTrigger>

			<DropdownMenuContent
				tabIndex={0}
				align="end"
				className="w-65 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-content-link"
			>
				<UserDropdownContent
					user={user}
					buildInfo={buildInfo}
					profileExtra={
						menuSpend &&
						(menuSpend.orgSelection || spend) && (
							<>
								<DropdownMenuSeparator />
								{menuSpend.orgSelection && (
									<UserDropdownOrgSelect
										organizations={menuSpend.orgSelection.organizations}
										selected={menuSpend.orgSelection.shown.organization}
										onSelectedOrgIdChange={setSelectedOrgId}
									/>
								)}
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
								{error && (
									<div className="px-2 pb-2 text-xs text-content-secondary">
										Couldn't refresh AI spend:{" "}
										{getErrorMessage(error, "Unknown error")}
									</div>
								)}
							</>
						)
					}
					supportLinks={menuSupportLinks}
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
