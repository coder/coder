import {
	useMutation,
	useMutationState,
	useQueries,
	useQuery,
	useQueryClient,
} from "react-query";
import {
	organizationChatModelOverrides,
	refreshUserCompactionThresholds,
	type UpdateThresholdArgs,
	updateUserCompactionThreshold,
	userCompactionThresholds,
} from "#/api/queries/chats";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { getCompactionCatalog } from "../../components/compactionModels";
import { UserCompactionThresholdSettings } from "../../components/UserCompactionThresholdSettings";
import { useOrganizationChatModels } from "../../hooks/useOrganizationChatModels";

const isThresholdChange = (value: unknown): value is UpdateThresholdArgs =>
	typeof value === "object" &&
	value !== null &&
	"modelId" in value &&
	typeof value.modelId === "string" &&
	"percent" in value &&
	(value.percent === null || typeof value.percent === "number");

const AgentSettingsCompactionPage: React.FC = () => {
	const queryClient = useQueryClient();
	const { organizations } = useDashboard();
	const organizationIDs = organizations.map((org) => org.id);

	const { models, providers, error, partialError, isFetched, isPending } =
		useOrganizationChatModels(organizationIDs);
	const thresholds = useQuery({
		...userCompactionThresholds(),
		select: ({ thresholds }) =>
			new Map(
				thresholds.map((row) => [row.model_config_id, row.threshold_percent]),
			),
	});
	const overrides = useQueries({
		queries: organizationIDs.map(organizationChatModelOverrides),
	});
	const saveOptions = updateUserCompactionThreshold(queryClient);
	const { mutateAsync, reset } = useMutation(saveOptions);

	// A save can still be in flight when the user returns to this page.
	const pending = useMutationState({
		filters: { mutationKey: saveOptions.mutationKey, status: "pending" },
		select: (mutation) => mutation.state.variables,
	});
	const saving = new Map<string, number | null>();
	for (const change of pending) {
		if (isThresholdChange(change)) saving.set(change.modelId, change.percent);
	}

	const catalog = getCompactionCatalog({
		// The default filter depends on which organizations have enabled models.
		models: isFetched ? models : [],
		providers,
		organizations,
		overrides,
	});

	return (
		<UserCompactionThresholdSettings
			catalog={catalog}
			modelsError={error ?? partialError}
			isLoading={isPending || catalog.isPending || thresholds.isPending}
			thresholds={thresholds.data}
			saving={saving}
			thresholdsError={thresholds.error}
			onSaveThreshold={(modelId, percent) =>
				mutateAsync({ modelId, percent }).finally(() => {
					// A save started during unmount has no later cleanup to detach its observer.
					reset();
					refreshUserCompactionThresholds(queryClient);
				})
			}
		/>
	);
};

export default AgentSettingsCompactionPage;
