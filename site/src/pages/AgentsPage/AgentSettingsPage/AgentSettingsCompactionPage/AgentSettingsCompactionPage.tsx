import { useMutation, useQueries, useQuery, useQueryClient } from "react-query";
import {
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
	const orgIDs = organizations.map((org) => org.id);
	const { models, providers, isPending, error, partialError } =
		useOrganizationChatModels(orgIDs);
	const thresholdsQuery = useQuery(userCompactionThresholds());
	const overrides = useQueries({
		queries: orgIDs.map(organizationChatModelOverrides),
	});
	const pendingOrgs = new Set(orgIDs.filter((_, i) => overrides[i].isPending));
	const loadingOverrides = models.some(
		(model) => model.enabled && pendingOrgs.has(model.organization_id),
	);
	const saveThresholdMutation = useMutation(
		updateUserCompactionThreshold(queryClient),
	);

	const providerInfoByID = providerInfoByIDFromDescriptors(providers);
	const compactionTriggers = resolveCompactionTriggersByOrganization(
		orgIDs.map((organizationID, i) => ({
			organizationID,
			data: overrides[i].data,
			error: overrides[i].error,
		})),
		models,
		providerInfoByID,
	);

	return (
		<AgentSettingsCompactionPageView
			models={models}
			providerInfoByID={providerInfoByID}
			organizations={organizations}
			{...compactionTriggers}
			modelsError={error ?? partialError}
			isLoading={isPending || loadingOverrides || thresholdsQuery.isPending}
			thresholds={thresholdsQuery.data?.thresholds}
			thresholdsError={thresholdsQuery.error}
			onSaveThreshold={(modelId, percent) =>
				saveThresholdMutation.mutateAsync({ modelId, percent })
			}
		/>
	);
};

export default AgentSettingsCompactionPage;
