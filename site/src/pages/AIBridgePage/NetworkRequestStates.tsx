import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import { TooltipMessage } from "#/components/Tooltip/Tooltip";

// Shared by the sessions list badges and the session detail summary card, which
// render the same two non-numeric states for a session's network requests but
// differ in how they present a live count.

type NetworkMonitoringDisabledProps = {
	/** Ends the info button's name, such as `for prompt: Fix the bug`. */
	accessibleNameSuffix?: string;
};

/** "Disabled" with an info button that explains the missing monitoring. */
export const NetworkMonitoringDisabled: React.FC<
	NetworkMonitoringDisabledProps
> = ({ accessibleNameSuffix }) => (
	<span className="inline-flex items-center gap-1 whitespace-nowrap text-content-secondary">
		Disabled
		<InfoTooltip
			size="small"
			side="top"
			ariaLabel={
				accessibleNameSuffix
					? `About network monitoring ${accessibleNameSuffix}`
					: "About network monitoring"
			}
		>
			<TooltipMessage className="max-w-52">
				Network request monitoring was not active for this session.
			</TooltipMessage>
		</InfoTooltip>
	</span>
);

export const NetworkNoActivity: React.FC = () => (
	<span className="whitespace-nowrap text-content-secondary">No activity</span>
);
