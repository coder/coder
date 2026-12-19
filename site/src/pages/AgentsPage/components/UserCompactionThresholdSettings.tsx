import { useRef } from "react";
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
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import { useUpdateSearchParams } from "#/hooks/useUpdateSearchParams";
import {
	ModelsFilter,
	ORGANIZATION_FILTER_KEY,
} from "#/modules/aiModels/ModelsFilter";
import { getDefaultOrganizationName } from "#/modules/dashboard/useDashboard";
import { paginateItems } from "#/utils/paginateItems";
import {
	type SaveCompactionThreshold,
	useCompactionThresholdEdits,
} from "../hooks/useCompactionThresholdEdits";
import { CompactionThresholdRow } from "./CompactionThresholdRow";
import {
	type CompactionCatalog,
	filterCompactionModels,
	getCompactionModels,
} from "./compactionModels";

const pageSize = 10;

type UserCompactionThresholdSettingsProps = CompactionCatalog & {
	modelsError?: unknown;
	isLoading: boolean;
	thresholds: readonly UserChatCompactionThreshold[] | undefined;
	thresholdsError?: unknown;
	onSaveThreshold: SaveCompactionThreshold;
};

/** Keeps pending changes available even when a model is no longer listed. */
export const UserCompactionThresholdSettings: React.FC<
	UserCompactionThresholdSettingsProps
> = (props) => {
	const { thresholds, thresholdsError, modelsError, isLoading, loadErrors } =
		props;
	const catalog = getCompactionModels(props);
	const changes = useCompactionThresholdEdits(
		thresholds,
		props.onSaveThreshold,
	);
	const unsavedChanges = useUnsavedChangesPrompt(changes.edits.size > 0);
	const settingsRef = useRef<HTMLDivElement>(null);
	const ready = !isLoading && thresholds !== undefined;
	const showModels = ready && catalog.rows.length > 0;

	return (
		<div className="flex flex-col gap-4" ref={settingsRef} tabIndex={-1}>
			{Boolean(thresholdsError) && <ErrorAlert error={thresholdsError} />}
			{Boolean(modelsError) && <ErrorAlert error={modelsError} />}
			{[...changes.edits].map(
				([id, edit]) =>
					edit.status === "failed" && (
						<Alert
							key={id}
							severity="error"
							className="wrap-anywhere"
							actions={
								<>
									<Button
										size="xs"
										variant="outline"
										aria-label={`Discard changes for ${edit.name}`}
										onClick={() => {
											changes.discard(id);
											settingsRef.current?.focus({ preventScroll: true });
										}}
									>
										Discard
									</Button>
									<Button
										size="xs"
										aria-label={`Retry ${edit.value === null ? "resetting" : "saving"} ${edit.name}`}
										onClick={() => {
											changes.setDraft(id, edit);
											settingsRef.current?.focus({ preventScroll: true });
										}}
									>
										Retry
									</Button>
								</>
							}
						>
							{edit.name}: {edit.error}
						</Alert>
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
				<CompactionThresholdList catalog={catalog} changes={changes} />
			)}
			<UnsavedChangesDialog
				open={unsavedChanges.isOpen}
				onClose={unsavedChanges.onCancel}
				onConfirm={unsavedChanges.onConfirm}
			/>
		</div>
	);
};

type CompactionThresholdListProps = {
	catalog: ReturnType<typeof getCompactionModels>;
	changes: ReturnType<typeof useCompactionThresholdEdits>;
};

const CompactionThresholdList: React.FC<CompactionThresholdListProps> = ({
	catalog,
	changes,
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
					{pagedItems.map((row) => (
						<CompactionThresholdRow
							key={row.model.id}
							row={row}
							changes={changes}
						/>
					))}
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
