import { cn } from "cn";
import {
	ChevronDownIcon,
	ChevronRightIcon,
	CircleCheckIcon,
	CircleDashedIcon,
	CircleHelpIcon,
} from "lucide-react";
import { Fragment, useState } from "react";
import { Badge } from "#/components/Badge/Badge";
import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import {
	Tooltip,
	TooltipContent,
	TooltipMessage,
	TooltipTitle,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { OwnerBadge, SectionHeading, ShareBar } from "./StartupTimeParts";
import {
	INSTRUMENTATION_LABELS,
	type Instrumentation,
	STAGES,
} from "./startupTimeModel";
import {
	type BreakdownGroup,
	type BreakdownRow,
	formatDuration,
	formatShare,
} from "./startupTimeStats";

type StageBreakdownTableProps = {
	id: string;
	groups: readonly BreakdownGroup[];
	showEngineeringNotes: boolean;
};

export const StageBreakdownTable: React.FC<StageBreakdownTableProps> = ({
	id,
	groups,
	showEngineeringNotes,
}) => {
	const largestGroup = [...groups].sort((a, b) => b.share - a.share)[0];
	const [expanded, setExpanded] = useState<ReadonlySet<string>>(
		() => new Set(largestGroup ? [largestGroup.group.id] : []),
	);
	const toggle = (id: string) => {
		setExpanded((current) => {
			const next = new Set(current);
			if (next.has(id)) {
				next.delete(id);
			} else {
				next.add(id);
			}
			return next;
		});
	};
	const allExpanded = groups.every((group) => expanded.has(group.group.id));

	return (
		<section id={id} className="scroll-mt-24">
			<SectionHeading
				eyebrow="Breakdown"
				title="Where the time goes"
				description="Each stage of a start, grouped by where it runs. Open a group to see its steps, resources, and scripts."
				actions={
					<button
						type="button"
						className="cursor-pointer border-none bg-transparent p-0 text-xs text-content-link hover:underline"
						onClick={() =>
							setExpanded(
								allExpanded
									? new Set()
									: new Set(groups.map((group) => group.group.id)),
							)
						}
					>
						{allExpanded ? "Collapse all" : "Expand all"}
					</button>
				}
			/>
			<div className="overflow-hidden rounded-lg border border-solid border-border bg-surface-secondary">
				<Table aria-label="Startup time by stage" className="text-sm">
					<TableHeader>
						<TableRow>
							<TableHead className="w-[40%]">Stage</TableHead>
							<TableHead>Who can speed it up</TableHead>
							<TableHead className="text-right">
								<HeaderWithHelp
									label="Typical"
									help="Half of the starts that ran this stage were faster than this."
								/>
							</TableHead>
							<TableHead className="text-right">
								<HeaderWithHelp
									label="Slow (1 in 10)"
									help="1 in 10 starts that ran this stage took longer than this."
								/>
							</TableHead>
							<TableHead>
								<HeaderWithHelp
									label="Share of wait"
									help="How much of the total wait this stage caused. Scripts run at the same time, so the wait goes to the blocking script that finished last."
								/>
							</TableHead>
							{showEngineeringNotes && <TableHead>Measured today?</TableHead>}
						</TableRow>
					</TableHeader>
					<TableBody>
						{groups.map((group) => {
							const isOpen = expanded.has(group.group.id);
							return (
								<Fragment key={group.group.id}>
									<TableRow className="bg-surface-secondary">
										<TableCell>
											<button
												type="button"
												aria-expanded={isOpen}
												onClick={() => toggle(group.group.id)}
												className="flex cursor-pointer items-center gap-2 border-none bg-transparent p-0 text-left text-sm font-semibold text-content-primary"
											>
												{isOpen ? (
													<ChevronDownIcon className="size-icon-sm" />
												) : (
													<ChevronRightIcon className="size-icon-sm" />
												)}
												{group.group.label}
												<span className="text-xs font-normal text-content-secondary">
													{group.rows.length}{" "}
													{group.rows.length === 1 ? "step" : "steps"}, runs in{" "}
													{group.group.runsIn.toLowerCase()}
													{group.seenIn < 0.95 &&
														`, in ${formatShare(group.seenIn)} of starts`}
												</span>
											</button>
										</TableCell>
										<TableCell>
											<div className="flex flex-wrap gap-1">
												{group.owners.map((owner) => (
													<OwnerBadge key={owner} owner={owner} />
												))}
											</div>
										</TableCell>
										<TableCell className="text-right font-mono tabular-nums text-content-primary">
											{formatDuration(group.typicalMs)}
										</TableCell>
										<TableCell className="text-right font-mono tabular-nums text-content-primary">
											{formatDuration(group.slowMs)}
										</TableCell>
										<TableCell>
											<ShareBar
												share={group.share}
												owner={
													group.owners.length === 1
														? group.owners[0]
														: "unknown"
												}
											/>
										</TableCell>
										{showEngineeringNotes && <TableCell />}
									</TableRow>
									{isOpen &&
										group.rows.map((row) => (
											<StageRow
												key={row.key}
												row={row}
												showEngineeringNotes={showEngineeringNotes}
											/>
										))}
								</Fragment>
							);
						})}
					</TableBody>
				</Table>
			</div>
		</section>
	);
};

const StageRow: React.FC<{
	row: BreakdownRow;
	showEngineeringNotes: boolean;
}> = ({ row, showEngineeringNotes }) => {
	const definition = STAGES[row.stage];
	const isScript = row.stage === "startup_script";
	return (
		<TableRow className="bg-surface-primary/50">
			<TableCell className="pl-12">
				<div className="flex flex-wrap items-center gap-2">
					<Tooltip>
						<TooltipTrigger asChild>
							<span
								className={cn(
									"text-content-primary",
									row.label !== definition.label && "font-mono text-xs",
									isScript && "font-sans text-sm",
								)}
							>
								{row.label}
							</span>
						</TooltipTrigger>
						<TooltipContent className="max-w-80">
							{definition.description}
						</TooltipContent>
					</Tooltip>
					{isScript && (
						<Badge
							size="sm"
							variant={row.blocksReady ? "warning" : "default"}
							className="px-1.5"
						>
							{row.blocksReady ? "Blocks login" : "Runs in background"}
						</Badge>
					)}
					{row.seenIn < 0.95 && (
						<span className="text-xs text-content-secondary">
							in {formatShare(row.seenIn)} of starts
						</span>
					)}
				</div>
			</TableCell>
			<TableCell>
				<OwnerBadge owner={row.owner} />
			</TableCell>
			<TableCell className="text-right font-mono text-xs tabular-nums">
				{formatDuration(row.typicalMs)}
			</TableCell>
			<TableCell className="text-right font-mono text-xs tabular-nums">
				{formatDuration(row.slowMs)}
			</TableCell>
			<TableCell>
				{isScript && !row.blocksReady ? (
					<span className="text-xs text-content-secondary">
						Doesn't delay ready
					</span>
				) : (
					<ShareBar share={row.share} owner={row.owner} />
				)}
			</TableCell>
			{showEngineeringNotes && (
				<TableCell>
					<InstrumentationStatus
						status={definition.instrumentation}
						note={definition.engineeringNote}
					/>
				</TableCell>
			)}
		</TableRow>
	);
};

const instrumentationIcons: Record<Instrumentation, React.ReactNode> = {
	measured: <CircleCheckIcon className="size-icon-xs text-content-success" />,
	inferred: <CircleHelpIcon className="size-icon-xs text-content-warning" />,
	missing: (
		<CircleDashedIcon className="size-icon-xs text-content-destructive" />
	),
};

const InstrumentationStatus: React.FC<{
	status: Instrumentation;
	note: string;
}> = ({ status, note }) => (
	<Tooltip>
		<TooltipTrigger asChild>
			<span className="inline-flex items-center gap-1.5 text-xs">
				{instrumentationIcons[status]}
				{INSTRUMENTATION_LABELS[status]}
			</span>
		</TooltipTrigger>
		<TooltipContent className="max-w-80">{note}</TooltipContent>
	</Tooltip>
);

const HeaderWithHelp: React.FC<{ label: string; help: string }> = ({
	label,
	help,
}) => (
	<span className="inline-flex items-center gap-1">
		{label}
		<InfoTooltip size="small">
			<TooltipTitle>{label}</TooltipTitle>
			<TooltipMessage>{help}</TooltipMessage>
		</InfoTooltip>
	</span>
);
