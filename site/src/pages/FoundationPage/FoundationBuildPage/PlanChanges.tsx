import type {
	FoundationBuild,
	FoundationOutputChange,
} from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { SecondaryText } from "#/modules/foundations/SecondaryText";
import { SectionHeading } from "#/modules/foundations/SectionHeading";
import { SensitiveBadge } from "#/modules/foundations/SensitiveBadge";
import { PlanDiff } from "./PlanDiff";
import { changedOutputs, outputChangeLabel, planCounts } from "./planSummary";

type PlanChangesProps = {
	plan: FoundationBuild;
	/** Whether to list the workspaces that a succeeded Plan may affect. */
	showsWorkspaces: boolean;
};

/** What a Plan changes: its resource counts, its diff, and its outputs. */
export const PlanChanges: React.FC<PlanChangesProps> = ({
	plan,
	showsWorkspaces,
}) => {
	const summary = plan.plan_summary;
	if (!summary) {
		return <SecondaryText>Terraform wrote no plan.</SecondaryText>;
	}

	const counts = planCounts(summary.resource_changes);
	const outputs = changedOutputs(summary.output_changes);
	const templates = plan.plan_review?.templates;

	return (
		<div className="flex flex-col gap-10">
			<section className="flex flex-col gap-4">
				<div className="flex flex-wrap items-center gap-3">
					<SectionHeading as="h3" title="Infrastructure" />
					<Badge>{counts.add} to add</Badge>
					<Badge variant={counts.change > 0 ? "warning" : "default"}>
						{counts.change} to change
					</Badge>
					<Badge variant={counts.destroy > 0 ? "destructive" : "default"}>
						{counts.destroy} to destroy
					</Badge>
				</div>
				{plan.plan_diff ? (
					<PlanDiff diff={plan.plan_diff} />
				) : (
					<SecondaryText>
						Terraform's rendering of the plan is not stored.
					</SecondaryText>
				)}
			</section>

			{plan.job.status !== "failed" && (
				<section className="flex flex-col gap-4">
					<SectionHeading as="h3" title="Outputs" />
					{outputs.length > 0 ? (
						<Table aria-label="Output changes">
							<TableHeader>
								<TableRow>
									<TableHead className="w-2/5">Name</TableHead>
									<TableHead>Change</TableHead>
								</TableRow>
							</TableHeader>
							<TableBody>
								{outputs.map((output) => (
									<OutputChangeRow key={output.name} output={output} />
								))}
							</TableBody>
						</Table>
					) : (
						<p className="m-0 rounded-lg border border-solid border-border px-6 py-5 text-sm text-content-secondary">
							No outputs change.
						</p>
					)}
				</section>
			)}

			{showsWorkspaces && plan.job.status === "succeeded" && templates && (
				<section className="flex flex-col gap-4">
					<SectionHeading
						as="h3"
						title="Workspaces affected"
						description={`Running workspaces may see infrastructure changes as soon as the ${plan.plan_mode === "destroy" ? "destroy" : "apply"} finishes.`}
					/>
					<Table aria-label="Workspaces affected">
						<TableHeader>
							<TableRow>
								<TableHead className="w-1/2">Template</TableHead>
								<TableHead className="w-1/4">Running</TableHead>
								<TableHead>Stopped</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody>
							{templates.length > 0 ? (
								templates.map((template) => (
									<TableRow key={template.id}>
										<TableCell className="text-content-primary">
											{template.name}
										</TableCell>
										<TableCell className="text-content-primary">
											{template.running_workspaces}
										</TableCell>
										<TableCell className="text-content-primary">
											{template.stopped_workspaces}
										</TableCell>
									</TableRow>
								))
							) : (
								<TableEmpty
									message="No workspaces depend on this foundation."
									isCompact
								/>
							)}
						</TableBody>
					</Table>
				</section>
			)}
		</div>
	);
};

type OutputChangeRowProps = {
	output: FoundationOutputChange;
};

const OutputChangeRow: React.FC<OutputChangeRowProps> = ({ output }) => {
	return (
		<TableRow>
			<TableCell className="font-mono text-content-primary">
				{output.name}
			</TableCell>
			<TableCell>
				<span className="flex flex-wrap items-center gap-2">
					{outputChangeLabel(output.actions)}
					{output.after_unknown && (
						<span className="text-content-secondary">known after apply</span>
					)}
					{output.sensitive && <SensitiveBadge />}
				</span>
			</TableCell>
		</TableRow>
	);
};
