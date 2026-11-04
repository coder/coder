import { useQuery } from "react-query";
import { Link as RouterLink } from "react-router";
import { foundationImpact } from "#/api/queries/foundations";
import type { Foundation } from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import {
	DeleteConfirmationField,
	useDeleteConfirmation,
} from "#/components/Dialog/DeleteDialog/DeleteConfirmationField";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogFooter,
	DialogHeader,
	DialogTitle,
} from "#/components/Dialog/Dialog";
import { Link } from "#/components/Link/Link";
import { Loader } from "#/components/Loader/Loader";
import { Spinner } from "#/components/Spinner/Spinner";
import { linkToFoundation } from "#/modules/navigation";
import { pluralize } from "#/utils/text";
import { getDestroyBlockedReason } from "./builds";
import { CreateFoundationBuildErrorAlert } from "./CreateFoundationBuildErrorAlert";
import {
	countDependentWorkspaces,
	DependentWorkspacesTable,
	ImpactSection,
} from "./FoundationImpactDetails";
import { useCreateFoundationBuild } from "./useCreateFoundationBuild";
import { useOpenerFocusReturn } from "./useOpenerFocusReturn";

type DestroyFoundationDialogProps = {
	foundation: Foundation;
	organizationName: string;
	open: boolean;
	onClose: () => void;
};

/**
 * Confirms a Destroy by the foundation's name after showing the workspaces
 * that depend on it, or explains that destroy protection blocks it. Opens the
 * new build once it is created.
 */
export const DestroyFoundationDialog: React.FC<
	DestroyFoundationDialogProps
> = ({ open, onClose, ...contentProps }) => {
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
			<DialogContent
				variant="destructive"
				className="max-w-3xl"
				{...focusReturn}
			>
				{/* Mounted again on each opening, so every opening starts unconfirmed. */}
				<DestroyFoundationDialogContent
					open={open}
					onClose={onClose}
					{...contentProps}
				/>
			</DialogContent>
		</Dialog>
	);
};

const DestroyFoundationDialogContent: React.FC<
	DestroyFoundationDialogProps
> = ({ foundation, organizationName, open, onClose }) => {
	const impactQuery = useQuery(foundationImpact(foundation.id, "destroy"));
	const destroyMutation = useCreateFoundationBuild(
		foundation,
		organizationName,
	);
	const confirmation = useDeleteConfirmation(foundation.name, open);
	const impact = impactQuery.data;
	// The foundation refetches while the dialog is open, for example after a
	// conflict, and can block the Destroy that was available when it opened.
	const blockedReason = getDestroyBlockedReason(foundation);
	const canConfirm =
		impact !== undefined &&
		!impact.destroy_blocked &&
		blockedReason === undefined &&
		confirmation.confirmed &&
		!destroyMutation.isPending;

	const onSubmit = (event: React.FormEvent<HTMLFormElement>) => {
		event.preventDefault();
		if (canConfirm) {
			destroyMutation.createBuild(
				{ action: "destroy" },
				{ onSuccess: onClose },
			);
		}
	};

	return (
		<>
			<DialogHeader>
				<DialogTitle>
					Destroy {foundation.display_name || foundation.name}
				</DialogTitle>
				<DialogDescription>
					Destroy deletes every resource in this foundation's Terraform state,
					using the version that produced it, and clears its outputs. While it
					runs, workspace starts that need this foundation and new template
					attachments are rejected.
				</DialogDescription>
			</DialogHeader>

			<form className="flex flex-col gap-6 text-sm" onSubmit={onSubmit}>
				{impactQuery.error !== null && <ErrorAlert error={impactQuery.error} />}
				{impact ? (
					<>
						{impact.destroy_blocked && (
							<Alert severity="error" prominent>
								<AlertTitle>Destroy protection is on</AlertTitle>
								<AlertDescription>
									{pluralize(
										countDependentWorkspaces(impact.templates),
										"dependent workspace blocks",
										"dependent workspaces block",
									)}{" "}
									this Destroy. Delete them, or detach their templates and
									restart the workspaces, or turn off destroy protection in{" "}
									<Link asChild showExternalIcon={false} className="pl-0">
										{/* Following the link may not unmount the dialog, so it
										    closes the dialog too. */}
										<RouterLink
											to={`${linkToFoundation(organizationName, foundation.name)}/settings`}
											onClick={onClose}
										>
											Settings
										</RouterLink>
									</Link>
									.
								</AlertDescription>
							</Alert>
						)}
						<ImpactSection title="Dependent workspaces">
							<DependentWorkspacesTable
								action="destroy"
								templates={impact.templates}
							/>
						</ImpactSection>
						<DeleteConfirmationField
							confirmation={confirmation}
							label="Name of the foundation to destroy"
							entity="foundation"
						/>
					</>
				) : (
					impactQuery.error === null && <Loader />
				)}

				{blockedReason && (
					<Alert severity="warning" prominent>
						<AlertTitle>Destroy is unavailable</AlertTitle>
						<AlertDescription>{blockedReason}</AlertDescription>
					</Alert>
				)}
				{destroyMutation.error !== null && (
					<CreateFoundationBuildErrorAlert error={destroyMutation.error} />
				)}

				<DialogFooter>
					<Button
						variant="outline"
						disabled={destroyMutation.isPending}
						onClick={onClose}
					>
						Cancel
					</Button>
					<Button type="submit" variant="destructive" disabled={!canConfirm}>
						<Spinner loading={destroyMutation.isPending} />
						Destroy
					</Button>
				</DialogFooter>
			</form>
		</>
	);
};
