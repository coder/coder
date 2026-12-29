import { UsageBar } from "#/components/UsageBar/UsageBar";
import type { WorkspaceQuotaPresentation } from "#/modules/dashboard/useWorkspaceQuotaUsage";

type UserDropdownWorkspaceUsageProps = WorkspaceQuotaPresentation & {
	budget: number;
};

export const UserDropdownWorkspaceUsage: React.FC<
	UserDropdownWorkspaceUsageProps
> = ({ budget, detail, percent, severity, workspaceCountLabel }) => {
	return (
		<div className="px-2 py-2">
			<div className="text-xs leading-5 text-content-primary">
				{budget > 0 ? detail : workspaceCountLabel}
			</div>
			{budget > 0 && (
				<div aria-hidden>
					<UsageBar
						ariaLabel="Workspace quota usage"
						percent={percent}
						severity={severity}
						className="mt-2 h-2.5"
					/>
				</div>
			)}
		</div>
	);
};
