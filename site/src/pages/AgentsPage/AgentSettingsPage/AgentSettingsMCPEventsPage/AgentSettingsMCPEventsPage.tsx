import { useId } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	organizationMCPEventPreferences,
	updateOrganizationMCPEventPreferences,
} from "#/api/queries/organizationMCPEvents";
import { Loader } from "#/components/Loader/Loader";
import { OrganizationField } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { toast } from "#/components/Toaster/toast";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useSearchParamsKey } from "#/hooks/useSearchParamsKey";
import {
	getMemberOrganizations,
	useDashboard,
} from "#/modules/dashboard/useDashboard";
import { MCPEventTypeGroups } from "#/modules/mcpEvents/MCPEventTypeGroups";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import {
	modelOrganizationSearchParam,
	selectModelOrganization,
} from "#/pages/AISettingsPage/ModelsPage/organizationModels";
import { QueryErrorAlert } from "../../components/QueryErrorAlert";
import { SectionHeader } from "../../components/SectionHeader";

const AgentSettingsMCPEventsPage: React.FC = () => {
	const organizationFieldId = useId();
	const { user } = useAuthenticated();
	const { experiments, organizations } = useDashboard();
	const memberOrganizations = getMemberOrganizations(organizations, user);
	const organizationParam = useSearchParamsKey({
		key: modelOrganizationSearchParam,
		replace: false,
	});
	const selected = selectModelOrganization(
		memberOrganizations,
		organizationParam.value,
	).organization;

	return (
		<RequirePermission
			isFeatureVisible={experiments.includes("mcp-server-producer-events")}
		>
			<div className="flex flex-col gap-8">
				<SectionHeader
					label="MCP events"
					description="Choose the events that Coder records for your own workspaces and chats, so that your automations and MCP clients can react to them. An organization admin chooses which events each organization records."
					action={
						selected && (
							<OrganizationField
								id={organizationFieldId}
								className="w-full sm:w-60"
								organizations={memberOrganizations}
								organization={selected}
								onChange={(organization) =>
									organizationParam.setValue(organization.name)
								}
								showLabel={false}
							/>
						)
					}
				/>
				{selected ? (
					<MemberMCPEventChoices
						key={selected.id}
						organizationId={selected.id}
					/>
				) : (
					<p className="m-0 text-sm text-content-secondary">
						You are not a member of any organization.
					</p>
				)}
			</div>
		</RequirePermission>
	);
};

type MemberMCPEventChoicesProps = {
	organizationId: string;
};

const MemberMCPEventChoices: React.FC<MemberMCPEventChoicesProps> = ({
	organizationId,
}) => {
	const queryClient = useQueryClient();
	const preferencesQuery = useQuery(
		organizationMCPEventPreferences(organizationId),
	);
	const updateMutation = useMutation(
		updateOrganizationMCPEventPreferences(queryClient, organizationId),
	);

	const errorAlert = preferencesQuery.isError && (
		<QueryErrorAlert
			query={preferencesQuery}
			retryLabel="Retry loading your MCP event choices"
		/>
	);

	if (!preferencesQuery.data) {
		return preferencesQuery.isPending ? <Loader /> : errorAlert;
	}

	const pending = updateMutation.isPending
		? updateMutation.variables.event_types
		: {};

	return (
		<div className="flex flex-col gap-4">
			{errorAlert}
			<MCPEventTypeGroups
				eventTypes={preferencesQuery.data.event_types.map((preference) => ({
					name: preference.name,
					group: preference.group,
					description: preference.description,
					checked: pending[preference.name] ?? preference.enabled,
					cannotTurnOnReason: preference.enabled_by_organization
						? undefined
						: "This organization does not record this event type. Ask an organization admin to turn it on.",
				}))}
				busy={updateMutation.isPending}
				onChange={(changes) =>
					updateMutation.mutate(
						{ event_types: changes },
						{
							// Set per call: options passed to useMutation would
							// replace the query module's onError, which reloads
							// the choices.
							onError: (error) => {
								toast.error(
									getErrorMessage(
										error,
										"Failed to update your MCP event choices.",
									),
									{ description: getErrorDetail(error) },
								);
							},
						},
					)
				}
			/>
		</div>
	);
};

export default AgentSettingsMCPEventsPage;
