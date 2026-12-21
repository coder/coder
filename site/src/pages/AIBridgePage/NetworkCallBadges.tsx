import { BanIcon } from "lucide-react";
import type { AIBridgeSessionNetworkCallSummary } from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import {
	NetworkMonitoringDisabled,
	NetworkNoActivity,
} from "./NetworkRequestStates";

type NetworkCallBadgesProps = {
	// summary is undefined when network request monitoring was not active for
	// the session, which renders as "Disabled".
	summary: AIBridgeSessionNetworkCallSummary | undefined;
	accessibleNameSuffix?: string;
};

export const NetworkCallBadges: React.FC<NetworkCallBadgesProps> = ({
	summary,
	accessibleNameSuffix,
}) => {
	if (!summary) {
		return (
			<NetworkMonitoringDisabled accessibleNameSuffix={accessibleNameSuffix} />
		);
	}

	if (summary.total === 0) {
		return <NetworkNoActivity />;
	}

	return (
		<Tooltip>
			<TooltipTrigger asChild>
				<button
					type="button"
					aria-label={`Network requests: ${summary.total.toLocaleString("en-US")}, blocked: ${summary.blocked.toLocaleString("en-US")}`}
					className="flex items-center whitespace-nowrap bg-transparent p-0 text-inherit"
				>
					<Badge className="rounded-e-none">
						{summary.total.toLocaleString("en-US")}
					</Badge>
					<Badge
						svgSize="xs"
						className="gap-0 bg-surface-tertiary rounded-s-none text-content-warning"
					>
						<BanIcon className="shrink-0" />
						{summary.blocked.toLocaleString("en-US")}
					</Badge>
				</button>
			</TooltipTrigger>
			<TooltipContent side="top" align="start" className="text-sm font-normal">
				<div className="flex flex-col gap-1">
					<div className="flex items-center justify-between gap-4">
						<span className="text-content-secondary">Total requests</span>
						<span>{summary.total.toLocaleString("en-US")}</span>
					</div>
					<div className="flex items-center justify-between gap-4">
						<span className="text-content-secondary">Blocked</span>
						<span>{summary.blocked.toLocaleString("en-US")}</span>
					</div>
				</div>
			</TooltipContent>
		</Tooltip>
	);
};
