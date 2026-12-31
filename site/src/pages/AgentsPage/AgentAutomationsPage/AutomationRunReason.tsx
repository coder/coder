import { Link as RouterLink } from "react-router";
import type { ChatAutomation, Organization } from "#/api/typesGenerated";
import { Link } from "#/components/Link/Link";
import { TooltipMessage, TooltipTitle } from "#/components/Tooltip/Tooltip";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { selectModelOrganizationPath } from "#/pages/AISettingsPage/ModelsPage/organizationModels";

const mcpEventsSettingsPath = "/agents/settings/mcp-events";

type TurnOnHelpProps = {
	automation: ChatAutomation;
	ownerName: string;
	organization: Organization | undefined;
};

type AutomationRunReasonProps = TurnOnHelpProps & {
	reason: string;
};

/**
 * Explains why the last run of an automation was not accepted. A stopped
 * event subscription needs a new one, which only an agent creates.
 */
export const AutomationRunReason: React.FC<AutomationRunReasonProps> = ({
	reason,
	automation,
	ownerName,
	organization,
}) => {
	const { experiments } = useDashboard();
	const showCoderEventHelp = experiments.includes("mcp-server-producer-events");
	const eventName = automation.event?.event_name;
	const eventLabel = eventName ? (
		<span className="font-mono">{eventName}</span>
	) : (
		"this event"
	);

	switch (reason) {
		case "mcp_forbidden":
			return (
				<>
					<TooltipTitle>This automation stopped</TooltipTitle>
					<TooltipMessage>
						The MCP server stopped sending {eventLabel}.{" "}
						{showCoderEventHelp && (
							<TurnOnHelp
								automation={automation}
								ownerName={ownerName}
								organization={organization}
							/>
						)}
					</TooltipMessage>
				</>
			);
		case "mcp_event_not_found":
			return (
				<>
					<TooltipTitle>This automation stopped</TooltipTitle>
					<TooltipMessage>
						The MCP server no longer offers {eventLabel}.{" "}
						{showCoderEventHelp &&
							"If the event comes from Coder, an organization admin must record it on the MCP events page in AI settings. Then ask an agent to create this automation again."}
					</TooltipMessage>
				</>
			);
		default:
			return reason.replaceAll("_", " ");
	}
};

const TurnOnHelp: React.FC<TurnOnHelpProps> = ({
	automation,
	ownerName,
	organization,
}) => {
	const { user: me } = useAuthenticated();
	if (automation.owner_id !== me.id) {
		return `If the event comes from Coder, ${ownerName} can turn it on in their MCP events settings, then ask an agent to create this automation again.`;
	}
	return (
		<>
			If the event comes from Coder, turn it on in your MCP events settings,
			then ask an agent to create this automation again.
			<br />
			<Link asChild size="sm" showExternalIcon={false} className="pl-0">
				<RouterLink
					to={
						organization
							? selectModelOrganizationPath(mcpEventsSettingsPath, organization)
							: mcpEventsSettingsPath
					}
				>
					Open MCP events settings
				</RouterLink>
			</Link>
		</>
	);
};
