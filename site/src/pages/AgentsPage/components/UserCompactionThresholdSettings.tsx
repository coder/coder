import { useRef, useState } from "react";
import { useSearchParams } from "react-router";
import { getErrorMessage } from "#/api/errors";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { useFilter } from "#/components/Filter/Filter";
import { PaginationWidgetBase } from "#/components/PaginationWidget/PaginationWidgetBase";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import { useSearchParamsKey } from "#/hooks/useSearchParamsKey";
import { useWarnBeforeUnload } from "#/hooks/useWarnBeforeUnload";
import {
	MODELS_PAGE_PARAM,
	ModelsFilter,
	modelsFilterOptions,
} from "#/modules/aiModels/ModelsFilter";
import { getDefaultOrganizationName } from "#/modules/dashboard/useDashboard";
import { paginateItems } from "#/utils/paginateItems";
import { CompactionThresholdRow } from "./CompactionThresholdRow";
import {
	type CompactionCatalog,
	type CompactionModel,
	filterCompactionModels,
} from "./compactionModels";
import { SectionHeader } from "./SectionHeader";

const pageSize = 10;

type ThresholdChange = { modelLabel: string; percent: number | null };
type ThresholdEdit = ThresholdChange &
	(
		| { status: "saving" }
		| { status: "failed"; error: string; hasValidDraft?: boolean }
	);

type UserCompactionThresholdSettingsProps = {
	catalog: CompactionCatalog;
	modelsError?: unknown;
	isLoading: boolean;
	thresholds: ReadonlyMap<string, number> | undefined;
	saving?: ReadonlyMap<string, number | null>;
	thresholdsError?: unknown;
	/** Resolves after persisting the threshold or removing the override for null. */
	onSaveThreshold: (id: string, percent: number | null) => Promise<unknown>;
};

/** Keeps pending changes available even when a model is no longer listed. */
export const UserCompactionThresholdSettings: React.FC<
	UserCompactionThresholdSettingsProps
> = (props) => {
	const { thresholds, thresholdsError, modelsError, isLoading, catalog } =
		props;
	const { unavailable } = catalog;

	const [edits, setEdits] = useState(new Map<string, ThresholdEdit>());

	const settingsRef = useRef<HTMLElement>(null);
	useWarnBeforeUnload(edits.size > 0 || Boolean(props.saving?.size));
	const failures = [...edits].flatMap(([id, edit]) =>
		edit.status === "failed" && !edit.hasValidDraft ? [{ id, edit }] : [],
	);

	const updateEdit = (id: string, edit: ThresholdEdit | undefined) => {
		if (!settingsRef.current) return;
		setEdits((current) => {
			const next = new Map(current);
			if (edit) return next.set(id, edit);
			next.delete(id);
			return next;
		});
	};

	const saveThreshold = async (id: string, edit: ThresholdChange) => {
		const { modelLabel, percent } = edit;
		if (percent === (thresholds?.get(id) ?? null)) {
			updateEdit(id, undefined);
			return;
		}

		updateEdit(id, { ...edit, status: "saving" });
		const reset = percent === null;
		try {
			await props.onSaveThreshold(id, percent);
		} catch (error) {
			const message = getErrorMessage(
				error,
				`Failed to ${reset ? "reset" : "save"} the compaction threshold.`,
			);
			if (settingsRef.current) {
				updateEdit(id, { ...edit, status: "failed", error: message });
			} else {
				toast.error(`Failed to save compaction settings for ${modelLabel}`, {
					description: message,
				});
			}
			return;
		}

		updateEdit(id, undefined);
		toast.success("Compaction settings saved", {
			description: reset
				? `Reset ${modelLabel} to its default threshold.`
				: `Set the threshold for ${modelLabel} to ${percent}%.`,
		});
	};

	const resolveFailure = (id: string, retry?: ThresholdChange) => {
		if (retry) {
			void saveThreshold(id, retry);
		} else {
			updateEdit(id, undefined);
		}
		settingsRef.current?.focus({ preventScroll: true });
	};

	const renderRow = (row: CompactionModel) => {
		const { id } = row.model;
		const edit = edits.get(id);
		const pending = props.saving?.get(id);
		const current = edit ? edit.percent : pending;
		const override = current === undefined ? thresholds?.get(id) : current;

		return (
			<CompactionThresholdRow
				row={row}
				override={override}
				isSaving={edit?.status === "saving" || pending !== undefined}
				onValidDraftChange={
					edit?.status === "failed"
						? (hasValidDraft) => updateEdit(id, { ...edit, hasValidDraft })
						: undefined
				}
				onSave={(percent) =>
					saveThreshold(id, { modelLabel: row.modelLabel, percent })
				}
			/>
		);
	};

	const showModels = thresholds !== undefined && catalog.rows.length > 0;
	const showEmpty =
		!isLoading && !modelsError && thresholds !== undefined && !showModels;

	return (
		<div className="flex flex-col gap-8">
			<SectionHeader
				label="Compaction"
				description="Automatically summarize a conversation when it reaches this share of the model's context window. Set to 100% to turn off the model's threshold. Organization overrides may still apply."
			/>
			<section
				className="flex flex-col gap-4"
				aria-label="Model settings"
				ref={settingsRef}
				tabIndex={-1}
			>
				{Boolean(thresholdsError) && <ErrorAlert error={thresholdsError} />}
				{Boolean(modelsError) && <ErrorAlert error={modelsError} />}
				{failures.map(({ id, edit }) => (
					<SaveFailureAlert
						key={id}
						modelId={id}
						edit={edit}
						onResolve={resolveFailure}
					/>
				))}
				<Spinner
					loading={isLoading}
					label="Loading compaction settings"
					className="self-center"
				/>
				{showEmpty && (
					<EmptyState
						heading="h3"
						isCompact
						message="No enabled chat models"
						description="An administrator must configure chat models before compaction thresholds can be set."
					/>
				)}
				{showModels && unavailable.length > 0 && (
					<Alert severity="warning" className="wrap-anywhere">
						{getErrorMessage(
							unavailable[0].error,
							"Failed to load organization compaction settings.",
						)}{" "}
						Estimates for{" "}
						{unavailable.map((org) => org.display_name).join(", ")} ignore the
						organization override. Reload the page to retry.
					</Alert>
				)}

				{showModels && (
					<CompactionThresholdList
						catalog={catalog}
						isLoading={isLoading}
						renderRow={renderRow}
					/>
				)}
			</section>
		</div>
	);
};

type SaveFailureAlertProps = {
	modelId: string;
	edit: Extract<ThresholdEdit, { status: "failed" }>;
	onResolve: (modelId: string, retry?: ThresholdChange) => void;
};

const SaveFailureAlert: React.FC<SaveFailureAlertProps> = ({
	modelId,
	edit: { modelLabel, percent, error },
	onResolve,
}) => {
	const actions = (
		<>
			<Button
				size="xs"
				variant="outline"
				aria-label={`Discard changes for ${modelLabel}`}
				onClick={() => onResolve(modelId)}
			>
				Discard
			</Button>
			<Button
				size="xs"
				aria-label={`Retry ${percent === null ? "resetting" : "saving"} ${modelLabel}`}
				onClick={() => onResolve(modelId, { modelLabel, percent })}
			>
				Retry
			</Button>
		</>
	);

	return (
		<Alert severity="error" className="wrap-anywhere" actions={actions}>
			{modelLabel}: {error}
		</Alert>
	);
};

type CompactionThresholdListProps = {
	catalog: CompactionCatalog;
	isLoading: boolean;
	renderRow: (row: CompactionModel) => React.ReactNode;
};

const CompactionThresholdList: React.FC<CompactionThresholdListProps> = (
	props,
) => {
	const { filterOrganizations, rows, providerOptions } = props.catalog;
	// An organization recovering from a failed request must not change the filter.
	const [initialOrganization] = useState(() =>
		getDefaultOrganizationName(filterOrganizations ?? []),
	);
	const filterOptions = modelsFilterOptions(
		useSearchParams(),
		filterOrganizations && initialOrganization,
	);
	const filter = useFilter(filterOptions);
	const matches = filterCompactionModels(rows, filter.query);

	const listRef = useRef<HTMLDivElement>(null);
	const page = useSearchParamsKey({
		key: MODELS_PAGE_PARAM,
		searchParams: filterOptions.searchParams,
	});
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
		<div tabIndex={-1} ref={listRef}>
			{/* Keep the non-portaled filter popup outside query containers. */}
			<ModelsFilter
				filter={filter}
				className="w-full min-w-0 self-start sm:w-auto sm:min-w-[min(100%,var(--container-lg))] sm:max-w-full"
				organizations={filterOrganizations}
				providerOptions={providerOptions}
			/>
			<div
				aria-hidden
				className="@container flex px-px text-xs font-semibold text-content-secondary"
			>
				<span className="w-46 p-3">Model</span>
				{filterOrganizations && (
					<span className="hidden p-3 @xl:block">Organization</span>
				)}
			</div>
			{matches.length === 0 && !props.isLoading && (
				<EmptyState
					heading="h3"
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
			)}
			{matches.length > 0 && (
				<ul
					aria-label="Compaction thresholds"
					className="@container m-0 list-disc divide-y divide-border rounded-md border border-border p-0 marker:text-transparent"
				>
					{pagedItems.map((row) => (
						<li key={row.model.id}>{props.renderRow(row)}</li>
					))}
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
