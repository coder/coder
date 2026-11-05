import type {
	FoundationOutputChange,
	FoundationResourceChange,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Badge, type BadgeProps } from "#/components/Badge/Badge";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { pluralize } from "#/utils/text";
import {
	describeResourceChangeCount,
	getOutputChangeKind,
	groupResourceChanges,
	isBreakingOutputChange,
	type OutputChangeKind,
	resourceChangeKindLabels,
} from "./planChanges";

type FoundationPlanChangesProps = {
	resourceChanges: readonly FoundationResourceChange[];
	outputChanges: readonly FoundationOutputChange[];
};

/**
 * Lists the resource and output changes of a Plan, highlighting the ones that
 * destroy infrastructure or can break templates. Plans never carry values.
 */
export const FoundationPlanChanges: React.FC<FoundationPlanChangesProps> = ({
	resourceChanges,
	outputChanges,
}) => {
	const groups = groupResourceChanges(resourceChanges);
	const summary = groups
		.map((group) =>
			describeResourceChangeCount(group.kind, group.changes.length),
		)
		.join(", ");
	const breakingCount = outputChanges.filter(isBreakingOutputChange).length;

	return (
		<div className="flex flex-col gap-6">
			<div className="flex flex-col gap-2">
				<p className="m-0 text-sm text-content-secondary">
					{summary ? `Resources: ${summary}.` : "No resource changes."}
				</p>
				{groups.length > 0 && (
					<Table aria-label="Resource changes">
						<TableHeader>
							<TableRow>
								<TableHead className="w-32">Action</TableHead>
								<TableHead>Resource</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody>
							{groups.flatMap((group) =>
								group.changes.map((change) => (
									<TableRow key={change.address}>
										<TableCell>
											<Badge
												size="sm"
												variant={
													group.kind === "delete" || group.kind === "replace"
														? "destructive"
														: "default"
												}
											>
												{resourceChangeKindLabels[group.kind]}
											</Badge>
										</TableCell>
										<TableCell className="font-mono break-all">
											{change.address}
										</TableCell>
									</TableRow>
								)),
							)}
						</TableBody>
					</Table>
				)}
			</div>

			<div className="flex flex-col gap-2">
				{breakingCount > 0 && (
					<Alert severity="warning" prominent>
						<AlertTitle>
							{pluralize(breakingCount, "output change", "output changes")} can
							break templates
						</AlertTitle>
						<AlertDescription>
							Templates that read a removed output, or one whose type or
							sensitivity changes, can fail to build. Add new outputs instead of
							changing existing ones.
						</AlertDescription>
					</Alert>
				)}
				<p className="m-0 text-sm text-content-secondary">
					Outputs are listed without their values.
				</p>
				<Table aria-label="Output changes">
					<TableHeader>
						<TableRow>
							<TableHead className="w-2/5">Output</TableHead>
							<TableHead>Change</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{outputChanges.length === 0 ? (
							<TableEmpty isCompact message="No outputs" />
						) : (
							outputChanges.map((change) => (
								<OutputChangeRow key={change.name} change={change} />
							))
						)}
					</TableBody>
				</Table>
			</div>
		</div>
	);
};

const outputChangeBadges: Record<
	OutputChangeKind,
	{ label: string; variant: NonNullable<BadgeProps["variant"]> }
> = {
	added: { label: "Added", variant: "green" },
	changed: { label: "Changed", variant: "warning" },
	removed: { label: "Removed", variant: "destructive" },
	unchanged: { label: "Unchanged", variant: "default" },
};

type OutputChangeRowProps = {
	change: FoundationOutputChange;
};

const OutputChangeRow: React.FC<OutputChangeRowProps> = ({ change }) => {
	const kind = getOutputChangeKind(change);
	const { label, variant } = outputChangeBadges[kind];

	return (
		<TableRow>
			<TableCell className="font-mono break-all">{change.name}</TableCell>
			<TableCell>
				<div className="flex flex-col items-start gap-1">
					<div className="flex flex-wrap gap-1">
						<Badge size="sm" variant={variant}>
							{label}
						</Badge>
						{change.type_changed && (
							<Badge size="sm" variant="destructive">
								Type changes
							</Badge>
						)}
						{change.sensitivity_changed && (
							<Badge size="sm" variant="destructive">
								Sensitivity changes
							</Badge>
						)}
						{change.after_unknown && kind !== "removed" && (
							<Badge size="sm" variant="warning">
								Known after Apply
							</Badge>
						)}
						{/* `sensitive` is true when either the current or the planned
						    output is sensitive, so it misleads once sensitivity changes. */}
						{change.sensitive && !change.sensitivity_changed && (
							<Badge size="sm">Sensitive</Badge>
						)}
					</div>
					{isBreakingOutputChange(change) && (
						<span>Templates that read this output break.</span>
					)}
					{change.after_unknown && kind !== "removed" && (
						<span>Terraform computes the new value during the Apply.</span>
					)}
				</div>
			</TableCell>
		</TableRow>
	);
};
