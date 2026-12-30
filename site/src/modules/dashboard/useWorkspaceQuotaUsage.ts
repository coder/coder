import { useQuery } from "react-query";
import { workspaceQuota } from "#/api/queries/workspaceQuota";
import { workspaces } from "#/api/queries/workspaces";
import type { WorkspaceQuota } from "#/api/typesGenerated";
import {
	getSeverity,
	type UsageSeverity,
	usageProgressPercentage,
} from "#/utils/budget";

const numberFormatter = new Intl.NumberFormat("en-US");

type UseWorkspaceQuotaUsageOptions = {
	includeCountWhenUnused?: boolean;
};

export const useWorkspaceQuotaUsage = (
	organizationName: string,
	username: string,
	{ includeCountWhenUnused = false }: UseWorkspaceQuotaUsageOptions = {},
) => {
	const hasOrganization = organizationName !== "";
	const hasIdentity = hasOrganization && username !== "";
	const quotaQuery = useQuery({
		...workspaceQuota(organizationName, username),
		refetchInterval: 60_000,
		enabled: hasIdentity,
	});
	const quota = quotaQuery.data;
	const hasWorkspaceQuotaUsage =
		quota !== undefined && quota.budget >= 0 && quota.credits_consumed > 0;
	const workspacesQuery = useQuery({
		...workspaces({
			q: `owner:me organization:${organizationName}`,
			limit: 0,
		}),
		enabled:
			(hasWorkspaceQuotaUsage && hasOrganization) ||
			(includeCountWhenUnused &&
				hasIdentity &&
				quota !== undefined &&
				quota.budget >= 0),
	});

	return {
		quota,
		hasWorkspaceQuotaUsage,
		isQuotaError: quotaQuery.isError,
		isWorkspaceCountError: workspacesQuery.isError,
		workspaceCount: getWorkspaceCount(workspacesQuery.data?.count),
	};
};

export type WorkspaceQuotaPresentation = {
	detail: string;
	workspaceCountLabel: string | undefined;
	hoverLabel: string;
	percent: number;
	severity: UsageSeverity;
};

export const getWorkspaceQuotaPresentation = (
	quota: WorkspaceQuota,
	count: number | undefined,
): WorkspaceQuotaPresentation => {
	const workspaceCount = getWorkspaceCount(count);
	const creditsConsumed = quota.credits_consumed;
	const budget = quota.budget;
	const formattedCredits = formatNumber(creditsConsumed);
	const formattedBudget = formatNumber(budget);
	const formattedCount =
		workspaceCount === undefined ? undefined : formatNumber(workspaceCount);

	return {
		detail:
			formattedCount === undefined
				? `${formattedCredits} of ${formattedBudget} credits used`
				: `${formattedCount} ${workspaceCount === 1 ? "workspace" : "workspaces"} using ${formattedCredits} of ${formattedBudget} credits`,
		workspaceCountLabel:
			formattedCount === undefined
				? undefined
				: `${formattedCount} ${workspaceCount === 1 ? "workspace" : "workspaces"}`,
		hoverLabel:
			budget > 0
				? `Workspaces ${formattedCredits}/${formattedBudget}`
				: `Workspaces ${formattedCredits}`,
		percent: usageProgressPercentage(creditsConsumed, budget),
		severity: getSeverity(creditsConsumed, budget),
	};
};

function getWorkspaceCount(count: number | undefined): number | undefined {
	if (count === undefined || !Number.isFinite(count) || count < 0) {
		return undefined;
	}
	return count;
}

function formatNumber(value: number): string {
	return numberFormatter.format(value);
}
