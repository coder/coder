import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { useParams } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import { checkAuthorization } from "#/api/queries/authCheck";
import {
	foundation,
	foundations,
	updateTemplateFoundation,
} from "#/api/queries/foundations";
import { toast } from "#/components/Toaster/toast";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	type FoundationPermissions,
	foundationPermissionChecks,
	isFoundationsExperimentOn,
} from "#/modules/permissions/foundations";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import NotFoundPage from "#/pages/NotFoundPage/NotFoundPage";
import { pageTitle } from "#/utils/page";
import { useTemplateSettings } from "../TemplateSettingsLayout";
import { droppedOutputs } from "./droppedOutputs";
import {
	type FoundationChange,
	TemplateFoundationPageView,
} from "./TemplateFoundationPageView";

const TemplateFoundationPage: React.FC = () => {
	const queryClient = useQueryClient();
	const { organization: templateOrganization = "default" } = useParams();
	const { template, permissions } = useTemplateSettings();
	const { experiments } = useDashboard();
	const isFoundationsEnabled = isFoundationsExperimentOn(experiments);
	const canRead = isFoundationsEnabled && permissions.canUpdateTemplate;
	const [selectedId, setSelectedId] = useState<string>();
	const [pendingChange, setPendingChange] = useState<FoundationChange>();
	const organization = template.organization_name;
	const currentId = template.foundation_id;
	const chosenId = selectedId ?? currentId;

	const foundationPermissionsQuery = useQuery({
		...checkAuthorization<FoundationPermissions>({
			checks: foundationPermissionChecks(template.organization_id),
		}),
		enabled: canRead,
	});
	const foundationsQuery = useQuery({
		...foundations(organization),
		enabled: canRead,
	});
	const currentQuery = useQuery({
		...foundation(queryClient, organization, currentId ?? ""),
		enabled: canRead && currentId !== undefined,
	});
	const chosenQuery = useQuery({
		...foundation(queryClient, organization, chosenId ?? ""),
		enabled: canRead && chosenId !== undefined,
	});
	const changeMutation = useMutation(updateTemplateFoundation(queryClient));

	if (!isFoundationsEnabled) {
		return <NotFoundPage />;
	}

	const changeFoundation = ({
		foundationId,
		force,
	}: {
		foundationId: string | undefined;
		force?: boolean;
	}) => {
		changeMutation.mutate(
			{ templateOrganization, template, foundationId, force },
			{
				onSuccess: () => {
					setSelectedId(undefined);
					setPendingChange(undefined);
					toast.success(
						foundationId === undefined
							? "The template was detached from its foundation."
							: "The template's foundation was saved.",
					);
				},
				onError: (error) => {
					setPendingChange(undefined);
					toast.error(
						getErrorMessage(
							error,
							"Failed to change the template's foundation.",
						),
						{ description: getErrorDetail(error) },
					);
				},
			},
		);
	};

	const requestChange = (foundationId: string | undefined) => {
		const from = currentQuery.data;
		const to = foundationId === undefined ? undefined : chosenQuery.data;
		// Without both reads the request goes without force, and the API
		// refuses a change that drops outputs.
		if (from && (foundationId === undefined || to)) {
			const dropped = droppedOutputs(from.outputs ?? [], to?.outputs ?? []);
			if (dropped.length > 0) {
				setPendingChange({ from, to, droppedOutputs: dropped });
				return;
			}
		}
		changeFoundation({ foundationId });
	};

	const changingFoundationId = changeMutation.variables?.foundationId;

	return (
		<RequirePermission isFeatureVisible={permissions.canUpdateTemplate}>
			<title>{pageTitle(template.name, "Foundation")}</title>

			<TemplateFoundationPageView
				currentFoundationId={currentId}
				currentFoundation={currentQuery.data}
				currentFoundationError={currentQuery.error}
				isLoadingCurrentFoundation={currentQuery.isLoading}
				chosenFoundationId={chosenId}
				chosenFoundation={chosenQuery.data}
				chosenFoundationError={chosenQuery.error}
				isLoadingChosenFoundation={chosenQuery.isLoading}
				foundations={foundationsQuery.data}
				foundationPermissions={foundationPermissionsQuery.data}
				error={foundationsQuery.error ?? foundationPermissionsQuery.error}
				isSaving={
					changeMutation.isPending && changingFoundationId !== undefined
				}
				isDetaching={
					changeMutation.isPending && changingFoundationId === undefined
				}
				pendingChange={pendingChange}
				onChooseFoundation={setSelectedId}
				onSave={() => requestChange(chosenId)}
				onDetach={() => requestChange(undefined)}
				onConfirmChange={(change) =>
					changeFoundation({ foundationId: change.to?.id, force: true })
				}
				onCancelChange={() => setPendingChange(undefined)}
			/>
		</RequirePermission>
	);
};

export default TemplateFoundationPage;
