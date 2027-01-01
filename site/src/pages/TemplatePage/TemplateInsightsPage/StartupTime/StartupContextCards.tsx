import {
	ClockIcon,
	EyeOffIcon,
	GitCommitHorizontalIcon,
	ZapIcon,
} from "lucide-react";
import { Button } from "#/components/Button/Button";
import { SectionHeading } from "./StartupTimeParts";
import type { MockStartupDataset } from "./startupTimeMock";
import {
	formatDuration,
	formatShare,
	type PrebuildSummary,
	type QueueHotspot,
	type VersionImpact,
} from "./startupTimeStats";

type StartupContextCardsProps = {
	dataset: MockStartupDataset;
	prebuilds: PrebuildSummary;
	versionImpact: VersionImpact | undefined;
	queueHotspot: QueueHotspot | undefined;
	excludedAutostarts: number;
	includeAutostarts: boolean;
	failedStarts: number;
	includeFailed: boolean;
	onShowFilter: (token: string) => void;
	onIncludeAutostarts: () => void;
	onIncludeFailed: () => void;
};

export const StartupContextCards: React.FC<StartupContextCardsProps> = ({
	dataset,
	prebuilds,
	versionImpact,
	queueHotspot,
	excludedAutostarts,
	includeAutostarts,
	failedStarts,
	includeFailed,
	onShowFilter,
	onIncludeAutostarts,
	onIncludeFailed,
}) => {
	const prebuiltPresets = dataset.presets.filter(
		(preset) => preset.prebuildInstances > 0,
	);
	const versionDelta = versionImpact
		? versionImpact.typicalMs - versionImpact.previousTypicalMs
		: 0;

	return (
		<section>
			<SectionHeading
				title="What shapes these numbers"
				description="Template settings and events that changed startup time in this period."
			/>
			<div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4">
				<ContextCard
					icon={<ZapIcon />}
					title="Prebuilds"
					action={
						prebuilds.missed > 0 ? (
							<Button
								size="sm"
								variant="outline"
								onClick={() => onShowFilter("prebuild:missed")}
							>
								Show {prebuilds.missed} missed{" "}
								{prebuilds.missed === 1 ? "claim" : "claims"}
							</Button>
						) : undefined
					}
				>
					{prebuilds.eligible === 0 ? (
						<p className="m-0">
							No new workspaces used a preset with prebuilds in this period.
						</p>
					) : (
						<>
							<p className="m-0">
								{prebuiltPresets.map((preset) => preset.name).join(", ")} keeps{" "}
								{prebuiltPresets[0]?.prebuildInstances ?? 0} prebuilt workspaces
								ready. {prebuilds.claimed} of {prebuilds.eligible} new
								workspaces on it got one (
								{formatShare(prebuilds.claimed / prebuilds.eligible)}).
							</p>
							<p className="m-0">
								A claim was ready in {formatDuration(prebuilds.claimTypicalMs)}{" "}
								typically.
								{prebuilds.missed > 0 &&
									` ${prebuilds.missed} found the pool empty and waited for a full build, typically ${formatDuration(prebuilds.missTypicalMs)}.`}
							</p>
						</>
					)}
				</ContextCard>

				<ContextCard
					icon={<GitCommitHorizontalIcon />}
					title="Template versions"
					action={
						versionImpact ? (
							<Button
								size="sm"
								variant="outline"
								onClick={() =>
									onShowFilter(`version:${versionImpact.version.name}`)
								}
							>
								Show {versionImpact.version.name} starts
							</Button>
						) : undefined
					}
				>
					{versionImpact ? (
						<>
							<p className="m-0">
								{versionImpact.version.name} ({versionImpact.version.change})
								made a typical start {formatDuration(Math.abs(versionDelta))}{" "}
								{versionDelta >= 0 ? "slower" : "faster"} than{" "}
								{versionImpact.previous}.
							</p>
							{versionImpact.biggestChange &&
								versionImpact.biggestChange.deltaMs > 1000 && (
									<p className="m-0">
										Biggest change: {versionImpact.biggestChange.label}, +
										{formatDuration(versionImpact.biggestChange.deltaMs)} on
										average.
									</p>
								)}
						</>
					) : (
						<p className="m-0">
							Not enough starts on two versions to compare yet.
						</p>
					)}
				</ContextCard>

				<ContextCard icon={<ClockIcon />} title="Provisioner queue">
					{queueHotspot ? (
						<p className="m-0">
							On{" "}
							{new Date(queueHotspot.start).toLocaleString("en-US", {
								weekday: "long",
								month: "short",
								day: "numeric",
								hour: "numeric",
							})}
							, people waited {formatDuration(queueHotspot.averageMs)} on
							average for a free provisioner ({queueHotspot.count} starts). This
							template has {dataset.provisionerDaemons} provisioners.
						</p>
					) : (
						<p className="m-0">
							Builds almost never waited for a provisioner in this period. This
							template has {dataset.provisionerDaemons} provisioners.
						</p>
					)}
				</ContextCard>

				<ContextCard
					icon={<EyeOffIcon />}
					title="Not counted"
					action={
						(!includeAutostarts && excludedAutostarts > 0) ||
						(!includeFailed && failedStarts > 0) ? (
							<div className="flex flex-wrap gap-2">
								{!includeAutostarts && excludedAutostarts > 0 && (
									<Button
										size="sm"
										variant="outline"
										onClick={onIncludeAutostarts}
									>
										Include autostarts
									</Button>
								)}
								{!includeFailed && failedStarts > 0 && (
									<Button size="sm" variant="outline" onClick={onIncludeFailed}>
										Include failed starts
									</Button>
								)}
							</div>
						) : undefined
					}
				>
					<p className="m-0">
						{includeAutostarts
							? "Autostarts are included. Nobody waits on them, so they can make startup look faster or slower than people feel it."
							: `${excludedAutostarts} scheduled autostarts are left out because nobody waits on them.`}
					</p>
					{failedStarts > 0 && (
						<p className="m-0">
							{includeFailed
								? `${failedStarts} failed starts are counted with the time they ran before they stopped. A start that times out can make startup look slower than it is.`
								: `${failedStarts} failed starts are left out of the times. They still show in the failed starts count and in the list below.`}
						</p>
					)}
					<p className="m-0">
						Builds that refill the prebuild pool ({prebuilds.claimed} in this
						period) are left out too. They finish before anyone claims them.
					</p>
				</ContextCard>
			</div>
		</section>
	);
};

const ContextCard: React.FC<{
	icon: React.ReactNode;
	title: string;
	action?: React.ReactNode;
	children: React.ReactNode;
}> = ({ icon, title, action, children }) => (
	<div className="flex flex-col gap-2 rounded-lg border border-surface-quaternary bg-surface-primary p-4 text-sm text-content-secondary">
		<div className="flex items-center gap-2 font-medium text-content-primary [&_svg]:size-icon-sm [&_svg]:text-content-secondary">
			{icon}
			{title}
		</div>
		<div className="flex flex-1 flex-col gap-2 leading-relaxed">{children}</div>
		{action && <div className="pt-1">{action}</div>}
	</div>
);
