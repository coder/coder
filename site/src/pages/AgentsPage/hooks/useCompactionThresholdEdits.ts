import { useEffect, useRef, useState } from "react";
import { getErrorMessage } from "#/api/errors";
import { toast } from "#/components/Toaster/toast";
import { useDebouncedFunction } from "#/hooks/debounce";

/** Resolve once the personal threshold has been saved or removed. */
export type CompactionThresholdActions = {
	onSaveThreshold: (
		modelId: string,
		thresholdPercent: number,
	) => Promise<unknown>;
	onResetThreshold: (modelId: string) => Promise<unknown>;
};

type Change = {
	name: string;
	/** Null removes the personal override. */
	value: number | null;
};

type Draft = Change & { reverted?: boolean };
type Failure = Change & { status: "failed"; error: string };
type Edit =
	| Failure
	| (Change & { status: "saving" })
	| (Draft & { status: "queued"; previous?: Failure });

/** Batches edits across pages, retaining failed changes until retried or discarded. */
export function useCompactionThresholdEdits({
	onSaveThreshold,
	onResetThreshold,
}: CompactionThresholdActions) {
	const [edits, setEdits] = useState<ReadonlyMap<string, Edit>>(new Map());
	const dragging = useRef(new Set<string>());
	const setEdit = (id: string, edit: Edit | undefined) => {
		setEdits((current) => {
			const next = new Map(current);
			if (edit) {
				next.set(id, edit);
			} else {
				next.delete(id);
			}
			return next;
		});
	};

	const save = async (id: string, { name, value, reverted }: Draft) => {
		if (reverted) {
			setEdit(id, undefined);
			return;
		}
		setEdit(id, { name, value, status: "saving" });
		try {
			if (value === null) {
				await onResetThreshold(id);
			} else {
				await onSaveThreshold(id, value);
			}
			setEdit(id, undefined);
			return { name, value };
		} catch (error) {
			const fallback =
				value === null
					? "Failed to reset the compaction threshold."
					: "Failed to save the compaction threshold.";
			setEdit(id, {
				name,
				value,
				status: "failed",
				error: getErrorMessage(error, fallback),
			});
		}
	};

	const { debounced: scheduleSave, cancelDebounce } = useDebouncedFunction(
		async () => {
			const queued = [...edits].filter(
				([id, edit]) => edit.status === "queued" && !dragging.current.has(id),
			);
			const results = await Promise.all(
				queued.map(([id, edit]) => save(id, edit)),
			);
			const saved = results.filter((edit) => edit !== undefined);
			if (!saved.length) {
				return;
			}
			let description = `Updated ${saved.length} models.`;
			if (saved.length === 1) {
				const { name, value } = saved[0];
				description =
					value === null
						? `Reset ${name} to its default threshold.`
						: `Set the threshold for ${name} to ${value}%.`;
			}
			toast.success("Compaction settings saved", { description });
		},
		1500,
	);
	useEffect(() => {
		const active = dragging.current;
		return () => {
			// Row cleanup can resume a save after paging, but not after leaving settings.
			active.clear();
			cancelDebounce();
		};
	}, [cancelDebounce]);

	return {
		edits,
		queue: (id: string, { name, value, reverted }: Draft) => {
			const current = edits.get(id);
			let previous: Failure | undefined;
			if (current?.status === "failed") {
				previous = current;
			} else if (current?.status === "queued") {
				previous = current.previous;
			}
			// A saved value can be a prefix of invalid input, such as 15 in 150.
			if (reverted && !previous) {
				setEdit(id, undefined);
				return;
			}
			setEdit(id, { value, name, status: "queued", previous, reverted });
			scheduleSave();
		},
		cancelInput: (id: string) => {
			const current = edits.get(id);
			if (current?.status === "queued") {
				setEdit(id, current.previous);
			}
		},
		discard: (id: string) => setEdit(id, undefined),
		pause: (id: string) => {
			dragging.current.add(id);
			return () => {
				if (dragging.current.delete(id)) {
					scheduleSave();
				}
			};
		},
	};
}
