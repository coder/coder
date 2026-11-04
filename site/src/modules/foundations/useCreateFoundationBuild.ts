import { type MutateOptions, useMutation, useQueryClient } from "react-query";
import { useNavigate } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import { createFoundationBuild } from "#/api/queries/foundations";
import type {
	CreateFoundationBuildRequest,
	Foundation,
	FoundationBuild,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { linkToFoundationBuild } from "#/modules/navigation";

/**
 * Creates a Plan, Apply, or Destroy of the foundation and opens the new
 * build's page, unless the caller unmounted before the server answered.
 */
export const useCreateFoundationBuild = (
	foundation: Foundation,
	organizationName: string,
) => {
	const queryClient = useQueryClient();
	const navigate = useNavigate();
	const mutation = useMutation(
		createFoundationBuild(queryClient, foundation.id),
	);

	const createBuild = (
		request: CreateFoundationBuildRequest,
		callbacks: Pick<
			MutateOptions<FoundationBuild, unknown, CreateFoundationBuildRequest>,
			"onSuccess" | "onError"
		>,
	) =>
		mutation.mutate(request, {
			onSuccess: (build, variables, context) => {
				callbacks.onSuccess?.(build, variables, context);
				navigate(
					linkToFoundationBuild(
						organizationName,
						foundation.name,
						build.build_number,
					),
				);
			},
			onError: callbacks.onError,
		});

	return {
		createBuild,
		isPending: mutation.isPending,
		error: mutation.error,
	};
};

/** Reports a Plan that failed to start, for callers without an inline error. */
export const toastPlanError = (error: unknown) => {
	toast.error(getErrorMessage(error, "Failed to start a Plan."), {
		description: getErrorDetail(error),
	});
};
