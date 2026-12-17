import { useMutation, useQuery, useQueryClient } from "react-query";
import { useNavigate } from "react-router";
import { createFoundation } from "#/api/queries/foundations";
import { permittedOrganizations } from "#/api/queries/organizations";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { FullPageHorizontalForm } from "#/components/FullPageForm/FullPageHorizontalForm";
import { Loader } from "#/components/Loader/Loader";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { linkToFoundation } from "#/modules/navigation";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { pageTitle } from "#/utils/page";
import { CreateFoundationForm } from "./CreateFoundationForm";

/** The page that creates a foundation. */
const CreateFoundationPage: React.FC = () => {
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const { permissions } = useAuthenticated();
	const { organizations, showOrganizations } = useDashboard();
	const permittedOrganizationsQuery = useQuery({
		...permittedOrganizations(
			{ object: { resource_type: "foundation" }, action: "create" },
			organizations,
		),
		enabled: showOrganizations,
	});
	const createFoundationMutation = useMutation(createFoundation(queryClient));
	const organizationOptions = showOrganizations
		? permittedOrganizationsQuery.data
		: organizations;

	let content: React.ReactNode = <Loader />;
	if (organizationOptions) {
		content = (
			<CreateFoundationForm
				organizations={organizationOptions}
				showOrganizations={showOrganizations}
				error={createFoundationMutation.error}
				isSubmitting={createFoundationMutation.isPending}
				onSubmit={(organization, request) => {
					createFoundationMutation.mutate(
						{ organization, request },
						{
							onSuccess: (foundation) => {
								navigate(linkToFoundation(organization, foundation.name));
							},
						},
					);
				}}
				onCancel={() => navigate(-1)}
			/>
		);
	} else if (permittedOrganizationsQuery.error) {
		content = <ErrorAlert error={permittedOrganizationsQuery.error} />;
	}

	return (
		<RequirePermission isFeatureVisible={permissions.createAnyFoundation}>
			<title>{pageTitle("Create foundation")}</title>
			<FullPageHorizontalForm title="Create foundation">
				{content}
			</FullPageHorizontalForm>
		</RequirePermission>
	);
};

export default CreateFoundationPage;
