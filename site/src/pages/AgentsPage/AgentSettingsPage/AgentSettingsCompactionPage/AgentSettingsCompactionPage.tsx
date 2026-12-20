import { useMutation, useQueries, useQuery, useQueryClient } from "react-query";
import {
	deleteUserCompactionThreshold,
	organizationChatModelOverrides,
	updateUserCompactionThreshold,
	userCompactionThresholds,
} from "#/api/queries/chats";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { getCompactionCatalog } from "../../components/compactionModels";
import { SectionHeader } from "../../components/SectionHeader";
import { UserCompactionThresholdSettings } from "../../components/UserCompactionThresholdSettings";
import { useOrganizationChatModels } from "../../hooks/useOrganizationChatModels";

const AgentSettingsCompactionPage: React.FC = () => {
	const queryClient = useQueryClient();
	const { organizations } = useDashboard();
	const organizationIDs = organizations.map((org) => org.id);

	const { models, providers, error, partialError, isLoading } =
		useOrganizationChatModels(organizationIDs);
	const thresholds = useQuery(userCompactionThresholds());
	const overrides = useQueries({
		queries: organizationIDs.map(organizationChatModelOverrides),
	});
	const save = useMutation(updateUserCompactionThreshold(queryClient));
	const reset = useMutation(deleteUserCompactionThreshold(queryClient));

	return (
		<div className="flex flex-col gap-8">
			<SectionHeader
				label="Compaction"
				description="Customize when conversations with models are automatically compacted."
			/>
			<UserCompactionThresholdSettings
				{...getCompactionCatalog({
					models,
					providers,
					organizations,
					overrides,
				})}
				modelsError={error ?? partialError}
				isLoadingModels={
					isLoading || overrides.some((query) => query.isLoading)
				}
				thresholds={thresholds.data?.thresholds}
				isThresholdsLoading={thresholds.isLoading}
				thresholdsError={thresholds.error}
				onSaveThreshold={(modelId, percent) =>
					save.mutateAsync({ modelId, req: { threshold_percent: percent } })
				}
				onResetThreshold={reset.mutateAsync}
			/>
		</div>
	);
};

export default AgentSettingsCompactionPage;
