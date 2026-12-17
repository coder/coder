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
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import {
	foundationBuildStatusText,
	isActiveFoundationBuild,
} from "#/modules/foundations/foundationBuildStatus";
import type { QueryRead } from "#/modules/foundations/queryRead";
import { WorkspaceBuildLogs } from "#/modules/workspaces/WorkspaceBuildLogs/WorkspaceBuildLogs";
import { BuildActions } from "./BuildActions";
import { FoundationBuildHeader } from "./FoundationBuildHeader";

type FoundationBuildPageViewProps = {
	organizationName: string;
	foundationName: string;
	build: FoundationBuild;
	/** A failed read of the build, shown once. */
	error: unknown;
	version: QueryRead<FoundationVersion>;
	/** Undefined until the first log arrives or the log stream ends. */
	logs: ProvisionerJobLog[] | undefined;
	/** Whether the log stream failed since the last log it received. */
	logsFailed: boolean;
	canCancel: boolean;
	isCanceling: boolean;
	onCancel: () => void;
	onForceCancel: () => void;
	now: Date;
};

/** The page of one foundation build: a Plan, an Apply or a Destroy. */
export const FoundationBuildPageView: React.FC<
	FoundationBuildPageViewProps
> = ({
	organizationName,
	foundationName,
	build,
	error,
	version,
	logs,
	logsFailed,
	canCancel,
	isCanceling,
	onCancel,
	onForceCancel,
	now,
}) => {
	const [isForceCancelOpen, setIsForceCancelOpen] = useState(false);
	const forceCancelButtonRef = useRef<HTMLButtonElement>(null);
	const buildName = foundationBuildName(build);
	const isActive = isActiveFoundationBuild(build);
	const { status } = build.job;

	return (
		<div className="flex flex-col gap-6">
			{Boolean(error) && <ErrorAlert error={error} />}
			{version.error && <ErrorAlert error={version.error} />}

			<FoundationBuildHeader
				organizationName={organizationName}
				foundationName={foundationName}
				build={build}
				version={version}
				now={now}
				actions={
					<BuildActions
						build={build}
						canCancel={canCancel}
						isCanceling={isCanceling}
						onCancel={onCancel}
						forceCancelButtonRef={forceCancelButtonRef}
						onOpenForceCancel={() => setIsForceCancelOpen(true)}
					/>
				}
			/>

			<Alert role="note" severity={statusSeverity[status]}>
				<BannerText title={foundationBuildStatusText(build, now)}>
					{status === "failed" && build.job.error}
				</BannerText>
			</Alert>

			<div className="flex flex-col gap-6">
				<LinkTabs active="logs">
					<LinkTabsList>
						<TabLink to={{ search: "tab=logs" }} value="logs">
							Logs
						</TabLink>
					</LinkTabsList>
				</LinkTabs>

				<BuildLogs logs={logs} isActive={isActive} hasFailed={logsFailed} />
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
				tabIndex={0}
				logs={logs}
				hideTimestamps
				disableAutoscroll={!isActive}
			/>
		);
	}
	if (hasFailed) {
		return (
			<p className="m-0 text-sm text-content-secondary">
				The logs could not be read.
			</p>
		);
	}
	if (isActive) {
		return <p className="m-0 text-sm text-content-secondary">No logs yet.</p>;
	}
	if (logs) {
		return <p className="m-0 text-sm text-content-secondary">No logs.</p>;
	}
	return <Loader />;
};
