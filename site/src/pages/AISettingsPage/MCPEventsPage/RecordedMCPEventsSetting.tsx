import { useMutation, useQuery, useQueryClient } from "react-query";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	organizationMCPEventSettings,
	updateOrganizationMCPEventSettings,
} from "#/api/queries/organizationMCPEvents";
import { Loader } from "#/components/Loader/Loader";
import { toast } from "#/components/Toaster/toast";
import { MCPEventTypeGroups } from "#/modules/mcpEvents/MCPEventTypeGroups";
import { QueryErrorAlert } from "#/pages/AgentsPage/components/QueryErrorAlert";

type RecordedMCPEventsSettingProps = {
	organizationId: string;
};

/** Lets an organization admin choose the MCP event types it records. */
export const RecordedMCPEventsSetting: React.FC<
	RecordedMCPEventsSettingProps
> = ({ organizationId }) => {
	const queryClient = useQueryClient();
	const settingsQuery = useQuery(organizationMCPEventSettings(organizationId));
	const updateMutation = useMutation({
		...updateOrganizationMCPEventSettings(queryClient, organizationId),
		onError: (error) => {
			toast.error(
				getErrorMessage(error, "Failed to update the recorded MCP events."),
				{ description: getErrorDetail(error) },
			);
		},
	});

	const errorAlert = settingsQuery.isError && (
		<QueryErrorAlert
			query={settingsQuery}
			retryLabel="Retry loading the MCP event settings"
		/>
	);

	if (!settingsQuery.data) {
		return settingsQuery.isPending ? <Loader /> : errorAlert;
	}

	const eventTypes = settingsQuery.data.event_types;
	// The request replaces the whole set, so the switches show the set being
	// saved and stay locked until it is saved.
	const enabled = new Set(
		updateMutation.isPending
			? updateMutation.variables.enabled_event_types
			: eventTypes
					.filter((eventType) => eventType.enabled)
					.map((eventType) => eventType.name),
	);

	return (
		<div className="flex flex-col gap-4">
			{errorAlert}
			<MCPEventTypeGroups
				eventTypes={eventTypes.map((eventType) => ({
					name: eventType.name,
					group: eventType.group,
					description: eventType.description,
					checked: enabled.has(eventType.name),
					canTurnOn: true,
				}))}
				busy={updateMutation.isPending}
				onChange={(changes) =>
					updateMutation.mutate({
						enabled_event_types: eventTypes
							.map((eventType) => eventType.name)
							.filter((name) => changes[name] ?? enabled.has(name)),
					})
				}
			/>
		</div>
	);
};
