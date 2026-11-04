import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { useNavigate } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import { checkAuthorization } from "#/api/queries/authCheck";
import { uploadFile } from "#/api/queries/files";
import { createFoundation } from "#/api/queries/foundations";
import { permittedOrganizations } from "#/api/queries/organizations";
import type { Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { FullPageHorizontalForm } from "#/components/FullPageForm/FullPageHorizontalForm";
import { Loader } from "#/components/Loader/Loader";
import { toast } from "#/components/Toaster/toast";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { linkToFoundation } from "#/modules/navigation";
import { foundationApplyPermissionChecks } from "#/modules/permissions/foundations";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { pageTitle } from "#/utils/page";
import { CreateFoundationForm } from "./CreateFoundationForm";

const CreateFoundationPage: React.FC = () => {
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const { permissions } = useAuthenticated();
	const { showOrganizations } = useDashboard();
	const [chosenOrganization, setChosenOrganization] =
		useState<Organization | null>(null);

	const organizationsQuery = useQuery({
		...permittedOrganizations({
			object: { resource_type: "foundation" },
			action: "create",
		}),
		enabled: permissions.createAnyFoundation,
	});
	const organizations = organizationsQuery.data ?? [];
	const organization =
		chosenOrganization ??
		(organizations.length === 1 ? organizations[0] : null);

	const applyPermissionQuery = useQuery({
		...checkAuthorization({
			checks: foundationApplyPermissionChecks(organization?.id ?? ""),
		}),
		enabled: Boolean(organization),
	});
	const uploadMutation = useMutation(uploadFile());
	const createMutation = useMutation(
		createFoundation(queryClient, organization?.name ?? ""),
	);

	return (
		<RequirePermission isFeatureVisible={permissions.createAnyFoundation}>
			<title>{pageTitle("Create Foundation")}</title>
			<FullPageHorizontalForm
				title="Create Foundation"
				detail="A foundation deploys shared infrastructure with Terraform. Templates attach to it and read its outputs."
			>
				{organizationsQuery.error ? (
					<ErrorAlert error={organizationsQuery.error} />
				) : !organizationsQuery.data ? (
					<Loader />
				) : (
					<CreateFoundationForm
						showOrganizationPicker={showOrganizations}
						organizations={organizations}
						organization={organization}
						onOrganizationChange={setChosenOrganization}
						canApply={applyPermissionQuery.data?.applyFoundation}
						upload={{
							file: uploadMutation.variables,
							isUploading: uploadMutation.isPending,
							onUpload: (file) => {
								uploadMutation.mutate(file, {
									onError: (error) => {
										toast.error(
											getErrorMessage(error, "Failed to upload file."),
											{ description: getErrorDetail(error) },
										);
										uploadMutation.reset();
									},
								});
							},
							onRemove: uploadMutation.reset,
						}}
						isSubmitting={createMutation.isPending}
						error={createMutation.error ?? applyPermissionQuery.error}
						onCancel={() => navigate("/foundations")}
						onSubmit={(request, selectedOrganization) => {
							createMutation.mutate(
								{ ...request, file_id: uploadMutation.data?.hash },
								{
									onSuccess: (foundation) => {
										navigate(
											linkToFoundation(
												selectedOrganization.name,
												foundation.name,
											),
										);
									},
								},
							);
						}}
					/>
				)}
			</FullPageHorizontalForm>
		</RequirePermission>
	);
};

export default CreateFoundationPage;
