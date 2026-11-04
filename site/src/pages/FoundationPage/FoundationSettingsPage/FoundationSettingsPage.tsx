import { useMutation, useQuery, useQueryClient } from "react-query";
import { useNavigate } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	deleteFoundation,
	foundationBuild,
	foundation as foundationQuery,
	foundations,
	updateFoundation,
} from "#/api/queries/foundations";
import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { linkToFoundation } from "#/modules/navigation";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { pageTitle } from "#/utils/page";
import { useFoundationLayoutContext } from "../FoundationLayout";
import { FoundationSettingsPageView } from "./FoundationSettingsPageView";

const FoundationSettingsPage: React.FC = () => {
	const { foundation, organizationName, permissions } =
		useFoundationLayoutContext();
	const navigate = useNavigate();
	const queryClient = useQueryClient();

	const updateOptions = updateFoundation(queryClient, foundation.id);
	const updateMutation = useMutation({
		...updateOptions,
		onSuccess: (updated, request, context) => {
			toast.success(`Foundation "${updated.name}" updated.`);
			if (updated.name !== foundation.name) {
				// The layout resolves the URL through the cached list, so it
				// needs the new name before the URL changes.
				queryClient.setQueryData(
					foundations(organizationName).queryKey,
					(list) =>
						list?.map((item) => (item.id === updated.id ? updated : item)),
				);
				queryClient.setQueryData(foundationQuery(updated.id).queryKey, updated);
				navigate(
					`${linkToFoundation(organizationName, updated.name)}/settings`,
					{ replace: true },
				);
			}
			return updateOptions.onSuccess?.(updated, request, context);
		},
	});
	const deleteOptions = deleteFoundation(queryClient);
	const deleteMutation = useMutation({
		...deleteOptions,
		onSuccess: (
			destroyBuild: FoundationBuild | undefined,
			deleted: Foundation,
			context: unknown,
		) => {
			if (destroyBuild) {
				toast.success(`A Destroy of "${deleted.name}" was queued.`, {
					description: "The foundation is deleted once the Destroy succeeds.",
				});
				// Seed the build the refetched foundation names as active, so the
				// deletion alert shows without waiting for the build to load.
				queryClient.setQueryData(
					foundationBuild(deleted.id, destroyBuild.id).queryKey,
					destroyBuild,
				);
			} else {
				toast.success(`Foundation "${deleted.name}" deleted.`);
				// Leave before the cache drops the foundation, which would
				// otherwise replace this page with the not found page.
				navigate("/foundations");
			}
			return deleteOptions.onSuccess?.(destroyBuild, deleted, context);
		},
		onError: (error) => {
			toast.error(getErrorMessage(error, "Failed to delete the foundation."), {
				description: getErrorDetail(error),
			});
		},
	});
	const activeBuildQuery = useQuery({
		...foundationBuild(foundation.id, foundation.active_build_id ?? ""),
		enabled: Boolean(foundation.active_build_id),
	});
	const deletionBuild = activeBuildQuery.data?.delete_on_success
		? activeBuildQuery.data
		: undefined;

	if (!permissions.updateFoundation && !permissions.deleteFoundation) {
		return <RequirePermission isFeatureVisible={false} />;
	}

	return (
		<>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Settings")}
			</title>
			<FoundationSettingsPageView
				foundation={foundation}
				canUpdate={permissions.updateFoundation}
				canApply={permissions.applyFoundation}
				canDelete={permissions.deleteFoundation}
				isUpdating={updateMutation.isPending}
				updateError={updateMutation.error}
				onUpdate={updateMutation.mutate}
				deletionBuild={deletionBuild}
				isDeleting={deleteMutation.isPending}
				onDelete={(options) => deleteMutation.mutate(foundation, options)}
			/>
		</>
	);
};

export default FoundationSettingsPage;
