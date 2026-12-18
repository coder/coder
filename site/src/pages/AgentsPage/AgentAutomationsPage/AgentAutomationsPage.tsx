import { useEffect, useRef, useState } from "react";
import { useQueries, useQuery } from "react-query";
import { Navigate, useLocation } from "react-router";
import {
	chatAutomationPermissions,
	chatAutomations,
} from "#/api/queries/chatAutomations";
import type { ChatAutomation } from "#/api/typesGenerated";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";
import { useTime } from "#/hooks/useTime";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import { AgentPageHeader } from "../components/AgentPageHeader";
import { DeleteAutomationDialog } from "../components/DeleteAutomationDialog";
import { useDialogFocusReturn } from "../components/useDialogFocusReturn";
import { AgentAutomationsPageView } from "./AgentAutomationsPageView";

const FIFTEEN_MINUTES = 15 * 60_000;

const AgentAutomationsPage: React.FC = () => {
	const { experiments } = useDashboard();
	if (!experiments.includes("chat-automations")) {
		return <Navigate to="/agents" replace />;
	}
	return <AgentAutomationsPageContent />;
};

const AgentAutomationsPageContent: React.FC = () => {
	const { search } = useLocation();
	const { organizations } = useDashboard();
	const now = useTime(
		() => Math.floor(Date.now() / FIFTEEN_MINUTES) * FIFTEEN_MINUTES,
		{ interval: 60_000 },
	);
	const automationQueries = useQueries({
		queries: organizations.map((organization) =>
			chatAutomations(organization.id),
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

	const loadErrors = organizations.flatMap((organization, index) => {
		const query = automationQueries[index];
		return query.isError
			? [{ organization, error: query.error, isRetrying: query.isFetching }]
			: [];
	});

	return (
		<ScrollArea className="min-h-0 flex-1" viewportClassName="[&>div]:block!">
			<title>{pageTitle("Automations", "Agents")}</title>
			<AgentPageHeader
				mobileBack={{
					to: { pathname: "/agents", search },
					label: "Back",
					alignWithChatTopBar: true,
				}}
			/>
			<div className="p-4 pt-8">
				<section
					ref={focusFallbackRef}
					tabIndex={-1}
					aria-label="Automations"
					className="mx-auto w-full max-w-4xl"
				>
					<AgentAutomationsPageView
						now={now}
						automations={automations}
						organizations={organizations}
						permissions={permissions}
						isCheckingPermissions={
							permissionsQuery.isFetching &&
							(permissionsQuery.isError ||
								permissionsQuery.isPlaceholderData ||
								permissionsQuery.data === undefined)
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
							const index = organizations.findIndex(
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
