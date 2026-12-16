import { cn } from "cn";
import type { ProvisionerJobLog } from "#/api/typesGenerated";
import { Loader } from "#/components/Loader/Loader";
import { WorkspaceBuildLogs } from "#/modules/workspaces/WorkspaceBuildLogs/WorkspaceBuildLogs";

type WorkspaceBuildLogsSectionProps = {
	logs?: ProvisionerJobLog[];
	previous?: boolean;
	streamStatus?: "closed" | "error";
};

export const WorkspaceBuildLogsSection: React.FC<
	WorkspaceBuildLogsSectionProps
> = ({ logs, previous, streamStatus }) => {
	return (
		<div className="rounded-lg border overflow-hidden bg-surface-primary">
			<header
				className={cn(
					"bg-surface-secondary border-b",
					"px-2 py-2 pl-6 flex items-center",
					"text-sm",
				)}
			>
				{previous ? "Previous build logs" : "Build logs"}
			</header>
			<div className="h-100 overflow-y-auto">
				{logs ? (
					<WorkspaceBuildLogs
						sticky
						logs={logs}
						className="rounded-none border-none"
					/>
				) : (
					<div
						className="flex items-center justify-center gap-2 size-full"
						role="status"
					>
						{streamStatus === "error" ? (
							"Couldn’t load build logs"
						) : streamStatus === "closed" ? (
							"No build logs available"
						) : (
							<>
								<Loader />
								Waiting for build logs…
							</>
						)}
					</div>
				)}
			</div>
		</div>
	);
};
