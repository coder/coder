import { ChevronLeftIcon } from "lucide-react";
import { useState } from "react";
import { Link as RouterLink } from "react-router";
import type {
	Foundation,
	FoundationBuild,
	ProvisionerJobLog,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { Link } from "#/components/Link/Link";
import { Loader } from "#/components/Loader/Loader";
import { SettingsHeaderTitle } from "#/components/SettingsHeader/SettingsHeader";
import { Stats, StatsItem } from "#/components/Stats/Stats";
import { BuildActionButton } from "#/modules/foundations/BuildActionButton";
import {
	foundationBuildActionLabels,
	getApplyBlockedReason,
	getFoundationBuildStateLabel,
	isFoundationBuildActive,
} from "#/modules/foundations/builds";
import { FoundationPlanChanges } from "#/modules/foundations/FoundationPlanChanges";
import { FoundationVersionName } from "#/modules/foundations/FoundationVersionName";
import { NeedsReconciliationAlert } from "#/modules/foundations/NeedsReconciliationAlert";
import { useOpenerFocusReturn } from "#/modules/foundations/useOpenerFocusReturn";
import { JobStatusIndicator } from "#/modules/provisioners/JobStatusIndicator";
import { WorkspaceBuildLogs } from "#/modules/workspaces/WorkspaceBuildLogs/WorkspaceBuildLogs";
import { formatDate } from "#/utils/time";

type FoundationBuildPageViewProps = {
	foundation: Foundation;
	build: FoundationBuild;
	/** Undefined until the first log arrives or the log stream closes. */
	logs: ProvisionerJobLog[] | undefined;
	logStreamFailed: boolean;
	reconcileCommand: string;
	buildsPath: string;
	canCancel: boolean;
	isCanceling: boolean;
	onCancel: () => void;
	canDownloadState: boolean;
	isDownloadingState: boolean;
	onDownloadState: () => void;
	canApplyPlan: boolean;
	onApplyPlan: () => void;
};

/**
 * Shows a foundation build: its status, what it did to the state, its Plan
 * summary, and its logs, with the actions it allows.
 */
export const FoundationBuildPageView: React.FC<
	FoundationBuildPageViewProps
> = ({
	foundation,
	build,
	logs,
	logStreamFailed,
	reconcileCommand,
	buildsPath,
	canCancel,
	isCanceling,
	onCancel,
	canDownloadState,
	isDownloadingState,
	onDownloadState,
	canApplyPlan,
	onApplyPlan,
}) => {
	const isActive = isFoundationBuildActive(build);
	const isCancelRequested = build.job.status === "canceling";
	const title = `${foundationBuildActionLabels[build.action]} #${build.build_number}`;

	return (
		<div className="flex flex-col gap-8">
			<header className="flex flex-col gap-4 md:flex-row md:items-end md:justify-between">
				<div className="flex flex-col gap-2">
					<Link asChild showExternalIcon={false} className="w-fit pl-0">
						<RouterLink to={buildsPath}>
							<ChevronLeftIcon aria-hidden="true" />
							All builds
						</RouterLink>
					</Link>
					<SettingsHeaderTitle level="h2" hierarchy="secondary">
						{title}
					</SettingsHeaderTitle>
				</div>
				<div className="flex flex-wrap items-center gap-2 empty:hidden">
					{canApplyPlan && (
						<BuildActionButton
							disabledReason={getApplyBlockedReason(foundation)}
							onClick={onApplyPlan}
						>
							Apply this Plan&hellip;
						</BuildActionButton>
					)}
					{/* A build saved state when its Terraform exited normally, and
					    reconciling can store state on the build it makes current. */}
					{canDownloadState &&
						(build.state_disposition === "checkpoint" ||
							build.id === foundation.state_build_id) && (
							<DownloadStateButton
								isDownloading={isDownloadingState}
								onDownload={onDownloadState}
							/>
						)}
					{canCancel && isActive && (
						<BuildActionButton
							variant="outline"
							isLoading={isCanceling || isCancelRequested}
							onClick={onCancel}
						>
							{isCancelRequested ? "Canceling" : "Cancel build"}
						</BuildActionButton>
					)}
				</div>
			</header>

			<Stats>
				<StatsItem
					label="Status"
					value={<JobStatusIndicator status={build.job.status} />}
				/>
				<StatsItem
					label="Version"
					value={
						<FoundationVersionName
							foundationId={foundation.id}
							versionId={build.foundation_version_id}
						/>
					}
				/>
				<StatsItem label="Initiated by" value={build.initiator.username} />
				<StatsItem
					label="Created"
					value={formatDate(new Date(build.created_at), { locale: "en-US" })}
				/>
				<StatsItem label="State" value={getFoundationBuildStateLabel(build)} />
			</Stats>

			<div className="flex flex-col gap-4 empty:hidden">
				{build.job.error && (
					<Alert severity="error" prominent>
						<AlertTitle>{title} failed</AlertTitle>
						<AlertDescription>{build.job.error}</AlertDescription>
					</Alert>
				)}
				<StateDispositionAlert
					foundation={foundation}
					build={build}
					reconcileCommand={reconcileCommand}
				/>
			</div>

			{build.plan_summary && (
				<section className="flex flex-col gap-4">
					<SettingsHeaderTitle level="h3" hierarchy="tertiary">
						Plan
					</SettingsHeaderTitle>
					<FoundationPlanChanges
						resourceChanges={build.plan_summary.resource_changes}
						outputChanges={build.plan_summary.output_changes}
					/>
				</section>
			)}

			<section className="flex flex-col gap-4">
				<SettingsHeaderTitle level="h3" hierarchy="tertiary">
					Logs
				</SettingsHeaderTitle>
				<BuildLogs
					logs={logs}
					streamFailed={logStreamFailed}
					isActive={isActive}
				/>
			</section>
		</div>
	);
};

type DownloadStateButtonProps = {
	isDownloading: boolean;
	onDownload: () => void;
};

/** Downloads the build's state after warning that the file holds secrets. */
const DownloadStateButton: React.FC<DownloadStateButtonProps> = ({
	isDownloading,
	onDownload,
}) => {
	const [isDialogOpen, setIsDialogOpen] = useState(false);
	const focusReturn = useOpenerFocusReturn();

	return (
		<>
			<BuildActionButton
				variant="outline"
				isLoading={isDownloading}
				onClick={() => setIsDialogOpen(true)}
			>
				Download state&hellip;
			</BuildActionButton>
			<ConfirmDialog
				open={isDialogOpen}
				title="Download Terraform state"
				description={
					<>
						<p>
							The state file holds every resource attribute and output of this
							foundation in plain text, including secrets such as passwords and
							keys.
						</p>
						<p>Store it securely and delete it when you are done.</p>
					</>
				}
				confirmText="Download"
				hideCancel={false}
				onClose={() => setIsDialogOpen(false)}
				onConfirm={() => {
					setIsDialogOpen(false);
					onDownload();
				}}
				{...focusReturn}
			/>
		</>
	);
};

type BuildLogsProps = {
	logs: ProvisionerJobLog[] | undefined;
	streamFailed: boolean;
	isActive: boolean;
};

const BuildLogs: React.FC<BuildLogsProps> = ({
	logs,
	streamFailed,
	isActive,
}) => {
	const streamFailedAlert = (
		<Alert severity="error">
			<AlertTitle>The log stream failed</AlertTitle>
			<AlertDescription>Reload the page to see new logs.</AlertDescription>
		</Alert>
	);

	if (logs && logs.length > 0) {
		return (
			<>
				{streamFailed && streamFailedAlert}
				<WorkspaceBuildLogs logs={logs} disableAutoscroll={!isActive} />
			</>
		);
	}
	if (streamFailed) {
		return streamFailedAlert;
	}
	if (isActive) {
		return (
			<p className="m-0 text-sm text-content-secondary">Waiting for logs…</p>
		);
	}
	if (!logs) {
		return <Loader />;
	}
	return (
		<p className="m-0 text-sm text-content-secondary">
			This build has no logs.
		</p>
	);
};

type StateDispositionAlertProps = {
	foundation: Foundation;
	build: FoundationBuild;
	reconcileCommand: string;
};

/** Explains what a finished Apply or Destroy left in the stored state. */
const StateDispositionAlert: React.FC<StateDispositionAlertProps> = ({
	foundation,
	build,
	reconcileCommand,
}) => {
	switch (build.state_disposition) {
		case "unknown":
			return foundation.status === "needs_reconciliation" ? (
				<NeedsReconciliationAlert reconcileCommand={reconcileCommand} />
			) : (
				<Alert severity="warning">
					<AlertTitle>The final state of this build is unknown</AlertTitle>
					<AlertDescription>
						The build was interrupted before Coder received Terraform's final
						state, so the last authoritative state was kept. The foundation has
						since been reconciled.
					</AlertDescription>
				</Alert>
			);
		case "checkpoint":
			if (build.job.status === "succeeded") {
				return null;
			}
			return (
				<Alert severity="warning">
					<AlertTitle>Terraform saved the state it reached</AlertTitle>
					<AlertDescription>
						Terraform exited before finishing, and its state replaced the stored
						state as a checkpoint. The outputs of the last successful Apply are
						still published, so workspaces keep starting.
					</AlertDescription>
				</Alert>
			);
		case "unchanged":
			return (
				<Alert severity="info">
					<AlertTitle>The stored state was kept</AlertTitle>
					<AlertDescription>
						Terraform never started applying, so nothing changed.
					</AlertDescription>
				</Alert>
			);
		default:
			return null;
	}
};
