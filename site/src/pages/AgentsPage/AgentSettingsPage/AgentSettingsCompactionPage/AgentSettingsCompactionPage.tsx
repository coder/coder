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
	const organizationIDs = organizations.map((org) => org.id);

	const catalog = useOrganizationChatModels(organizationIDs);
	const thresholds = useQuery(userCompactionThresholds());
	const overrides = useQueries({
		queries: organizationIDs.map(organizationChatModelOverrides),
	});
	const save = useMutation(updateUserCompactionThreshold(queryClient));

	const pending = new Set(
		organizationIDs.filter((_, i) => overrides[i].isPending),
	);
	const loadingOverrides = catalog.models.some(
		(model) => model.enabled && pending.has(model.organization_id),
	);

	const providerInfoByID = providerInfoByIDFromDescriptors(catalog.providers);
	const compactionTriggers = resolveCompactionTriggersByOrganization(
		overrides.map(({ data, error }, index) => ({
			organizationID: organizationIDs[index],
			data,
			error,
		})),
		catalog.models,
		providerInfoByID,
	);

	return (
		<AgentSettingsCompactionPageView
			models={catalog.models}
			providerInfoByID={providerInfoByID}
			organizations={organizations}
			{...compactionTriggers}
			modelsError={catalog.error ?? catalog.partialError}
			isLoading={catalog.isPending || loadingOverrides || thresholds.isPending}
			thresholds={thresholds.data?.thresholds}
			thresholdsError={thresholds.error}
			onSaveThreshold={(modelId, percent) =>
				save.mutateAsync({ modelId, percent })
			}
		/>
	);
};

export default AgentSettingsCompactionPage;
