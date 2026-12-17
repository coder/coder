import { useRef, useState } from "react";
import type {
	FoundationBuild,
	FoundationVersion,
	ProvisionerJobLog,
} from "#/api/typesGenerated";
import { Alert, type AlertProps } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { Loader } from "#/components/Loader/Loader";
import { LinkTabs, LinkTabsList, TabLink } from "#/components/Tabs/Tabs";
import { BannerText } from "#/modules/foundations/BannerText";
import { FoundationVersionFiles } from "#/modules/foundations/FoundationVersionFiles";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import {
	foundationBuildStatusText,
	isActiveFoundationBuild,
} from "#/modules/foundations/foundationBuildStatus";
import type { QueryRead } from "#/modules/foundations/queryRead";
import { SecondaryText } from "#/modules/foundations/SecondaryText";
import { linkToFoundationBuild } from "#/modules/navigation";
import { WorkspaceBuildLogs } from "#/modules/workspaces/WorkspaceBuildLogs/WorkspaceBuildLogs";
import { BuildActions } from "./BuildActions";
import type { FoundationBuildTab } from "./buildTabs";
import { FoundationBuildHeader } from "./FoundationBuildHeader";
import { PlanBanner } from "./PlanBanner";
import { PlanChanges } from "./PlanChanges";
import { planRunBy } from "./planSummary";

type FoundationBuildPageViewProps = {
	organizationName: string;
	foundationName: string;
	build: FoundationBuild;
	/** The first page of the foundation's builds; undefined until read. */
	builds: readonly FoundationBuild[] | undefined;
	/** A failed read of the build or the builds, shown once. */
	error: unknown;
	/** The read of the build's version, made while the Files tab shows. */
	version: QueryRead<FoundationVersion>;
	/** Undefined until the first log arrives or the log stream ends. */
	logs: ProvisionerJobLog[] | undefined;
	/** Whether the log stream failed since the last log it received. */
	logsFailed: boolean;
	tabs: readonly FoundationBuildTab[];
	tab: FoundationBuildTab;
	canCancel: boolean;
	isCanceling: boolean;
	onCancel: () => void;
	onForceCancel: () => void;
	canPlanAgain: boolean;
	isPlanning: boolean;
	onPlanAgain: () => void;
	now: Date;
};

/** The page of one foundation build: a Plan, an Apply or a Destroy. */
export const FoundationBuildPageView: React.FC<
	FoundationBuildPageViewProps
> = ({
	organizationName,
	foundationName,
	build,
	builds,
	error,
	version,
	logs,
	logsFailed,
	tabs,
	tab,
	canCancel,
	isCanceling,
	onCancel,
	onForceCancel,
	canPlanAgain,
	isPlanning,
	onPlanAgain,
	now,
}) => {
	const [isForceCancelOpen, setIsForceCancelOpen] = useState(false);
	const forceCancelButtonRef = useRef<HTMLButtonElement>(null);
	const buildName = foundationBuildName(build);
	const { status } = build.job;
	const isFinished =
		status === "succeeded" || status === "failed" || status === "canceled";

	return (
		<div className="flex flex-col gap-6">
			{Boolean(error) && <ErrorAlert error={error} />}

			<FoundationBuildHeader
				organizationName={organizationName}
				foundationName={foundationName}
				build={build}
				now={now}
				actions={
					<BuildActions
						build={build}
						canCancel={canCancel}
						isCanceling={isCanceling}
						onCancel={onCancel}
						forceCancelButtonRef={forceCancelButtonRef}
						onOpenForceCancel={() => setIsForceCancelOpen(true)}
						canPlanAgain={canPlanAgain}
						isPlanning={isPlanning}
						onPlanAgain={onPlanAgain}
					/>
				}
			/>

			{build.action === "plan" && isFinished ? (
				<PlanBanner
					plan={build}
					ranBy={planRunBy(build, builds)}
					getBuildLink={(other) =>
						linkToFoundationBuild(
							organizationName,
							foundationName,
							other.build_number,
						)
					}
				/>
			) : (
				<Alert role="note" severity={statusSeverity[status]}>
					<BannerText title={foundationBuildStatusText(build, now)}>
						{status === "failed" && build.job.error}
					</BannerText>
				</Alert>
			)}

			<div className="flex flex-col gap-6">
				<LinkTabs active={tab}>
					<LinkTabsList>
						{tabs.map((value) => (
							<TabLink
								key={value}
								to={{ search: `tab=${value}` }}
								value={value}
							>
								{tabLabels[value]}
							</TabLink>
						))}
					</LinkTabsList>
				</LinkTabs>

				<BuildTabContent
					build={build}
					version={version}
					tab={tab}
					logs={logs}
					logsFailed={logsFailed}
				/>
			</div>

			<ConfirmDialog
				type="delete"
				open={isForceCancelOpen}
				title={`Force cancel ${buildName}?`}
				description={`${buildName} ends at once. Terraform may still be running on the provisioner, and has to be stopped before the next apply.`}
				confirmText="Force cancel"
				cancelText="Go back"
				onClose={() => setIsForceCancelOpen(false)}
				onConfirm={() => {
					setIsForceCancelOpen(false);
					onForceCancel();
				}}
				onCloseAutoFocus={(event) => {
					event.preventDefault();
					forceCancelButtonRef.current?.focus();
				}}
			/>
		</div>
	);
};

const tabLabels: Record<FoundationBuildTab, string> = {
	changes: "Changes",
	files: "Files",
	logs: "Logs",
};

const statusSeverity: Record<
	FoundationBuild["job"]["status"],
	AlertProps["severity"]
> = {
	pending: "info",
	running: "info",
	canceling: "warning",
	succeeded: "success",
	failed: "error",
	canceled: "info",
	unknown: "info",
};

type BuildTabContentProps = {
	build: FoundationBuild;
	version: QueryRead<FoundationVersion>;
	tab: FoundationBuildTab;
	logs: ProvisionerJobLog[] | undefined;
	logsFailed: boolean;
};

const BuildTabContent: React.FC<BuildTabContentProps> = ({
	build,
	version,
	tab,
	logs,
	logsFailed,
}) => {
	switch (tab) {
		case "logs":
			return (
				<BuildLogs
					logs={logs}
					isActive={isActiveFoundationBuild(build)}
					hasFailed={logsFailed}
				/>
			);
		case "files":
			if (version.data) {
				return <FoundationVersionFiles version={version.data} />;
			}
			if (version.error) {
				return <ErrorAlert error={version.error} />;
			}
			return <Loader />;
		case "changes":
			return <PlanChanges plan={build} showsWorkspaces />;
	}
};

type BuildLogsProps = {
	logs: ProvisionerJobLog[] | undefined;
	isActive: boolean;
	hasFailed: boolean;
};

const BuildLogs: React.FC<BuildLogsProps> = ({ logs, isActive, hasFailed }) => {
	if (logs && logs.length > 0) {
		return (
			<WorkspaceBuildLogs
				role="region"
				aria-label="Logs"
				logs={logs}
				hideTimestamps
				disableAutoscroll={!isActive}
			/>
		);
	}
	if (hasFailed) {
		return <SecondaryText>The logs could not be read.</SecondaryText>;
	}
	if (isActive) {
		return <SecondaryText>No logs yet.</SecondaryText>;
	}
	if (logs) {
		return <SecondaryText>No logs.</SecondaryText>;
	}
	return <Loader />;
};
