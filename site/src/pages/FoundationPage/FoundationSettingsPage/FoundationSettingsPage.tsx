import { useMutation, useQueryClient } from "react-query";
import { useNavigate } from "react-router";
import {
	deleteFoundation,
	foundationKey,
	updateFoundation,
} from "#/api/queries/foundations";
import { toast } from "#/components/Toaster/toast";
import { linkToFoundation } from "#/modules/navigation";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { useFoundationLayoutContext } from "#/pages/FoundationPage/FoundationLayout";
import { pageTitle } from "#/utils/page";
import { DeleteFoundationSection } from "./DeleteFoundationSection";
import { FoundationSettingsForm } from "./FoundationSettingsForm";

/** The Settings tab: the foundation's settings and its delete. */
const FoundationSettingsPage: React.FC = () => {
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const { foundation, organizationName, foundationName, permissions } =
		useFoundationLayoutContext();
	const updateFoundationMutation = useMutation(updateFoundation(queryClient));
	const deleteFoundationMutation = useMutation(deleteFoundation(queryClient));

	return (
		<RequirePermission
			isFeatureVisible={
				permissions.canUpdateFoundation || permissions.canDeleteFoundation
			}
		>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Settings")}
			</title>

			<div className="flex flex-col gap-20">
				{permissions.canUpdateFoundation && (
					<FoundationSettingsForm
						foundation={foundation}
						canChangeDestroyProtection={permissions.canApplyFoundation}
						error={updateFoundationMutation.error}
						onSubmit={async (request) => {
							const updated = await updateFoundationMutation.mutateAsync({
								organization: organizationName,
								foundation: foundationName,
								request,
							});
							toast.success("Foundation settings saved.");
							if (request.name !== undefined) {
								await navigate(
									`${linkToFoundation(organizationName, updated.name)}/settings`,
								);
								queryClient.removeQueries({
									queryKey: foundationKey(organizationName, foundationName),
								});
							}
							return updated;
						}}
					/>
				)}

				{permissions.canDeleteFoundation && (
					<DeleteFoundationSection
						foundation={foundation}
						canApply={permissions.canApplyFoundation}
						canAttach={permissions.canAttachFoundation}
						isDeleting={deleteFoundationMutation.isPending}
						error={deleteFoundationMutation.error}
						onDelete={(options) => {
							deleteFoundationMutation.mutate(
								{
									organization: organizationName,
									foundation: foundationName,
									options,
								},
								{
									onSuccess: async () => {
										await navigate("/foundations");
										queryClient.removeQueries({
											queryKey: foundationKey(organizationName, foundationName),
										});
									},
								},
							);
						}}
						onCancelDelete={deleteFoundationMutation.reset}
					/>
				)}
			</div>
		</RequirePermission>
	);
};

export default FoundationSettingsPage;
