import { useMutation, useQueryClient } from "react-query";
import { useNavigate } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import { createFoundationPlan } from "#/api/queries/foundations";
import type {
	CreateFoundationPlanRequest,
	FoundationPlanMode,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { linkToFoundationBuild } from "#/modules/navigation";

/**
 * Starts a Plan of a foundation and goes to its page; a refusal shows as a
 * toast. A destroy Plan names no version; a normal Plan names its version, or
 * none for the latest.
 */
export const useStartFoundationPlan = (
	organization: string,
	foundation: string,
) => {
	const queryClient = useQueryClient();
	const navigate = useNavigate();
	const mutation = useMutation(
		createFoundationPlan(queryClient, organization, foundation),
	);

	const startPlan = (planMode: FoundationPlanMode, versionId?: string) => {
		const request: CreateFoundationPlanRequest =
			planMode === "destroy"
				? { plan_mode: "destroy" }
				: { plan_mode: "normal", version_id: versionId };
		mutation.mutate(request, {
			onSuccess: (build) => {
				navigate(
					linkToFoundationBuild(organization, foundation, build.build_number),
				);
			},
			onError: (error) => {
				toast.error(getErrorMessage(error, "Unable to start a plan."), {
					description: getErrorDetail(error),
				});
			},
		});
	};

	return { startPlan, isPlanning: mutation.isPending };
};
