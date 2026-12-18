import { useEffect, useRef, useState } from "react";
import { useQueries, useQuery } from "react-query";
import { Navigate, useSearchParams } from "react-router";
import {
	chatAutomationPermissions,
	chatAutomations,
} from "#/api/queries/chatAutomations";
import type { ChatAutomation, Organization } from "#/api/typesGenerated";
import { useFilter, useFilterParamsKey } from "#/components/Filter/Filter";
import { extractFreeText } from "#/components/Filter/FilterCombobox/filterQuery";
import { parseFilterTokens } from "#/components/Filter/filterQuery";
import { listedOrganizations } from "#/components/Filter/organizationOptions";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { useTime } from "#/hooks/useTime";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { mobileViewportMediaQuery } from "#/utils/mobile";
import { pageTitle } from "#/utils/page";
import { AgentPageHeader } from "../components/AgentPageHeader";
import { DeleteAutomationDialog } from "../components/DeleteAutomationDialog";
import { useDialogFocusReturn } from "../components/useDialogFocusReturn";
import { AgentAutomationsPageView } from "./AgentAutomationsPageView";

const FIFTEEN_MINUTES = 15 * 60_000;

const agentsBackSearch = (searchParams: URLSearchParams) => {
	const params = new URLSearchParams(searchParams);
	params.delete(useFilterParamsKey);
	return params.toString();
};

const automationListFilters = (
	query: string,
	organizations: readonly Organization[],
) => {
	const tokens = parseFilterTokens(query).map(({ key, value }) => ({
		key: key.toLowerCase(),
		value,
	}));
	const names = tokens
		.filter(({ key }) => key === "organization")
		.map(({ value }) => value.toLowerCase());
	const owner = tokens.findLast(({ key }) => key === "owner")?.value;
	const status = tokens
		.findLast(({ key }) => key === "status")
		?.value.toLowerCase();
	if (status && status !== "enabled" && status !== "disabled") {
		return { selectedOrganizations: [], params: {} };
	}
	return {
		selectedOrganizations: listedOrganizations(names, organizations),
		params: {
			owner,
			enabled: status === undefined ? undefined : status === "enabled",
			q:
				extractFreeText(query, ["owner", "organization", "status"]) ||
				undefined,
		},
	};
};

const AgentAutomationsPage: React.FC = () => {
	const { experiments } = useDashboard();
	if (!experiments.includes("chat-automations")) {
		return <Navigate to="/agents" replace />;
	}
	return <AgentAutomationsPageContent />;
};

const AgentAutomationsPageContent: React.FC = () => {
	const { organizations } = useDashboard();
	const isMobile = useMediaQuery(mobileViewportMediaQuery);
	const now = useTime(
		() => Math.floor(Date.now() / FIFTEEN_MINUTES) * FIFTEEN_MINUTES,
		{ interval: 60_000 },
	);
	const [searchParams, setSearchParams] = useSearchParams();
	const filter = useFilter({
		searchParams,
		onSearchParamsChange: (params) =>
			setSearchParams(params, { replace: true }),
	});
	const { selectedOrganizations, params } = automationListFilters(
		filter.query,
		organizations,
	);
	const automationQueries = useQueries({
		queries: selectedOrganizations.map((organization) =>
			chatAutomations(organization.id, params),
		),
	});
	const automations = automationQueries.flatMap((query) => query.data ?? []);
	const permissionsQuery = useQuery({
		...chatAutomationPermissions(automations),
		enabled: automations.length > 0,
	});
	const permissions = permissionsQuery.isError
		? undefined
		: permissionsQuery.data;
	const { rememberTrigger, restoreFocus } = useDialogFocusReturn();
	const focusFallbackRef = useRef<HTMLElement>(null);
	const [deleteDialog, setDeleteDialog] = useState<{
		automation: ChatAutomation | null;
		open: boolean;
		deleted: boolean;
	}>({ automation: null, open: false, deleted: false });

	// Mobile navigation removes the focused menu item. Focus the destination
	// section so keyboard users do not fall back to the page body.
	useEffect(() => {
		focusFallbackRef.current?.focus();
	}, []);

	const loadErrors = selectedOrganizations.flatMap((organization, index) => {
		const query = automationQueries[index];
		return query.isError
			? [{ organization, error: query.error, isRetrying: query.isFetching }]
			: [];
	});

	return (
		<ScrollArea
			className="min-h-0 flex-1 max-sm:mt-2"
			viewportClassName="[&>div]:relative [&>div]:block!"
		>
			<title>{pageTitle("Automations", "Agents")}</title>
			<AgentPageHeader
				floating={isMobile}
				mobileBack={{
					to: { pathname: "/agents", search: agentsBackSearch(searchParams) },
					label: "Back",
					alignWithChatTopBar: true,
				}}
			/>
			<div className="sm:p-4 sm:pt-8">
				<section
					ref={focusFallbackRef}
					tabIndex={-1}
					aria-label="Automations"
					className="mx-auto w-full max-w-4xl"
				>
					<AgentAutomationsPageView
						filter={filter}
						now={now}
						automations={automations}
						organizations={organizations}
						permissions={permissions}
						isCheckingPermissions={
							permissionsQuery.isFetching &&
							(permissionsQuery.isPlaceholderData || permissions === undefined)
						}
						permissionsError={permissionsQuery.error}
						onRetryPermissions={() => {
							focusFallbackRef.current?.focus();
							void permissionsQuery.refetch();
						}}
						onFocusLost={() => focusFallbackRef.current?.focus()}
						isLoading={automationQueries.some((query) => query.isLoading)}
						loadErrors={loadErrors}
						onRetry={(organizationId) => {
							focusFallbackRef.current?.focus();
							const index = selectedOrganizations.findIndex(
								(organization) => organization.id === organizationId,
							);
							void automationQueries[index]?.refetch();
						}}
						onMenuTrigger={rememberTrigger}
						onDeleteAutomation={(automation) =>
							setDeleteDialog({ automation, open: true, deleted: false })
						}
					/>
					<DeleteAutomationDialog
						permissions={permissions}
						automation={deleteDialog.automation}
						isOpen={deleteDialog.open}
						onDeleted={(automation) => {
							setDeleteDialog((current) =>
								current.automation?.id === automation.id
									? { ...current, open: false, deleted: true }
									: current,
							);
						}}
						onCancel={() =>
							setDeleteDialog((current) => ({ ...current, open: false }))
						}
						onCloseAutoFocus={(event) => {
							if (!deleteDialog.deleted) {
								restoreFocus(event);
							}
							if (!event.defaultPrevented) {
								event.preventDefault();
								focusFallbackRef.current?.focus();
							}
						}}
					/>
				</section>
			</div>
		</ScrollArea>
	);
};

export default AgentAutomationsPage;
