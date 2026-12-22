import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import { Link } from "#/components/Link/Link";
import { TooltipMessage, TooltipTitle } from "#/components/Tooltip/Tooltip";
import { docs } from "#/utils/docs";

export const AIBridgeHelpPopover: React.FC = () => {
	return (
		<InfoTooltip side="top">
			<TooltipTitle>What is AI Gateway?</TooltipTitle>
			<TooltipMessage>
				AI Gateway is a smart gateway for AI that provides centralized
				management, auditing, and attribution for LLM usage.
				<br />
				<Link
					size="sm"
					href={docs("/ai-governance/connect/ai-gateway")}
					target="_blank"
					rel="noreferrer"
				>
					Read the docs
				</Link>
			</TooltipMessage>
		</InfoTooltip>
	);
};
