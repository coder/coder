import { useRef, useState } from "react";
import type {
	Foundation,
	FoundationBuild,
	FoundationVersion,
	ProvisionerJobLog,
} from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { Loader } from "#/components/Loader/Loader";
import { LinkTabs, LinkTabsList, TabLink } from "#/components/Tabs/Tabs";
import { BannerText } from "#/modules/foundations/BannerText";
import { FoundationOutputsTable } from "#/modules/foundations/FoundationOutputsTable";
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
import { ApplyBanner } from "./ApplyBanner";
import { failureStanding, resultStanding } from "./applyResult";
import { BuildActions } from "./BuildActions";
import type { FoundationBuildTab } from "./buildTabs";
import { FoundationApplyDialog } from "./FoundationApplyDialog";
import { FoundationBuildHeader } from "./FoundationBuildHeader";
import { PlanBanner } from "./PlanBanner";
import { PlanChanges } from "./PlanChanges";
import { planRunBy } from "./planSummary";

type FoundationBuildPageViewProps = {
	organizationName: string;
	foundationName: string;
	foundation: Foundation;
	build: FoundationBuild;
	/** The first page of the foundation's builds; undefined until read. */
	builds: readonly FoundationBuild[] | undefined;
	/** A failed read of the build, its Plan or the builds, shown once. */
	error: unknown;
	/** The read of the build's version, made while the Files tab shows. */
	version: QueryRead<FoundationVersion>;
	/** For an Apply or Destroy: the read of the Plan it runs. */
	reviewedPlan: QueryRead<FoundationBuild> | undefined;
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
	canApplyFoundation: boolean;
	isApplyDialogOpen: boolean;
	isApplying: boolean;
	applyError: unknown;
	onOpenApplyDialog: () => void;
	onCloseApplyDialog: () => void;
	onConfirmApply: () => void;
	now: Date;
};

/** The page of one foundation build: a Plan, an Apply or a Destroy. */
export const FoundationBuildPageView: React.FC<
	FoundationBuildPageViewProps
> = ({
	organizationName,
	foundationName,
	foundation,
	build,
	builds,
	error,
	version,
	reviewedPlan,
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
	canApplyFoundation,
	isApplyDialogOpen,
	isApplying,
	applyError,
	onOpenApplyDialog,
	onCloseApplyDialog,
	onConfirmApply,
	now,
}) => {
	const [isForceCancelOpen, setIsForceCancelOpen] = useState(false);
	const forceCancelButtonRef = useRef<HTMLButtonElement>(null);
	const applyButtonRef = useRef<HTMLButtonElement>(null);
	const buildName = foundationBuildName(build);
	const isActive = isActiveFoundationBuild(build);

	return (
		<div className="flex flex-col gap-6">
			{Boolean(error) && <ErrorAlert error={error} />}

			<FoundationBuildHeader
				organizationName={organizationName}
				foundationName={foundationName}
				build={build}
				reviewedPlan={reviewedPlan}
				now={now}
				actions={
					<BuildActions
						organizationName={organizationName}
						foundationName={foundationName}
						build={build}
						reviewedPlan={reviewedPlan}
						canCancel={canCancel}
						isCanceling={isCanceling}
						onCancel={onCancel}
						forceCancelButtonRef={forceCancelButtonRef}
						onOpenForceCancel={() => setIsForceCancelOpen(true)}
						canPlanAgain={canPlanAgain}
						isPlanning={isPlanning}
						onPlanAgain={onPlanAgain}
						canApplyFoundation={canApplyFoundation}
						applyButtonRef={applyButtonRef}
						onOpenApplyDialog={onOpenApplyDialog}
					/>
				}
			/>

			<BuildBanner
				organizationName={organizationName}
				foundationName={foundationName}
				foundation={foundation}
				build={build}
				builds={builds}
				reviewedPlan={reviewedPlan}
				isActive={isActive}
				now={now}
			/>

			<LinkTabs active={tab}>
				<LinkTabsList>
					{tabs.map((value) => (
						<TabLink key={value} to={{ search: `tab=${value}` }} value={value}>
							{tabLabels[value]}
						</TabLink>
					))}
				</LinkTabsList>
			</LinkTabs>

			<BuildTabContent
				build={build}
				isActive={isActive}
				version={version}
				tab={tab}
				logs={logs}
				logsFailed={logsFailed}
				reviewedPlan={reviewedPlan}
			/>

			{canApplyFoundation && build.action === "plan" && (
				<FoundationApplyDialog
					plan={build}
					foundationName={foundation.name}
					isOpen={isApplyDialogOpen}
					isPending={isApplying}
					error={applyError}
					onClose={onCloseApplyDialog}
					onConfirm={onConfirmApply}
					onCloseAutoFocus={(event) => {
						event.preventDefault();
						applyButtonRef.current?.focus();
					}}
				/>
			)}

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

type BuildBannerProps = {
	organizationName: string;
	foundationName: string;
	foundation: Foundation;
	build: FoundationBuild;
	builds: readonly FoundationBuild[] | undefined;
	reviewedPlan: QueryRead<FoundationBuild> | undefined;
	isActive: boolean;
	now: Date;
};

const BuildBanner: React.FC<BuildBannerProps> = ({
	organizationName,
	foundationName,
	foundation,
	build,
	builds,
	reviewedPlan,
	isActive,
	now,
}) => {
	if (isActive || build.job.status === "unknown") {
		return (
			<Alert
				role="note"
				severity={build.job.status === "canceling" ? "warning" : "info"}
			>
				<BannerText title={foundationBuildStatusText(build, now)} />
			</Alert>
		);
	}
	if (build.action === "plan") {
		return (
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
		);
	}
	const failure = failureStanding(foundation, build, builds);
	return (
		<ApplyBanner
			build={build}
			reviewedPlan={reviewedPlan?.data}
			resultStanding={resultStanding(foundation, build, builds)}
			failureStanding={failure}
			showStateNote={
				failure === "current" && foundation.state_may_be_incomplete
			}
		/>
	);
};

const tabLabels: Record<FoundationBuildTab, string> = {
	changes: "Changes",
	files: "Files",
	logs: "Logs",
	outputs: "Outputs",
};

type BuildTabContentProps = {
	build: FoundationBuild;
	isActive: boolean;
	version: QueryRead<FoundationVersion>;
	tab: FoundationBuildTab;
	logs: ProvisionerJobLog[] | undefined;
	logsFailed: boolean;
	reviewedPlan: QueryRead<FoundationBuild> | undefined;
};

const BuildTabContent: React.FC<BuildTabContentProps> = ({
	build,
	isActive,
	version,
	tab,
	logs,
	logsFailed,
	reviewedPlan,
}) => {
	switch (tab) {
		case "logs":
			return (
				<BuildLogs logs={logs} isActive={isActive} hasFailed={logsFailed} />
			);
		case "files":
			if (version.data) {
				return <FoundationVersionFiles version={version.data} />;
			}
			if (version.error) {
				return <ErrorAlert error={version.error} />;
			}
			return <Loader />;
		case "outputs":
			return (
				<FoundationOutputsTable
					outputs={build.outputs ?? []}
					emptyMessage="This apply published no outputs."
				/>
			);
		case "changes":
			if (build.action === "plan") {
				return <PlanChanges plan={build} showWorkspaces />;
			}
			if (reviewedPlan?.data) {
				return <PlanChanges plan={reviewedPlan.data} showWorkspaces={false} />;
			}
			if (reviewedPlan?.error) {
				return (
					<SecondaryText>The reviewed plan could not be read.</SecondaryText>
				);
			}
			return <Loader />;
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
