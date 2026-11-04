import { useId, useState } from "react";
import { useQuery } from "react-query";
import { foundationImpact } from "#/api/queries/foundations";
import type {
	Foundation,
	FoundationBuild,
	FoundationImpact,
	FoundationPlanSummary,
	FoundationVersion,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import {
	Dialog,
	DialogActions,
	DialogContent,
	DialogDescription,
	DialogFooter,
	DialogHeader,
	DialogTitle,
} from "#/components/Dialog/Dialog";
import { Label } from "#/components/Label/Label";
import { Loader } from "#/components/Loader/Loader";
import { Spinner } from "#/components/Spinner/Spinner";
import { getApplyBlockedReason, isPlanApplicable } from "./builds";
import { CreateFoundationBuildErrorAlert } from "./CreateFoundationBuildErrorAlert";
import {
	CoverageChangeAlerts,
	countDependentWorkspaces,
	DependentWorkspacesTable,
	ImpactSection,
	OutputReferences,
} from "./FoundationImpactDetails";
import { FoundationPlanChanges } from "./FoundationPlanChanges";
import { FoundationVersionName } from "./FoundationVersionName";
import { useCreateFoundationBuild } from "./useCreateFoundationBuild";
import { useOpenerFocusReturn } from "./useOpenerFocusReturn";

type ApplyFoundationDialogProps = {
	foundation: Foundation;
	organizationName: string;
	open: boolean;
	onClose: () => void;
	/** The version to apply. Defaults to the latest version. */
	versionId?: string;
	/** The Plan the user reviewed and chose to apply, whose version applies. */
	planBuild?: FoundationBuild;
	/** The version that Restore copied into the version being applied. */
	restoredFrom?: FoundationVersion;
	/** Whether to offer Run Plan first when the changes are unknown. */
	canPlan: boolean;
};

/**
 * Confirms an Apply after showing what it affects: dependent workspaces,
 * templates losing coverage, the reviewed Plan's changes, and templates that
 * may read changed outputs. Opens the new build once it is created.
 */
export const ApplyFoundationDialog: React.FC<ApplyFoundationDialogProps> = ({
	open,
	onClose,
	...contentProps
}) => {
	const focusReturn = useOpenerFocusReturn();

	return (
		<Dialog
			open={open}
			onOpenChange={(nextOpen) => {
				if (!nextOpen) {
					onClose();
				}
			}}
		>
			<DialogContent className="max-w-3xl" {...focusReturn}>
				{/* Mounted again on each opening, so every opening starts unconfirmed. */}
				<ApplyFoundationDialogContent onClose={onClose} {...contentProps} />
			</DialogContent>
		</Dialog>
	);
};

type ApplyFoundationDialogContentProps = Omit<
	ApplyFoundationDialogProps,
	"open"
>;

const ApplyFoundationDialogContent: React.FC<
	ApplyFoundationDialogContentProps
> = ({
	foundation,
	organizationName,
	onClose,
	versionId: requestedVersionId,
	planBuild,
	restoredFrom,
	canPlan,
}) => {
	const [allowDestructive, setAllowDestructive] = useState(false);
	// Pinned when the dialog opens, so a version saved while it is open does
	// not replace the one under review.
	const [versionId] = useState(
		() =>
			planBuild?.foundation_version_id ??
			requestedVersionId ??
			foundation.latest_version_id,
	);
	const impactQuery = useQuery({
		...foundationImpact(foundation.id, "apply", versionId),
		enabled: Boolean(versionId),
	});
	const applyMutation = useCreateFoundationBuild(foundation, organizationName);
	const planMutation = useCreateFoundationBuild(foundation, organizationName);

	const impact = impactQuery.data;
	const planBuildId = planBuild?.id ?? impact?.plan_build_id;
	// The foundation refetches while the dialog is open, for example after a
	// conflict, and can block the Apply that was available when it opened.
	const blockedReason =
		getApplyBlockedReason(foundation) ??
		(planBuild && !isPlanApplicable(planBuild, foundation)
			? "The foundation changed after this Plan ran. Run a new Plan and review it."
			: undefined);
	const canAllowDestructive =
		impact !== undefined &&
		!planBuildId &&
		countDependentWorkspaces(impact.templates) > 0;
	const templateNames = new Map(
		(impact?.templates ?? []).map((template) => [
			template.template_id,
			template.template_name,
		]),
	);
	for (const template of foundation.templates) {
		templateNames.set(template.id, template.display_name || template.name);
	}

	return (
		<>
			<DialogHeader>
				<DialogTitle>
					Apply {foundation.display_name || foundation.name}
				</DialogTitle>
				{/* The version name's loading skeleton is a <div>, which a <p> cannot contain. */}
				<DialogDescription asChild>
					<div>
						Applies version{" "}
						<FoundationVersionName
							foundationId={foundation.id}
							versionId={versionId}
						/>{" "}
						to the current infrastructure. Infrastructure changes affect the
						workspaces of every attached template at once, and workspaces pick
						up changed outputs when they next start.
					</div>
				</DialogDescription>
			</DialogHeader>

			<div className="flex flex-col gap-6 text-sm">
				{restoredFrom && (
					<Alert severity="info">
						<AlertTitle>Restored from version {restoredFrom.name}</AlertTitle>
						<AlertDescription>
							Restoring copied that version's files into a new version, which
							applies against the current infrastructure. It does not restore
							old Terraform state, so deleted resources and regenerated values
							do not come back.
						</AlertDescription>
					</Alert>
				)}

				{impactQuery.error !== null && <ErrorAlert error={impactQuery.error} />}
				{impact ? (
					<>
						<CoverageChangeAlerts templates={impact.templates} />
						<ImpactSection title="Dependent workspaces">
							<DependentWorkspacesTable
								action="apply"
								templates={impact.templates}
							/>
						</ImpactSection>
						<ImpactSection title="Changes">
							<PlanChanges
								impact={impact}
								planBuild={planBuild}
								canPlan={canPlan}
								isPlanning={planMutation.isPending}
								onPlan={() =>
									planMutation.createBuild(
										{ action: "plan", version_id: versionId },
										{ onSuccess: onClose },
									)
								}
							/>
							{planMutation.error !== null && (
								<CreateFoundationBuildErrorAlert error={planMutation.error} />
							)}
						</ImpactSection>
						<OutputReferences
							references={impact.references}
							templateNames={templateNames}
						/>
						{canAllowDestructive && (
							<AllowDestructiveField
								checked={allowDestructive}
								onCheckedChange={setAllowDestructive}
							/>
						)}
					</>
				) : (
					impactQuery.error === null && <Loader />
				)}

				{blockedReason && (
					<Alert severity="warning" prominent>
						<AlertTitle>Apply is unavailable</AlertTitle>
						<AlertDescription>{blockedReason}</AlertDescription>
					</Alert>
				)}
				{applyMutation.error !== null && (
					<CreateFoundationBuildErrorAlert error={applyMutation.error} />
				)}
			</div>

			<DialogFooter>
				<DialogActions
					onCancel={onClose}
					onConfirm={() =>
						applyMutation.createBuild(
							{
								action: "apply",
								version_id: versionId,
								plan_build_id: planBuildId,
								allow_destructive:
									canAllowDestructive && allowDestructive ? true : undefined,
							},
							{ onSuccess: onClose },
						)
					}
					confirmText="Apply"
					confirmLoading={applyMutation.isPending}
					confirmDisabled={
						!impact || planMutation.isPending || blockedReason !== undefined
					}
				/>
			</DialogFooter>
		</>
	);
};

type PlanChangesProps = {
	impact: FoundationImpact;
	planBuild: FoundationBuild | undefined;
	canPlan: boolean;
	isPlanning: boolean;
	onPlan: () => void;
};

const PlanChanges: React.FC<PlanChangesProps> = ({
	impact,
	planBuild,
	canPlan,
	isPlanning,
	onPlan,
}) => {
	const summary: FoundationPlanSummary | undefined =
		planBuild?.plan_summary ??
		(impact.plan_build_id
			? {
					resource_changes: impact.resource_changes,
					output_changes: impact.output_changes,
				}
			: undefined);

	if (!summary) {
		return (
			<Alert
				severity="warning"
				actions={
					canPlan && (
						<Button
							variant="outline"
							size="sm"
							disabled={isPlanning}
							onClick={onPlan}
						>
							<Spinner loading={isPlanning} />
							Run Plan first
						</Button>
					)
				}
			>
				<AlertTitle>Changes are unknown</AlertTitle>
				<AlertDescription>
					No Plan of this version ran against the current state, so Coder cannot
					show what this Apply creates, changes, or destroys.
				</AlertDescription>
			</Alert>
		);
	}

	return (
		<>
			<p className="m-0 text-content-secondary">
				{planBuild
					? `From Plan #${planBuild.build_number}.`
					: "From the latest Plan of this version against the current state."}{" "}
				The Apply stops before changing anything if a fresh plan differs from
				it.
			</p>
			<FoundationPlanChanges
				resourceChanges={summary.resource_changes}
				outputChanges={summary.output_changes}
			/>
		</>
	);
};

type AllowDestructiveFieldProps = {
	checked: boolean;
	onCheckedChange: (checked: boolean) => void;
};

const AllowDestructiveField: React.FC<AllowDestructiveFieldProps> = ({
	checked,
	onCheckedChange,
}) => {
	const id = useId();
	const descriptionId = `${id}-description`;

	return (
		<div className="flex items-start gap-2">
			<Checkbox
				id={id}
				checked={checked}
				onCheckedChange={(nextChecked) => onCheckedChange(nextChecked === true)}
				aria-describedby={descriptionId}
			/>
			<div className="flex flex-col gap-1 pt-1">
				<Label htmlFor={id}>Allow deletes and replacements</Label>
				<span id={descriptionId} className="text-content-secondary">
					Without a reviewed Plan, the Apply refuses to delete or replace
					resources while workspaces depend on this foundation.
				</span>
			</div>
		</div>
	);
};
