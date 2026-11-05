import type {
	Foundation,
	FoundationImpactTemplate,
	FoundationOutputSnapshot,
	FoundationStatus,
	ProvisionerDaemon,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { CodeExample } from "#/components/CodeExample/CodeExample";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { Stats, StatsItem } from "#/components/Stats/Stats";
import { FoundationStatusBadge } from "#/modules/foundations/FoundationStatusBadge";
import { FoundationVersionName } from "#/modules/foundations/FoundationVersionName";
import {
	foundationRequiredAPIMinor,
	getFoundationProvisionerWarnings,
} from "#/modules/foundations/provisionerWarnings";
import { ProvisionerAlert } from "#/modules/provisioners/ProvisionerAlert";
import { ProvisionerTag } from "#/modules/provisioners/ProvisionerTag";
import { FoundationOutputSnapshotsTable } from "./FoundationOutputSnapshotsTable";
import { FoundationOutputsTable } from "./FoundationOutputsTable";
import { FoundationTemplatesTable } from "./FoundationTemplatesTable";

type FoundationOverviewPageViewProps = {
	foundation: Foundation;
	organizationName: string;
	reconcileCommand: string;
	impactTemplates: readonly FoundationImpactTemplate[] | undefined;
	impactError: unknown;
	/** Undefined while they load or when the first load failed. */
	outputSnapshots: readonly FoundationOutputSnapshot[] | undefined;
	outputSnapshotsError: unknown;
	/** The time snapshot publish times are relative to. Defaults to now. */
	now?: Date;
	/**
	 * The daemons whose tags match the foundation's builds. Undefined while
	 * they load, when they failed to load, or when the user cannot list them.
	 */
	provisionerDaemons: readonly ProvisionerDaemon[] | undefined;
	provisionerDaemonsError: unknown;
};

/**
 * Shows a foundation's state, outputs, output snapshot usage, and templates,
 * with alerts for the problems that block or endanger its builds.
 */
export const FoundationOverviewPageView: React.FC<
	FoundationOverviewPageViewProps
> = ({
	foundation,
	organizationName,
	reconcileCommand,
	impactTemplates,
	impactError,
	outputSnapshots,
	outputSnapshotsError,
	now,
	provisionerDaemons,
	provisionerDaemonsError,
}) => {
	const tags = Object.entries(foundation.provisioner_tags).filter(
		([key]) => key !== "owner",
	);
	const provisionerWarnings = provisionerDaemons
		? getFoundationProvisionerWarnings(foundation, provisionerDaemons)
		: { sharedDaemons: [], noCompatibleDaemon: false };
	const hasStatusAlert =
		foundation.status === "needs_reconciliation" ||
		foundation.status === "failed";
	const hasAlerts =
		hasStatusAlert ||
		Boolean(provisionerDaemonsError) ||
		provisionerWarnings.sharedDaemons.length > 0 ||
		provisionerWarnings.noCompatibleDaemon;

	return (
		<div className="flex flex-col gap-10">
			{hasAlerts && (
				<div className="flex flex-col gap-4">
					<StatusAlert
						status={foundation.status}
						reconcileCommand={reconcileCommand}
					/>
					{Boolean(provisionerDaemonsError) && (
						<ErrorAlert error={provisionerDaemonsError} />
					)}
					<ProvisionerWarnings
						foundation={foundation}
						{...provisionerWarnings}
					/>
				</div>
			)}

			<Stats>
				<StatsItem
					label="Status"
					value={<FoundationStatusBadge status={foundation.status} />}
				/>
				<StatsItem
					label="Applied version"
					value={
						<FoundationVersionName
							foundationId={foundation.id}
							versionId={foundation.applied_version_id}
						/>
					}
				/>
				<StatsItem
					label="Latest version"
					value={
						<FoundationVersionName
							foundationId={foundation.id}
							versionId={foundation.latest_version_id}
						/>
					}
				/>
				<StatsItem
					label="Destroy protection"
					value={
						foundation.prevent_destroy_with_workspaces ? "Enabled" : "Disabled"
					}
				/>
				<StatsItem
					label="Provisioner tags"
					value={
						tags.length === 0 ? (
							"None"
						) : (
							<span className="flex flex-wrap gap-1">
								{tags.map(([key, value]) => (
									<ProvisionerTag key={key} tagName={key} tagValue={value} />
								))}
							</span>
						)
					}
				/>
			</Stats>

			<section className="flex flex-col gap-4">
				<SettingsHeaderTitle level="h2" hierarchy="tertiary">
					Outputs
				</SettingsHeaderTitle>
				<FoundationOutputsTable foundation={foundation} />
			</section>

			<section className="flex flex-col gap-4">
				<SettingsHeader className="pb-0">
					<SettingsHeaderTitle level="h2" hierarchy="tertiary">
						Output snapshots
					</SettingsHeaderTitle>
					<SettingsHeaderDescription>
						Workspaces keep the outputs they started with until they restart, so
						infrastructure that an older snapshot points to stays in use while
						its workspace count is above zero.
					</SettingsHeaderDescription>
				</SettingsHeader>
				{Boolean(outputSnapshotsError) && (
					<ErrorAlert error={outputSnapshotsError} />
				)}
				{(outputSnapshots || !outputSnapshotsError) && (
					<FoundationOutputSnapshotsTable
						foundation={foundation}
						snapshots={outputSnapshots}
						now={now}
					/>
				)}
			</section>

			<section className="flex flex-col gap-4">
				<SettingsHeaderTitle level="h2" hierarchy="tertiary">
					Templates
				</SettingsHeaderTitle>
				{Boolean(impactError) && <ErrorAlert error={impactError} />}
				<FoundationTemplatesTable
					organizationName={organizationName}
					templates={foundation.templates}
					impactTemplates={impactTemplates}
					impactFailed={Boolean(impactError)}
				/>
			</section>
		</div>
	);
};

type StatusAlertProps = {
	status: FoundationStatus;
	reconcileCommand: string;
};

const StatusAlert: React.FC<StatusAlertProps> = ({
	status,
	reconcileCommand,
}) => {
	if (status === "needs_reconciliation") {
		return (
			<Alert severity="error" prominent>
				<AlertTitle>This foundation needs reconciliation</AlertTitle>
				<AlertDescription>
					<p className="m-0">
						An Apply or Destroy was interrupted before Coder received the final
						Terraform state. Apply and Destroy are blocked until an operator
						reconciles the foundation, keeping the last known state or uploading
						a replacement.
					</p>
					<CodeExample
						code={reconcileCommand}
						secret={false}
						className="mt-3"
					/>
				</AlertDescription>
			</Alert>
		);
	}
	if (status === "failed") {
		return (
			<Alert severity="warning" prominent>
				<AlertTitle>The last Apply or Destroy failed</AlertTitle>
				<AlertDescription>
					Terraform saved its state, and the outputs of the last successful
					Apply are still published. Check the logs of the latest build for the
					error, fix the Terraform files, and apply again.
				</AlertDescription>
			</Alert>
		);
	}
	return null;
};

type ProvisionerWarningsProps = ReturnType<
	typeof getFoundationProvisionerWarnings
> & {
	foundation: Foundation;
};

const ProvisionerWarnings: React.FC<ProvisionerWarningsProps> = ({
	foundation,
	sharedDaemons,
	noCompatibleDaemon,
}) => {
	return (
		<>
			{sharedDaemons.length > 0 && (
				<ProvisionerAlert
					severity="warning"
					title="Foundation builds share provisioners with templates"
					detail={`${sharedDaemons.map((daemon) => daemon.name).join(", ")} also ${sharedDaemons.length === 1 ? "accepts" : "accept"} template or workspace jobs, so template code could run with this foundation's credentials. Run foundation builds on a dedicated pool started with --job-types=foundation_build.`}
					tags={foundation.provisioner_tags}
				/>
			)}
			{noCompatibleDaemon && (
				<ProvisionerAlert
					severity="warning"
					title="No compatible provisioner is connected"
					detail={`No connected provisioner daemon with these tags reports API version 1.${foundationRequiredAPIMinor} or later, so this foundation's builds stay queued until one connects.`}
					tags={foundation.provisioner_tags}
				/>
			)}
		</>
	);
};
