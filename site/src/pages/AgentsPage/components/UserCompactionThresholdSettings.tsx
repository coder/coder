import { useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import { getErrorMessage } from "#/api/errors";
import type { UserChatCompactionThreshold } from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { UnsavedChangesDialog } from "#/components/Dialog/UnsavedChangesDialog/UnsavedChangesDialog";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { useFilter } from "#/components/Filter/Filter";
import { stringifyFilter } from "#/components/Filter/filterQuery";
import { PaginationWidgetBase } from "#/components/PaginationWidget/PaginationWidgetBase";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import { useDebouncedFunction } from "#/hooks/debounce";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import { useUpdateSearchParams } from "#/hooks/useUpdateSearchParams";
import {
	ModelsFilter,
	ORGANIZATION_FILTER_KEY,
} from "#/modules/aiModels/ModelsFilter";
import { getDefaultOrganizationName } from "#/modules/dashboard/useDashboard";
import { paginateItems } from "#/utils/paginateItems";
import {
	CompactionThresholdRow,
	type ThresholdChange,
} from "./CompactionThresholdRow";
import {
	type CompactionCatalog,
	type CompactionModel,
	filterCompactionModels,
	getCompactionModels,
} from "./compactionModels";

const pageSize = 10;

type Failure = ThresholdChange & { status: "failed"; error: string };
type Edit =
	| Failure
	| (ThresholdChange & { status: "saving" | "queued"; previous?: Failure });

type UserCompactionThresholdSettingsProps = CompactionCatalog & {
	modelsError?: unknown;
	isLoading: boolean;
	thresholds: readonly UserChatCompactionThreshold[] | undefined;
	thresholdsError?: unknown;
	/** Resolves after persisting the threshold or removing the override for null. */
	onSaveThreshold: (
		modelId: string,
		percent: number | null,
	) => Promise<unknown>;
};

/** Keeps pending changes available even when a model is no longer listed. */
export const UserCompactionThresholdSettings: React.FC<
	UserCompactionThresholdSettingsProps
> = (props) => {
	const { thresholds, thresholdsError, modelsError, isLoading, loadErrors } =
		props;
	const catalog = getCompactionModels(props);
	const overrides = new Map(
		thresholds?.map((t) => [t.model_config_id, t.threshold_percent]),
	);
	const [edits, setEdits] = useState(new Map<string, Edit>());
	// Each held slider has an entry. Only a queued edit restarts the timer on release.
	const drags = useRef(new Map<string, boolean>());
	const unsavedChanges = useUnsavedChangesPrompt(edits.size > 0);
	const settingsRef = useRef<HTMLDivElement>(null);

	const updateEdit = (id: string, edit?: Edit) => {
		if (drags.current.has(id)) {
			drags.current.set(id, edit?.status === "queued");
		}
		setEdits((current) => {
			const next = new Map(current);
			if (edit) next.set(id, edit);
			else next.delete(id);
			return next;
		});
	};

	const save = async ([id, { name, value }]: [string, Edit]) => {
		if (value === (overrides.get(id) ?? null)) {
			updateEdit(id);
			return;
		}
		updateEdit(id, { name, value, status: "saving" });
		const action = value === null ? "reset" : "save";
		try {
			await props.onSaveThreshold(id, value);
		} catch (error) {
			const message = getErrorMessage(
				error,
				`Failed to ${action} the compaction threshold.`,
			);
			updateEdit(id, { name, value, status: "failed", error: message });
			return;
		}
		updateEdit(id);
		return value === null
			? `Reset ${name} to its default threshold.`
			: `Set the threshold for ${name} to ${value}%.`;
	};
	const { debounced: schedule, cancelDebounce } = useDebouncedFunction(
		async () => {
			const pending = [...edits].filter(
				([id, edit]) => edit.status === "queued" && !drags.current.has(id),
			);
			const results = await Promise.all(pending.map(save));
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
		const active = drags.current;
		return () => {
			// Row cleanup must not restart auto-save after the page unmounts.
			active.clear();
			cancelDebounce();
		};
	}, [cancelDebounce]);

	const pause = (id: string) => {
		const active = drags.current;
		active.set(id, edits.get(id)?.status === "queued");
		return () => {
			if (active.get(id)) schedule();
			active.delete(id);
		};
	};
	const setDraft = (id: string, change: ThresholdChange | undefined) => {
		const edit = edits.get(id);
		// A saved value can be a prefix of invalid input, such as 15 in 150.
		const previous = edit?.status === "failed" ? edit : edit?.previous;
		if (!change) return updateEdit(id, previous);
		const { name, value } = change;
		if (!previous && value === (overrides.get(id) ?? null)) {
			return updateEdit(id);
		}
		updateEdit(id, { name, value, status: "queued", previous });
		schedule();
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
							failure={edit}
							onAction={(action) => {
								if (action === "retry") setDraft(id, edit);
								else updateEdit(id);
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
				<CompactionThresholdList catalog={catalog}>
					{(row) => {
						const { id } = row.model;
						const edit = edits.get(id);
						return (
							<CompactionThresholdRow
								key={id}
								row={row}
								override={edit ? edit.value : overrides.get(id)}
								isSaving={edit?.status === "saving"}
								onChange={setDraft}
								onPause={pause}
							/>
						);
					}}
				</CompactionThresholdList>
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
	failure: Failure;
	onAction: (action: "retry" | "discard") => void;
};

const SaveFailureAlert: React.FC<SaveFailureAlertProps> = ({
	failure,
	onAction,
}) => (
	<Alert
		severity="error"
		className="wrap-anywhere"
		actions={
			<>
				<Button
					size="xs"
					variant="outline"
					aria-label={`Discard changes for ${failure.name}`}
					onClick={() => onAction("discard")}
				>
					Discard
				</Button>
				<Button
					size="xs"
					aria-label={`Retry ${failure.value === null ? "resetting" : "saving"} ${failure.name}`}
					onClick={() => onAction("retry")}
				>
					Retry
				</Button>
			</>
		}
	>
		{failure.name}: {failure.error}
	</Alert>
);

type CompactionThresholdListProps = {
	catalog: ReturnType<typeof getCompactionModels>;
	children: (row: CompactionModel) => React.ReactNode;
};

const CompactionThresholdList: React.FC<CompactionThresholdListProps> = ({
	catalog,
	children,
}) => {
	const [searchParams, setSearchParams] = useSearchParams();
	const updateSearchParams = useUpdateSearchParams();
	const listRef = useRef<HTMLDivElement>(null);
	const { orgs, rows, options } = catalog;
	const multiOrg = orgs.length > 1;
	const defaultOrg = getDefaultOrganizationName(orgs);
	const filter = useFilter({
		searchParams,
		fallbackFilter: multiOrg
			? stringifyFilter({ [ORGANIZATION_FILTER_KEY]: defaultOrg })
			: "",
		onSearchParamsChange: (next) => {
			next.delete("page");
			setSearchParams(next, { replace: true });
		},
	});
	const matches = filterCompactionModels(rows, filter.query, defaultOrg);
	const page = Number(searchParams.get("page"));
	const { pagedItems, clampedPage } = paginateItems(
		matches,
		pageSize,
		Number.isSafeInteger(page) ? page : 1,
	);
	return (
		<div
			className="@container"
			role="region"
			aria-label="Model settings"
			tabIndex={-1}
			ref={listRef}
		>
			<div className="sticky top-0 z-10 -mt-2 bg-surface-primary pt-2">
				{(multiOrg || rows.length > pageSize || filter.query) && (
					<ModelsFilter
						filter={filter}
						className="w-full min-w-0 self-start @lg:w-auto @lg:min-w-lg @lg:max-w-full"
						organizations={multiOrg ? orgs : undefined}
						providerOptions={options}
					/>
				)}
				<div
					aria-hidden
					className="flex px-px text-xs font-semibold text-content-secondary"
				>
					<span className="w-46 p-3">Model</span>
					{multiOrg && (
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
						<Button
							variant="outline"
							size="sm"
							onClick={() => {
								filter.update("");
								listRef.current?.focus();
							}}
						>
							Clear filters
						</Button>
					}
				/>
			) : (
				<ul
					aria-label="Compaction thresholds"
					className="m-0 list-none divide-y divide-border rounded-md border border-border p-0"
				>
					{pagedItems.map(children)}
				</ul>
			)}
			{matches.length > pageSize && (
				<div className="mt-4">
					<PaginationWidgetBase
						currentPage={clampedPage}
						pageSize={pageSize}
						totalRecords={matches.length}
						onPageChange={(nextPage) => {
							updateSearchParams((next) => next.set("page", String(nextPage)));
							listRef.current?.focus({ preventScroll: true });
							listRef.current?.scrollIntoView({ block: "start" });
						}}
					/>
				</div>
			)}
		</div>
	);
};
