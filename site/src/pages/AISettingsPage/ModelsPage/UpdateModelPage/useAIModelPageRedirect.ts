import { useQuery } from "react-query";
import { useSearchParams } from "react-router";
import { aiModels } from "#/api/queries/aiProviders";
import type { ChatModel } from "#/api/typesGenerated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	CONFIGURATION_SEARCH_PARAM,
	canUseAdminView,
	organizationAIModelPath,
	useOrganizationModels,
} from "../organizationModels";

/**
 * Where to send a configuration's editor: its AI Governance model page, with
 * the configuration open, once that's known. `to` stays undefined when the
 * user can't use that page, the list fails, nothing matches, or the model's
 * provider is deleted, since only this editor can reconnect the configuration.
 */
export const useAIModelPageRedirect = (
	model: ChatModel | undefined,
): { pending: boolean; to?: string } => {
	const [searchParams] = useSearchParams();
	const { organization, permissionsByOrganization } = useOrganizationModels();
	const { entitlements } = useDashboard();
	const enabled = canUseAdminView(
		entitlements.features.aibridge.enabled,
		[organization],
		permissionsByOrganization,
	);
	const aiModelsQuery = useQuery({ ...aiModels(organization.id), enabled });

	// A cached list can predate a configuration created moments ago, so the
	// redirect waits for a list fetched since the page opened. Otherwise the
	// edit form could show and then be replaced mid-edit.
	const pending =
		enabled && !aiModelsQuery.isFetchedAfterMount && !aiModelsQuery.isError;
	// ChatModel has no AI Governance model ID, so match on provider and model.
	const governanceModel =
		model &&
		aiModelsQuery.data?.find(
			(candidate) =>
				candidate.provider.id === model.ai_provider_id &&
				candidate.model === model.model &&
				!candidate.provider.deleted,
		);
	if (pending || !governanceModel) {
		return { pending };
	}
	const params = new URLSearchParams(searchParams);
	params.set(CONFIGURATION_SEARCH_PARAM, model.id);
	return {
		pending,
		to: organizationAIModelPath(organization, governanceModel.id, params),
	};
};
