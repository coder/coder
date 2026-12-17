import {
	BracesIcon,
	LayersIcon,
	ShieldCheckIcon,
	UsersIcon,
} from "lucide-react";
import type { FoundationBuild } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import {
	DeleteConfirmationField,
	useDeleteConfirmation,
} from "#/components/Dialog/DeleteDialog/DeleteConfirmationField";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { foundationVersionLabel } from "#/modules/foundations/foundationVersions";
import { changedOutputs, planCounts } from "./planSummary";

type FoundationApplyDialogProps = {
	/** The Plan as last read; confirm is disabled when it can no longer apply. */
	plan: FoundationBuild;
	foundationName: string;
	isOpen: boolean;
	isPending: boolean;
	error: unknown;
	onClose: () => void;
	onConfirm: () => void;
	onCloseAutoFocus: (event: Event) => void;
};

/** Confirms an Apply of a Plan, or a Destroy for a destroy Plan. */
export const FoundationApplyDialog: React.FC<FoundationApplyDialogProps> = ({
	plan,
	foundationName,
	isOpen,
	isPending,
	error,
	onClose,
	onConfirm,
	onCloseAutoFocus,
}) => {
	const isDestroy = plan.plan_mode === "destroy";
	const confirmation = useDeleteConfirmation(foundationName, isOpen);
	const canApply = Boolean(plan.plan_review?.can_apply);
	const kind = isDestroy ? "destroy" : "apply";

	return (
		<ConfirmDialog
			type={isDestroy ? "delete" : "info"}
			hideCancel={false}
			open={isOpen}
			title={
				isDestroy
					? `Destroy ${foundationName}?`
					: `Apply ${foundationBuildName(plan)}?`
			}
			confirmText={isDestroy ? "Destroy" : "Apply"}
			confirmLoading={isPending}
			disabled={!canApply || (isDestroy && !confirmation.confirmed)}
			onClose={onClose}
			onConfirm={onConfirm}
			onCloseAutoFocus={onCloseAutoFocus}
			description={
				<div className="flex flex-col gap-4">
					{!isDestroy && (
						<p>
							This applies version{" "}
							<span className="font-mono text-content-primary">
								{foundationVersionLabel({ name: plan.foundation_version_name })}
							</span>{" "}
							to{" "}
							<span className="font-mono text-content-primary">
								{foundationName}
							</span>
							.
						</p>
					)}
					<ul className="m-0 list-none divide-y divide-solid divide-border rounded-lg border border-solid border-border p-0">
						<ResourcesItem plan={plan} />
						<WorkspacesItem plan={plan} kind={kind} />
						<OutputsItem plan={plan} />
						<Item icon={<ShieldCheckIcon aria-hidden="true" />}>
							The {kind} runs this plan as it was reviewed. If the state changed
							since the plan ran, the {kind} fails before it changes anything.
						</Item>
					</ul>
					{isDestroy && (
						<>
							<p>
								Workspace starts get no outputs from the moment the destroy is
								created.
							</p>
							<p>
								Type{" "}
								<strong className="text-content-primary">
									{foundationName}
								</strong>{" "}
								below to confirm.
							</p>
							<form
								onSubmit={(event) => {
									event.preventDefault();
									if (canApply && confirmation.confirmed && !isPending) {
										onConfirm();
									}
								}}
							>
								<DeleteConfirmationField
									confirmation={confirmation}
									label="Foundation name"
									entity="foundation"
								/>
							</form>
						</>
					)}
					{Boolean(error) && <ErrorAlert error={error} />}
				</div>
			}
		/>
	);
};

type ItemProps = {
	icon: React.ReactNode;
	children: React.ReactNode;
};

const Item: React.FC<ItemProps> = ({ icon, children }) => {
	return (
		<li className="flex gap-3 px-4 py-3 [&>svg]:mt-0.5 [&>svg]:size-icon-sm [&>svg]:shrink-0">
			{icon}
			<span>{children}</span>
		</li>
	);
};

type PlanItemProps = {
	plan: FoundationBuild;
};

const ResourcesItem: React.FC<PlanItemProps> = ({ plan }) => {
	const counts = planCounts(plan.plan_summary?.resource_changes ?? []);
	const changeText =
		counts.resources === 1
			? "1 resource changes."
			: `${counts.resources} resources change.`;
	const parts = [
		counts.add > 0 && `${counts.add} ${counts.add === 1 ? "is" : "are"} added`,
		counts.destroy > 0 &&
			`${counts.destroy} ${counts.destroy === 1 ? "is" : "are"} destroyed`,
	].filter(Boolean);

	return (
		<Item icon={<LayersIcon aria-hidden="true" />}>
			<strong>{changeText}</strong>{" "}
			{parts.length > 0
				? `${parts.join(" and ")}.`
				: "Nothing is added or destroyed."}
		</Item>
	);
};

type WorkspacesItemProps = PlanItemProps & {
	kind: "apply" | "destroy";
};

const WorkspacesItem: React.FC<WorkspacesItemProps> = ({ plan, kind }) => {
	const templates = plan.plan_review?.templates ?? [];
	let running = 0;
	let stopped = 0;
	let templatesWithRunning = 0;
	for (const template of templates) {
		running += template.running_workspaces;
		stopped += template.stopped_workspaces;
		if (template.running_workspaces > 0) {
			templatesWithRunning++;
		}
	}
	const stoppedVerb = stopped === 1 ? "is" : "are";

	return (
		<Item icon={<UsersIcon aria-hidden="true" />}>
			{running > 0 ? (
				<>
					<strong>
						{running} running {running === 1 ? "workspace" : "workspaces"}
					</strong>{" "}
					in {templatesWithRunning}{" "}
					{templatesWithRunning === 1 ? "template" : "templates"} may see the
					change as soon as the {kind} finishes.
					{stopped > 0 && ` ${stopped} more ${stoppedVerb} stopped.`}
				</>
			) : (
				<>
					<strong>No workspace is running.</strong>
					{stopped > 0 && ` ${stopped} ${stoppedVerb} stopped.`}
				</>
			)}
		</Item>
	);
};

const OutputsItem: React.FC<PlanItemProps> = ({ plan }) => {
	const count = changedOutputs(plan.plan_summary?.output_changes ?? []).length;
	if (count === 0) {
		return null;
	}
	return (
		<Item icon={<BracesIcon aria-hidden="true" />}>
			<strong>
				{count} {count === 1 ? "output changes" : "outputs change"}.
			</strong>{" "}
			Workspaces get them on their next start.
		</Item>
	);
};
