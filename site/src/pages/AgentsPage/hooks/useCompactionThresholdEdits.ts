import { useEffect, useRef, useState } from "react";
import { getErrorMessage } from "#/api/errors";
import type { UserChatCompactionThreshold } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { useDebouncedFunction } from "#/hooks/debounce";

/** Resolves after persisting the threshold or removing the override for null. */
export type SaveCompactionThreshold = (
	modelId: string,
	percent: number | null,
) => Promise<unknown>;

type Change = { name: string; value: number | null };
type Failure = Change & { status: "failed"; error: string };
type Edit =
	| Failure
	| (Change & { status: "saving" | "queued"; previous?: Failure });

/** Retains edits across filters and pages until they save or the user discards them. */
export function useCompactionThresholdEdits(
	thresholds: readonly UserChatCompactionThreshold[] = [],
	onSaveThreshold: SaveCompactionThreshold,
) {
	const overrides = new Map(
		thresholds.map((t) => [t.model_config_id, t.threshold_percent]),
	);
	const [edits, setEdits] = useState(new Map<string, Edit>());
	const dragging = useRef(new Set<string>());
	const update = (id: string, edit?: Edit) =>
		setEdits((current) => {
			const next = new Map(current);
			if (edit) next.set(id, edit);
			else next.delete(id);
			return next;
		});

	const save = async (id: string, { name, value }: Change) => {
		if (value === (overrides.get(id) ?? null)) {
			update(id);
			return;
		}
		update(id, { name, value, status: "saving" });
		const action = value === null ? "reset" : "save";
		try {
			await onSaveThreshold(id, value);
		} catch (error) {
			const message = getErrorMessage(
				error,
				`Failed to ${action} the compaction threshold.`,
			);
			update(id, { name, value, status: "failed", error: message });
			return;
		}
		update(id);
		return value === null
			? `Reset ${name} to its default threshold.`
			: `Set the threshold for ${name} to ${value}%.`;
	};
	const { debounced: schedule, cancelDebounce } = useDebouncedFunction(
		async () => {
			const pending = [...edits].filter(
				([id, edit]) => edit.status === "queued" && !dragging.current.has(id),
			);
			const results = await Promise.all(
				pending.map(([id, edit]) => save(id, edit)),
			);
			const saved = results.filter((message) => message !== undefined);
			if (saved.length) {
				toast.success("Compaction settings saved", {
					description:
						saved.length === 1 ? saved[0] : `Updated ${saved.length} models.`,
				});
			}
		},
		1500,
	);
	useEffect(() => {
		const active = dragging.current;
		return () => {
			// Row cleanup must not restart auto-save after the page unmounts.
			active.clear();
			cancelDebounce();
		};
	}, [cancelDebounce]);

	const setDraft = (id: string, change: Change | undefined) => {
		const edit = edits.get(id);
		// A saved value can be a prefix of invalid input, such as 15 in 150.
		const previous = edit?.status === "failed" ? edit : edit?.previous;
		if (!change) return update(id, previous);
		const { name, value } = change;
		if (!previous && value === (overrides.get(id) ?? null)) return update(id);
		update(id, { name, value, status: "queued", previous });
		schedule();
	};
	return {
		edits,
		setDraft,
		discard: (id: string) => update(id),
		overrides,
		pause: (id: string) => {
			dragging.current.add(id);
			return () => {
				if (dragging.current.delete(id)) schedule();
			};
		},
	};
}
