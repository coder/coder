import dayjs, { type Dayjs } from "dayjs";
import duration from "dayjs/plugin/duration";
import capitalize from "lodash/capitalize";
import { useEffect, useState } from "react";
import type {
	Template,
	TransitionStats,
	Workspace,
} from "#/api/typesGenerated";
import LinearProgress from "#/components/LinearProgress/LinearProgress";

dayjs.extend(duration);

// getActiveTransitionStats gets the build estimate for the workspace,
// if it is in a transition state.
export const getActiveTransitionStats = (
	template: Template,
	workspace: Workspace,
): TransitionStats | undefined => {
	const status = workspace.latest_build.status;

	switch (status) {
		case "starting":
			return template.build_time_stats.start;
		case "stopping":
			return template.build_time_stats.stop;
		case "deleting":
			return template.build_time_stats.delete;
		default:
			return undefined;
	}
};

const estimateFinish = (
	startedAt: Dayjs,
	p50: number,
	p95: number,
): [number | undefined, string] => {
	const sinceStart = dayjs().diff(startedAt);
	const secondsLeft = (est: number) => {
		const max = Math.max(
			Math.ceil(dayjs.duration((1 - sinceStart / est) * est).asSeconds()),
			0,
		);
		return Number.isNaN(max) ? 0 : max;
	};

	// Under-promise, over-deliver with the 95th percentile estimate.
	const highGuess = secondsLeft(p95);

	const anyMomentNow: [number | undefined, string] = [
		undefined,
		"Any moment now...",
	];

	const p50percent = (sinceStart * 100) / p50;
	if (highGuess <= 0) {
		return anyMomentNow;
	}

	return [p50percent, `Up to ${highGuess} seconds remaining...`];
};

type WorkspaceBuildProgressProps = {
	workspace: Workspace;
	transitionStats?: TransitionStats;
	label?: string;
	failed?: boolean;
	error?: string;
};

export const WorkspaceBuildProgress: React.FC<WorkspaceBuildProgressProps> = ({
	workspace,
	transitionStats,
	label,
	failed,
	error,
}) => {
	const job = workspace.latest_build.job;
	const [estimate, setEstimate] = useState<{
		buildId: string;
		value?: number;
		text: string;
	}>();
	const buildId = workspace.latest_build.id;
	const activeEstimate =
		estimate?.buildId === buildId &&
		transitionStats &&
		job?.status === "running"
			? estimate
			: undefined;
	const progressValue = activeEstimate?.value;

	// By default workspace is updated every second, which can cause visual stutter
	// when the build estimate is a few seconds. The timer ensures no observable
	// stutter in all cases.
	useEffect(() => {
		const updateProgress = () => {
			if (
				job === undefined ||
				job.status !== "running" ||
				transitionStats?.P50 === undefined ||
				transitionStats.P95 === undefined ||
				transitionStats.P50 === null ||
				transitionStats.P95 === null
			) {
				return;
			}

			const [est, text] = estimateFinish(
				dayjs(job.started_at),
				transitionStats.P50,
				transitionStats.P95,
			);
			setEstimate({ buildId, value: est, text });
		};
		const updateTimer = requestAnimationFrame(updateProgress);
		return () => {
			cancelAnimationFrame(updateTimer);
		};
	}, [buildId, progressValue, job, transitionStats]);

	// HACK: the codersdk type generator doesn't support null values, but this
	// can be null when the template is new.
	if (!label && typeof transitionStats?.P50 !== "number") {
		return null;
	}
	return (
		<div className="px-0.5">
			{failed ? (
				<div
					aria-hidden="true"
					className="h-1 rounded-full bg-content-destructive"
				/>
			) : (
				<LinearProgress
					aria-label={label ?? "Workspace build progress"}
					data-pixel="ignore"
					value={progressValue !== undefined ? progressValue : 0}
					variant={
						// There is an initial state where progressValue may be undefined
						// (e.g. the build isn't yet running). If we flicker from the
						// indeterminate bar to the determinate bar, the vigilant user
						// perceives the bar jumping from 100% to 0%.
						typeof transitionStats?.P50 === "number" &&
						progressValue !== undefined &&
						progressValue < 100
							? "determinate"
							: "indeterminate"
					}
				/>
			)}
			<div
				className="flex mt-2.5 justify-between"
				role={error ? "alert" : undefined}
			>
				<div className="block text-xs font-semibold text-content-secondary">
					{label ?? `${capitalize(workspace.latest_build.status)} workspace...`}
					{error && <div>{error}</div>}
				</div>
				<div
					className="block text-xs font-semibold text-content-secondary"
					data-pixel="ignore"
				>
					{!failed && activeEstimate?.text}
				</div>
			</div>
		</div>
	);
};
