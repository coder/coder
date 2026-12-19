import { useMutation, useQueries, useQuery, useQueryClient } from "react-query";
import {
	deleteUserCompactionThreshold,
	organizationChatModelOverrides,
	updateUserCompactionThreshold,
	userCompactionThresholds,
} from "#/api/queries/chats";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { useOrganizationChatModels } from "../../hooks/useOrganizationChatModels";
import { resolveCompactionTriggersByOrganization } from "../../utils/compactionTriggers";
import { providerInfoByIDFromDescriptors } from "../../utils/modelOptions";
import { AgentSettingsCompactionPageView } from "./AgentSettingsCompactionPageView";

const AgentSettingsCompactionPage: React.FC = () => {
	const queryClient = useQueryClient();
	const { organizations } = useDashboard();
	const organizationModels = useOrganizationChatModels(
		organizations.map((organization) => organization.id),
	);
	const thresholdsQuery = useQuery(userCompactionThresholds());
	const modelOverrideQueries = useQueries({
		queries: organizations.map((organization) =>
			organizationChatModelOverrides(organization.id),
		),
	});
	const isLoadingOverrides = modelOverrideQueries.some(
		(query, index) =>
			query.isPending &&
			organizationModels.models.some(
				(model) =>
					model.enabled && model.organization_id === organizations[index].id,
			),
	);
	const saveThresholdMutation = useMutation(
		updateUserCompactionThreshold(queryClient),
	);
	const resetThresholdMutation = useMutation(
		deleteUserCompactionThreshold(queryClient),
	);

	const handleSaveThreshold = (modelId: string, thresholdPercent: number) =>
		saveThresholdMutation.mutateAsync({
			modelId,
			req: { threshold_percent: thresholdPercent },
		});

	const handleResetThreshold = (modelId: string) =>
		resetThresholdMutation.mutateAsync(modelId);

	const providerInfoByID = providerInfoByIDFromDescriptors(
		organizationModels.providers,
	);
	const compactionTriggers = resolveCompactionTriggersByOrganization(
		organizations.map((organization, index) => ({
			organizationID: organization.id,
			data: modelOverrideQueries[index].data,
			error: modelOverrideQueries[index].error,
		})),
		organizationModels.models,
		providerInfoByID,
	);

	return (
		<AgentSettingsCompactionPageView
			models={organizationModels.models}
			providerInfoByID={providerInfoByID}
			organizations={organizations}
			compactionTriggersByOrganizationID={
				compactionTriggers.triggersByOrganizationID
			}
			modelsError={organizationModels.error ?? organizationModels.partialError}
			isLoadingModels={organizationModels.isLoading || isLoadingOverrides}
			compactionTriggerLoadErrors={compactionTriggers.loadErrors}
			thresholds={thresholdsQuery.data?.thresholds}
			isThresholdsLoading={thresholdsQuery.isPending}
			thresholdsError={thresholdsQuery.error}
			onSaveThreshold={handleSaveThreshold}
			onResetThreshold={handleResetThreshold}
		/>
	);
};

export default AgentSettingsCompactionPage;
