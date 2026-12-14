import { useMutation, useQuery, useQueryClient } from "react-query";
import { useNavigate, useOutletContext, useParams } from "react-router";
import { encodePathSegment } from "#/api/api";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	groupAIBudget,
	patchGroup,
	saveGroupAIBudget,
} from "#/api/queries/groups";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { dollarsToMicros, microsToDollars } from "#/utils/currency";
import type { GroupPageOutletContext } from "./GroupPage";
import GroupSettingsPageView from "./GroupSettingsPageView";

const budgetFromInput = (dollars: string): number | null =>
	dollars.trim() === "" ? null : dollarsToMicros(dollars);

const GroupSettingsPage: React.FC = () => {
	const { organization = "default", groupName } = useParams() as {
		organization?: string;
		groupName: string;
	};
	const { group: groupData, permissions } =
		useOutletContext<GroupPageOutletContext>();
	const queryClient = useQueryClient();
	const patchGroupMutation = useMutation(patchGroup(queryClient, organization));
	const navigate = useNavigate();

	const aibridgeVisible = Boolean(useFeatureVisibility().aibridge);
	const canUpdateGroup = permissions.canUpdateGroup;
	const budgetQuery = useQuery({
		...groupAIBudget(groupData.id),
		enabled: aibridgeVisible && canUpdateGroup,
	});
	const saveBudgetMutation = useMutation(
		saveGroupAIBudget(queryClient, groupData.id),
	);

	if (!canUpdateGroup) {
		return <RequirePermission isFeatureVisible={false} />;
	}

	if (aibridgeVisible && budgetQuery.isLoading) {
		return (
			<div className="flex items-center justify-center p-10">
				<Spinner loading className="size-6" />
			</div>
		);
	}
	if (aibridgeVisible && budgetQuery.error) {
		return <ErrorAlert error={budgetQuery.error} />;
	}

	const currentBudgetMicros = budgetQuery.data?.spend_limit_micros ?? null;
	const initialBudgetDollars =
		currentBudgetMicros !== null ? microsToDollars(currentBudgetMicros) : null;
	const isUpdating =
		patchGroupMutation.isPending || saveBudgetMutation.isPending;

	return (
		<GroupSettingsPageView
			onSubmit={async (data) => {
				const { monthly_budget_per_member, ...groupFields } = data;
				try {
					await patchGroupMutation.mutateAsync({
						groupId: groupData.id,
						...groupFields,
						add_users: [],
						remove_users: [],
					});
				} catch (error) {
					toast.error(
						getErrorMessage(error, `Failed to update group "${groupName}".`),
						{ description: getErrorDetail(error) },
					);
					return;
				}

				const next = budgetFromInput(monthly_budget_per_member);
				if (aibridgeVisible && next !== currentBudgetMicros) {
					try {
						await saveBudgetMutation.mutateAsync(next);
					} catch (error) {
						toast.error(
							getErrorMessage(error, "Failed to update the AI budget."),
							{ description: getErrorDetail(error) },
						);
						return;
					}
				}

				navigate(
					`/organizations/${encodePathSegment(organization)}/groups/${encodePathSegment(data.name)}`,
				);
			}}
			group={groupData}
			showAISettings={aibridgeVisible}
			initialBudgetDollars={initialBudgetDollars}
			formErrors={undefined}
			isUpdating={isUpdating}
		/>
	);
};

export default GroupSettingsPage;
