import type { FoundationBuild } from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { BannerText } from "#/modules/foundations/BannerText";
import { StateNote } from "#/modules/foundations/StateNote";
import type { ResultStanding } from "./applyResult";
import { changedOutputs } from "./planSummary";

type ApplyBannerProps = {
	/** An Apply or Destroy whose job has finished. */
	build: FoundationBuild;
	/** The Plan that the build runs, once read. */
	reviewedPlan: FoundationBuild | undefined;
	/** Whether the build is the foundation's current result. */
	resultStanding: ResultStanding;
	/** Whether the foundation's failed status comes from the build. */
	failureStanding: ResultStanding;
	showStateNote: boolean;
};

/** What a finished Apply or Destroy did, and what clears a failure. */
export const ApplyBanner: React.FC<ApplyBannerProps> = ({
	build,
	reviewedPlan,
	resultStanding,
	failureStanding,
	showStateNote,
}) => {
	const isApply = build.action === "apply";

	if (build.job.status === "succeeded") {
		if (resultStanding !== "current") {
			return (
				<Alert>
					<BannerText
						title={
							isApply ? "This apply succeeded." : "This destroy succeeded."
						}
					>
						{resultStanding === "superseded" &&
							"A newer apply or destroy has finished since."}
					</BannerText>
				</Alert>
			);
		}
		return (
			<Alert severity="success">
				{isApply ? (
					<BannerText title="Applied.">
						{reviewedPlan && <OutputsResult plan={reviewedPlan} />}
					</BannerText>
				) : (
					<BannerText title="Destroyed.">
						Workspace starts get no outputs.
					</BannerText>
				)}
			</Alert>
		);
	}

	const kind = isApply ? "apply" : "destroy";
	const isFailed = build.job.status === "failed";
	let note: string | undefined;
	if (!build.job.worker_id) {
		note = "It ended before a provisioner took it and changed nothing.";
	} else if (failureStanding === "current") {
		note = "A new plan and apply clear the foundation's failed status.";
	}
	return (
		<Alert severity={isFailed ? "error" : "info"} prominent={isFailed}>
			<BannerText
				title={isFailed ? `The ${kind} failed.` : `The ${kind} was canceled.`}
			>
				{note}
			</BannerText>
			{build.job.error && (
				<pre className="m-0 mt-2 whitespace-pre-wrap text-xs text-highlight-red">
					{build.job.error}
				</pre>
			)}
			{showStateNote && <StateNote />}
		</Alert>
	);
};

type OutputsResultProps = {
	plan: FoundationBuild;
};

const OutputsResult: React.FC<OutputsResultProps> = ({ plan }) => {
	const count = changedOutputs(plan.plan_summary?.output_changes ?? []).length;
	if (count === 0) {
		return "Outputs are unchanged.";
	}
	return `${count} ${count === 1 ? "output" : "outputs"} changed. Workspaces get them on their next start.`;
};
