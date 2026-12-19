import { useEffect, useRef, useState } from "react";
import { getErrorMessage } from "#/api/errors";
import type { UserChatCompactionThreshold } from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { UnsavedChangesDialog } from "#/components/Dialog/UnsavedChangesDialog/UnsavedChangesDialog";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { PaginationWidgetBase } from "#/components/PaginationWidget/PaginationWidgetBase";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import { useDebouncedFunction } from "#/hooks/debounce";
import { useSearchParamsKey } from "#/hooks/useSearchParamsKey";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import {
	MODELS_PAGE_PARAM,
	ModelsFilter,
	useModelsFilter,
} from "#/modules/aiModels/ModelsFilter";
import { getDefaultOrganizationName } from "#/modules/dashboard/useDashboard";
import { paginateItems } from "#/utils/paginateItems";
import { CompactionThresholdRow } from "./CompactionThresholdRow";
import {
	type CompactionCatalog,
	type CompactionModel,
	filterCompactionModels,
	getCompactionModels,
} from "./compactionModels";

const pageSize = 10;

type Change = { name: string; percent: number | null };
type FailedEdit = Change & { status: "failed"; error: string };
type Edit =
	| FailedEdit
	| (Change & { status: "saving" | "queued"; previous?: FailedEdit });

type UserCompactionThresholdSettingsProps = CompactionCatalog & {
	modelsError?: unknown;
	isLoading: boolean;
	thresholds: readonly UserChatCompactionThreshold[] | undefined;
	thresholdsError?: unknown;
	/** Resolves after persisting the threshold or removing the override for null. */
	onSaveThreshold: (id: string, percent: number | null) => Promise<unknown>;
};

/** Keeps pending changes available even when a model is no longer listed. */
export const UserCompactionThresholdSettings: React.FC<
	UserCompactionThresholdSettingsProps
> = (props) => {
	const { thresholds, thresholdsError, modelsError, isLoading, loadErrors } =
		props;
	const catalog = getCompactionModels(props);
	const savedThresholds = new Map(
		thresholds?.map((item) => [item.model_config_id, item.threshold_percent]),
	);

	const [edits, setEdits] = useState(new Map<string, Edit>());
	// Holding a slider pauses only its model. Release resumes only a queued edit.
	const heldSliders = useRef(new Map<string, Edit["status"] | undefined>());
	const settingsRef = useRef<HTMLDivElement>(null);
	const unsavedChanges = useUnsavedChangesPrompt(edits.size > 0);

	const updateEdit = (id: string, edit: Edit | undefined) => {
		// A retry or discard can change what needs saving during a drag.
		if (heldSliders.current.has(id)) {
			heldSliders.current.set(id, edit?.status);
		}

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

	const saveThreshold = async (id: string, edit: Edit) => {
		if (edit.status !== "queued" || heldSliders.current.has(id)) {
			return;
		}

		const { name, percent } = edit;
		if (percent === (savedThresholds.get(id) ?? null)) {
			updateEdit(id, undefined);
			return;
		}

		updateEdit(id, { name, percent, status: "saving" });
		const action = percent === null ? "reset" : "save";
		try {
			await props.onSaveThreshold(id, percent);
		} catch (error) {
			const message = getErrorMessage(
				error,
				`Failed to ${action} the compaction threshold.`,
			);
			updateEdit(id, { name, percent, status: "failed", error: message });
			return;
		}

		updateEdit(id, undefined);
		return percent === null
			? `Reset ${name} to its default threshold.`
			: `Set the threshold for ${name} to ${percent}%.`;
	};

	const saveQueuedEdits = async () => {
		const saves = [...edits].map(([id, edit]) => saveThreshold(id, edit));
		const results = await Promise.all(saves);
		const messages = results.filter((message) => message !== undefined);
		const count = messages.length;
		if (count > 0) {
			toast.success("Compaction settings saved", {
				description: count === 1 ? messages[0] : `Updated ${count} models.`,
			});
		}
	};

	const { debounced: scheduleSave, cancelDebounce } = useDebouncedFunction(
		saveQueuedEdits,
		1500,
	);

	useEffect(() => {
		const held = heldSliders.current;
		return () => {
			// Row cleanup must not restart auto-save after the page unmounts.
			held.clear();
			cancelDebounce();
		};
	}, [cancelDebounce]);

	const pauseSave = (id: string) => {
		const held = heldSliders.current;
		held.set(id, edits.get(id)?.status);

		return () => {
			if (held.get(id) === "queued") {
				scheduleSave();
			}
			held.delete(id);
		};
	};

	const changeThreshold = (id: string, change: Change | undefined) => {
		const edit = edits.get(id);
		const previous = edit?.status === "failed" ? edit : edit?.previous;
		const saved = savedThresholds.get(id) ?? null;

		// A saved value can be a prefix of invalid input, such as 15 in 150.
		if (!change || (!previous && change.percent === saved)) {
			updateEdit(id, previous);
			return;
		}

		const { name, percent } = change;
		updateEdit(id, { name, percent, status: "queued", previous });
		scheduleSave();
	};

	const renderRow = (row: CompactionModel) => {
		const { id, compression_threshold: defaultPercent } = row.model;
		const edit = edits.get(id);

		return (
			<CompactionThresholdRow
				key={id}
				row={row}
				override={edit ? edit.percent : savedThresholds.get(id)}
				isSaving={edit?.status === "saving"}
				onChange={(input) => {
					const percent = input === defaultPercent ? null : input;
					const change =
						input === null ? undefined : { name: row.target, percent };
					changeThreshold(id, change);
				}}
				onPauseSave={pauseSave}
			/>
		);
	};

	const ready = !isLoading && thresholds !== undefined;
	const showModels = ready && catalog.rows.length > 0;

	return (
		<div className="flex flex-col gap-4" ref={settingsRef} tabIndex={-1}>
			{Boolean(thresholdsError) && <ErrorAlert error={thresholdsError} />}
			{Boolean(modelsError) && <ErrorAlert error={modelsError} />}
			{[...edits].map(
				([id, edit]) =>
					edit.status === "failed" && (
						<SaveFailureAlert
							key={id}
							edit={edit}
							onDiscard={() => {
								updateEdit(id, undefined);
								settingsRef.current?.focus({ preventScroll: true });
							}}
							onRetry={() => {
								changeThreshold(id, edit);
								settingsRef.current?.focus({ preventScroll: true });
							}}
						/>
					),
			)}
			<Spinner
				loading={isLoading}
				label="Loading compaction settings"
				className="self-center"
			/>
			{ready && !modelsError && !showModels && (
				<EmptyState
					isCompact
					message="No enabled chat models"
					description="An administrator must configure chat models before compaction thresholds can be set."
				/>
			)}
			{showModels && loadErrors.length > 0 && (
				<p
					role="alert"
					className="m-0 text-xs text-content-destructive wrap-anywhere"
				>
					{getErrorMessage(
						loadErrors[0].error,
						"Failed to load organization compaction settings.",
					)}{" "}
					Estimates for {[...catalog.unavailable.values()].join(", ")} ignore
					the organization override. Reload the page to retry.
				</p>
			)}
			{showModels && (
				<CompactionThresholdList catalog={catalog} renderRow={renderRow} />
			)}
			<UnsavedChangesDialog
				open={unsavedChanges.isOpen}
				onClose={unsavedChanges.onCancel}
				onConfirm={unsavedChanges.onConfirm}
			/>
		</div>
	);
};

type SaveFailureAlertProps = {
	edit: FailedEdit;
	onDiscard: () => void;
	onRetry: () => void;
};

const SaveFailureAlert: React.FC<SaveFailureAlertProps> = ({
	edit: { name, percent, error },
	onDiscard,
	onRetry,
}) => {
	const actions = (
		<>
			<Button
				size="xs"
				variant="outline"
				aria-label={`Discard changes for ${name}`}
				onClick={onDiscard}
			>
				Discard
			</Button>
			<Button
				size="xs"
				aria-label={`Retry ${percent === null ? "resetting" : "saving"} ${name}`}
				onClick={onRetry}
			>
				Retry
			</Button>
		</>
	);

	return (
		<Alert severity="error" className="wrap-anywhere" actions={actions}>
			{name}: {error}
		</Alert>
	);
};

type CompactionThresholdListProps = {
	catalog: ReturnType<typeof getCompactionModels>;
	renderRow: (row: CompactionModel) => React.ReactNode;
};

const CompactionThresholdList: React.FC<CompactionThresholdListProps> = ({
	catalog,
	renderRow,
}) => {
	const { filterOrganizations, rows, providerOptions } = catalog;
	const filter = useModelsFilter(
		getDefaultOrganizationName(filterOrganizations ?? []),
	);
	const matches = filterCompactionModels(rows, filter.query);

	const listRef = useRef<HTMLDivElement>(null);
	const page = useSearchParamsKey({ key: MODELS_PAGE_PARAM });
	const requestedPage = Number(page.value);
	const { pagedItems, clampedPage } = paginateItems(
		matches,
		pageSize,
		Number.isSafeInteger(requestedPage) ? requestedPage : 1,
	);

	const clearFilters = () => {
		filter.update("");
		listRef.current?.focus();
	};

	return (
		<div
			className="@container"
			role="region"
			aria-label="Model settings"
			tabIndex={-1}
			ref={listRef}
		>
			<div className="sticky top-0 z-10 -mt-2 bg-surface-primary pt-2">
				{(filterOrganizations || rows.length > pageSize || filter.query) && (
					<ModelsFilter
						filter={filter}
						className="w-full min-w-0 self-start @lg:w-auto @lg:min-w-lg @lg:max-w-full"
						organizations={filterOrganizations}
						providerOptions={providerOptions}
					/>
				)}
				<div
					aria-hidden
					className="flex px-px text-xs font-semibold text-content-secondary"
				>
					<span className="w-46 p-3">Model</span>
					{filterOrganizations && (
						<span className="hidden p-3 @xl:block">Organization</span>
					)}
				</div>
			</div>
			{matches.length === 0 ? (
				<EmptyState
					isCompact
					className="rounded-md border border-border"
					message="No models match your filters"
					description="Try a different search, or remove a filter."
					cta={
						<Button variant="outline" size="sm" onClick={clearFilters}>
							Clear filters
						</Button>
					}
				/>
			) : (
				<ul
					aria-label="Compaction thresholds"
					className="m-0 list-none divide-y divide-border rounded-md border border-border p-0"
				>
					{pagedItems.map(renderRow)}
				</ul>
			)}
			<div className="mt-4 empty:hidden">
				<PaginationWidgetBase
					currentPage={clampedPage}
					pageSize={pageSize}
					totalRecords={matches.length}
					onPageChange={(nextPage) => {
						page.setValue(String(nextPage));
						listRef.current?.focus({ preventScroll: true });
						listRef.current?.scrollIntoView({ block: "start" });
					}}
				/>
			</div>
		</div>
	);
};
