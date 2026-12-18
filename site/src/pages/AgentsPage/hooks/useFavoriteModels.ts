import {
	useMutation,
	useMutationState,
	useQuery,
	useQueryClient,
} from "react-query";
import { getErrorMessage } from "#/api/errors";
import {
	applyFavoriteModelChange,
	type FavoriteModelChange,
	preferenceSettings,
	updateFavoriteModels,
} from "#/api/queries/users";
import { toast } from "#/components/Toaster/toast";

const isFavoriteChange = (value: unknown): value is FavoriteModelChange =>
	typeof value === "object" &&
	value !== null &&
	"id" in value &&
	typeof value.id === "string" &&
	"favorite" in value &&
	typeof value.favorite === "boolean";

/** Shares pending star changes across composers until each save settles. */
export function useFavoriteModels() {
	const client = useQueryClient();
	const { data, isError, refetch } = useQuery(preferenceSettings());
	const mutation = updateFavoriteModels(client);
	const pending = useMutationState({
		filters: { mutationKey: mutation.mutationKey, status: "pending" },
		select: (entry) => entry.state.variables,
	});

	const save = useMutation({
		...mutation,
		onError: (error) => {
			toast.error(getErrorMessage(error, "Failed to save favorite models."));
		},
	});
	if (!data)
		return { onRetryFavorites: isError ? () => void refetch() : undefined };

	const ids = new Set(data.favorite_model_ids);
	for (const change of pending) {
		if (isFavoriteChange(change)) applyFavoriteModelChange(ids, change);
	}
	return {
		favorites: {
			ids,
			onToggle: (id: string) => save.mutate({ id, favorite: !ids.has(id) }),
		},
	};
}
