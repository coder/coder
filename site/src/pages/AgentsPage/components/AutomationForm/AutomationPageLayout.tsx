import type { FormikProps } from "formik";
import { ArrowLeftIcon } from "lucide-react";
import { useRef } from "react";
import { Link, useNavigate } from "react-router";
import type { ChatAutomation, Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { RetryButton } from "#/components/RetryButton/RetryButton";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import { pageTitle } from "#/utils/page";
import { AgentPageHeader } from "../AgentPageHeader";
import { SectionHeader } from "../SectionHeader";
import { AutomationForm, type AutomationFormValues } from "./AutomationForm";
import type { useAutomationResources } from "./useAutomationResources";

type AutomationPageLayoutProps = { title: string; children: React.ReactNode };

/** Keep the back link and content width in place while the editor loads. */
export const AutomationPageLayout: React.FC<AutomationPageLayoutProps> = ({
	title,
	children,
}) => (
	<ScrollArea className="min-h-0 flex-1" viewportClassName="[&>div]:block!">
		<title>{pageTitle(title, "Agents")}</title>
		<AgentPageHeader
			mobileBack={{ to: "/agents/automations", label: "Automations" }}
		/>
		<div className="p-4 pt-8 pb-12 sm:pt-10">
			<section className="mx-auto flex w-full max-w-3xl flex-col gap-6">
				<Button
					asChild
					variant="subtle"
					className="-ml-3 hidden self-start sm:inline-flex"
				>
					<Link to="/agents/automations">
						<ArrowLeftIcon />
						Back to automations
					</Link>
				</Button>
				{children}
			</section>
		</div>
	</ScrollArea>
);

type AutomationSetupSectionProps = {
	action?: React.ReactNode;
	headingRef?: React.Ref<HTMLHeadingElement>;
	isDirty: boolean;
	automation?: ChatAutomation;
	canSubmit: boolean;
	form: FormikProps<AutomationFormValues>;
	organizations: readonly Organization[];
	resources: ReturnType<typeof useAutomationResources>;
	isPending: boolean;
	submitError: unknown;
};

/** Shared create and edit layout for automation settings. */
export const AutomationSetupSection: React.FC<AutomationSetupSectionProps> = ({
	action,
	headingRef,
	isDirty,
	automation,
	canSubmit,
	form,
	organizations,
	resources,
	isPending,
	submitError,
}) => {
	const navigate = useNavigate();
	const {
		modelsQuery,
		projectsQuery,
		chatsQuery,
		modelOptions,
		projects,
		chats,
		resourceQueries,
	} = resources;

	return (
		<>
			<div className="sm:pb-6">
				{automation ? (
					<div className="flex items-center gap-4">
						<h1
							ref={headingRef}
							tabIndex={-1}
							className="m-0 min-w-0 wrap-anywhere text-2xl font-semibold text-content-primary outline-hidden"
						>
							{automation.name}
						</h1>
						{action}
					</div>
				) : (
					<SectionHeader
						label={
							<span className="block text-2xl font-semibold">
								Create automation
							</span>
						}
						description="New automations are enabled by default and run on their schedule. Runs may be skipped if the chat worker is unavailable or the chat is busy."
					/>
				)}
			</div>
			{!automation && organizations.length === 0 ? (
				<p className="m-0 text-sm text-content-secondary">
					You need access to an organization to create an automation.
				</p>
			) : (
				<>
					{resourceQueries.map(({ name, query }) =>
						query.error ? (
							<ErrorAlert
								key={name}
								error={query.error}
								showDebugDetail={false}
								actions={
									!isPending && (
										<RetryButton
											aria-label={`Retry loading ${name}`}
											isRetrying={query.isFetching}
											onRetry={() => void query.refetch()}
										/>
									)
								}
							/>
						) : null,
					)}
					<AutomationForm
						automation={automation}
						canSubmit={canSubmit}
						form={form}
						organizations={organizations}
						modelOptions={modelOptions}
						projects={projects}
						chats={chats}
						loadingModels={modelsQuery.isLoading}
						loadingProjects={projectsQuery.isLoading}
						loadingChats={chatsQuery.isLoading}
						hasMoreChats={chatsQuery.hasNextPage}
						loadingMoreChats={chatsQuery.isFetchingNextPage}
						onLoadMoreChats={() => void chatsQuery.fetchNextPage()}
						isPending={isPending}
						submitError={submitError}
						onCancel={() => navigate("/agents/automations")}
					/>
				</>
			)}
			{(isDirty || isPending) && (
				<AutomationLeaveDialog
					editing={Boolean(automation)}
					isPending={isPending}
				/>
			)}
		</>
	);
};

type AutomationLeaveDialogProps = {
	editing: boolean;
	isPending: boolean;
};

const AutomationLeaveDialog: React.FC<AutomationLeaveDialogProps> = ({
	editing,
	isPending,
}) => {
	const leaveTriggerRef = useRef<HTMLElement | null>(null);
	const leavePrompt = useUnsavedChangesPrompt(true);
	return (
		<ConfirmDialog
			open={leavePrompt.isOpen}
			title={
				isPending
					? editing
						? "Saving automation"
						: "Creating automation"
					: "Leave this page?"
			}
			description={
				isPending
					? "Wait for the automation to finish saving before leaving."
					: "Your automation has not been saved. Leave anyway?"
			}
			hideCancel={false}
			cancelText="Stay"
			confirmText="Leave"
			disabled={isPending}
			onClose={leavePrompt.onCancel}
			onConfirm={leavePrompt.onConfirm}
			onOpenAutoFocus={() => {
				leaveTriggerRef.current =
					document.activeElement instanceof HTMLElement
						? document.activeElement
						: null;
			}}
			onCloseAutoFocus={(event) => {
				const target = leaveTriggerRef.current;
				if (target?.isConnected) {
					event.preventDefault();
					target.focus();
				}
			}}
		/>
	);
};
