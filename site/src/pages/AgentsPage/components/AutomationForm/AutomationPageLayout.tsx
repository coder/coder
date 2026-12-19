import { ArrowLeftIcon } from "lucide-react";
import { createContext, useContext, useEffect, useRef } from "react";
import { useLocation, useNavigate } from "react-router";
import type { Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { UnsavedChangesDialog } from "#/components/Dialog/UnsavedChangesDialog/UnsavedChangesDialog";
import { RetryButton } from "#/components/RetryButton/RetryButton";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import { pageTitle } from "#/utils/page";
import { AgentPageHeader } from "../AgentPageHeader";
import { normalizeLocationSearch } from "../ChatsSidebar/locationSearch";
import { LinkWithSearch } from "../LinkWithSearch";
import { SectionHeader } from "../SectionHeader";
import { AutomationForm, type AutomationFormState } from "./AutomationForm";
import type { useAutomationResources } from "./useAutomationResources";

const AutomationPageFocusContext = createContext<(() => void) | null>(null);

type AutomationPageLayoutProps = {
	title: string;
	actions?: React.ReactNode;
	children: React.ReactNode;
};

/** Keep the back link and content width in place while the editor loads. */
export const AutomationPageLayout: React.FC<AutomationPageLayoutProps> = ({
	title,
	actions,
	children,
}) => {
	const location = useLocation();
	const sectionRef = useRef<HTMLElement>(null);
	useEffect(() => {
		// The editor may already have focused its loaded heading.
		if (document.activeElement === document.body) {
			sectionRef.current?.focus();
		}
	}, []);

	return (
		<ScrollArea className="min-h-0 flex-1" viewportClassName="[&>div]:block!">
			<title>{pageTitle(title, "Agents")}</title>
			<div className="relative">
				<AgentPageHeader
					mobileBack={{
						to: {
							pathname: "/agents/automations",
							search: normalizeLocationSearch(location.search),
						},
						label: "Automations",
					}}
				/>
				<div className="p-4 pt-8 pb-12 sm:pt-10">
					<section
						ref={sectionRef}
						tabIndex={-1}
						aria-label={title}
						className="mx-auto flex w-full max-w-3xl flex-col gap-6"
					>
						<div className="contents sm:flex sm:items-center sm:justify-between">
							<Button
								asChild
								variant="subtle"
								className="-ml-3 hidden sm:inline-flex"
							>
								<LinkWithSearch pathname="/agents/automations">
									<ArrowLeftIcon />
									Back to automations
								</LinkWithSearch>
							</Button>
							{actions && (
								<div className="max-sm:absolute max-sm:top-2.5 max-sm:right-4">
									{actions}
								</div>
							)}
						</div>
						<AutomationPageFocusContext
							value={() => sectionRef.current?.focus()}
						>
							{children}
						</AutomationPageFocusContext>
					</section>
				</div>
			</div>
		</ScrollArea>
	);
};

/** Keeps focus on the page when refetching removes the Retry button. */
export const AutomationRetryButton: React.FC<
	React.ComponentProps<typeof RetryButton>
> = ({ onRetry, ...props }) => {
	const focusPage = useContext(AutomationPageFocusContext);
	if (!focusPage) {
		throw new Error(
			"AutomationRetryButton must be inside AutomationPageLayout.",
		);
	}
	return (
		<RetryButton
			{...props}
			onRetry={() => {
				focusPage();
				onRetry();
			}}
		/>
	);
};

type AutomationSetupSectionProps = AutomationFormState & {
	action?: React.ReactNode;
	headingRef?: React.Ref<HTMLHeadingElement>;
	canSubmit: boolean;
	organizations: readonly Organization[];
	resources: ReturnType<typeof useAutomationResources>;
	isPending: boolean;
	submitError: unknown;
};

/** Keep navigation blocked while the form has unsaved changes or a pending request. */
export const AutomationSetupSection: React.FC<AutomationSetupSectionProps> = ({
	action,
	headingRef,
	canSubmit,
	organizations,
	resources,
	isPending,
	submitError,
	...state
}) => {
	const { automation, form } = state;
	const location = useLocation();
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
			{!automation && organizations.length === 0 && !form.dirty ? (
				<p className="m-0 text-sm text-content-secondary">
					You need permission to create automations in an organization.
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
										<AutomationRetryButton
											aria-label={`Retry loading ${name}`}
											isRetrying={query.isFetching}
											onRetry={() => {
												if (
													name === "chats" &&
													chatsQuery.isFetchNextPageError
												) {
													void chatsQuery.fetchNextPage();
												} else {
													void query.refetch();
												}
											}}
										/>
									)
								}
							/>
						) : null,
					)}
					<AutomationForm
						{...state}
						canSubmit={canSubmit}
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
						onCancel={() =>
							navigate({
								pathname: "/agents/automations",
								search: normalizeLocationSearch(location.search),
							})
						}
					/>
				</>
			)}
			{(form.dirty || isPending) && (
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
	const prompt = useUnsavedChangesPrompt(true);
	return (
		<UnsavedChangesDialog
			open={prompt.isOpen}
			onClose={prompt.onCancel}
			onConfirm={prompt.onConfirm}
			pending={
				isPending
					? {
							title: editing ? "Saving automation" : "Creating automation",
							description:
								"Wait for the automation to finish saving before leaving.",
						}
					: undefined
			}
		/>
	);
};
