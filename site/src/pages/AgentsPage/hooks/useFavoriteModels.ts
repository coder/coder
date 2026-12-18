import { useState } from "react";
import { useQuery } from "react-query";
import { meKey } from "#/api/queries/users";
import type { User } from "#/api/typesGenerated";

const storageKey = (userId: string) => `agents.favorite-models.${userId}`;

function readFavorites(userId: string) {
	try {
		const stored: unknown = JSON.parse(
			localStorage.getItem(storageKey(userId)) ?? "[]",
		);
		if (Array.isArray(stored)) {
			return new Set(
				stored.filter((id): id is string => typeof id === "string"),
			);
		}
	} catch {
		// The picker must work even if browser storage is blocked or corrupt.
	}
	return new Set<string>();
}

/** Persists favorites per user in this browser once the user ID is known. */
export function useFavoriteModels() {
	// AuthProvider owns the request. Only observe the cached identity here.
	const { data: user } = useQuery<User>({ queryKey: meKey, enabled: false });
	const userId = user?.id;
	const [ids, setIds] = useState(() => new Set<string>());
	const [unsaved, setUnsaved] = useState(false);
	if (!userId) return undefined;
	return {
		ids,
		onOpen() {
			if (!unsaved) setIds(readFavorites(userId));
		},
		onToggle(id: string) {
			const next = new Set(ids);
			if (next.has(id)) next.delete(id);
			else next.add(id);
			setIds(next);
			try {
				localStorage.setItem(storageKey(userId), JSON.stringify([...next]));
				setUnsaved(false);
			} catch {
				// Don't overwrite in-memory changes on reopen after a failed write.
				setUnsaved(true);
			}
		},
	};
}
