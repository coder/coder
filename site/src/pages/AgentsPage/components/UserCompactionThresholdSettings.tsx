import { useRef } from "react";
import { getErrorMessage } from "#/api/errors";
import type { UserChatCompactionThreshold } from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { UnsavedChangesDialog } from "#/components/Dialog/UnsavedChangesDialog/UnsavedChangesDialog";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { getOrganizationLabel } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { Spinner } from "#/components/Spinner/Spinner";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import {
	type CompactionThresholdActions,
	useCompactionThresholdEdits,
} from "../hooks/useCompactionThresholdEdits";
import { CompactionThresholdList } from "./CompactionThresholdList";

type UserCompactionThresholdSettingsProps = Omit<
	React.ComponentProps<typeof CompactionThresholdList>,
	"changes" | "thresholds"
> &
	CompactionThresholdActions & {
		modelsError?: unknown;
		isLoadingModels: boolean;
		thresholds: readonly UserChatCompactionThreshold[] | undefined;
		isThresholdsLoading: boolean;
		thresholdsError: unknown;
	};

/** Keeps pending changes available even when a model is no longer listed. */
export const UserCompactionThresholdSettings: React.FC<
	UserCompactionThresholdSettingsProps
> = ({
	models,
	modelsError,
	compactionTriggerLoadErrors,
	isLoadingModels,
	thresholds,
	isThresholdsLoading,
	thresholdsError,
	onSaveThreshold,
	onResetThreshold,
	...settings
}) => {
	const changes = useCompactionThresholdEdits({
		onSaveThreshold,
		onResetThreshold,
	});
	const unsavedChanges = useUnsavedChangesPrompt(changes.edits.size > 0);
	const settingsRef = useRef<HTMLDivElement>(null);
	const enabledModels = models.filter((model) => model.enabled);
	const loading = isThresholdsLoading || isLoadingModels;
	const showModels =
		!loading && enabledModels.length > 0 && thresholds !== undefined;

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
											changes.queue(id, edit);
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
			{loading && (
				<Spinner
					loading
					label="Loading compaction settings"
					className="self-center"
				/>
			)}
			{!loading && !modelsError && thresholds && enabledModels.length === 0 && (
				<EmptyState
					isCompact
					message="No enabled chat models"
					description="An administrator must configure chat models before compaction thresholds can be set."
				/>
			)}
			{showModels && compactionTriggerLoadErrors.length > 0 && (
				<p
					role="alert"
					className="m-0 text-xs text-content-destructive wrap-anywhere"
				>
					{getErrorMessage(
						compactionTriggerLoadErrors[0]?.error,
						"Failed to load organization compaction settings.",
					)}{" "}
					Estimates for{" "}
					{compactionTriggerLoadErrors
						.map(({ organizationID }) => {
							const org = settings.organizations.find(
								(org) => org.id === organizationID,
							);
							return org
								? getOrganizationLabel(org, settings.organizations)
								: organizationID;
						})
						.join(", ")}{" "}
					ignore the organization override. Reload the page to retry.
				</p>
			)}
			{showModels && (
				<CompactionThresholdList
					{...settings}
					models={enabledModels}
					thresholds={thresholds}
					changes={changes}
					compactionTriggerLoadErrors={compactionTriggerLoadErrors}
				/>
			)}
			<UnsavedChangesDialog
				open={unsavedChanges.isOpen}
				onClose={unsavedChanges.onCancel}
				onConfirm={unsavedChanges.onConfirm}
			/>
		</div>
	);
};
