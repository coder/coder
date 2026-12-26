import { ChevronLeftIcon } from "lucide-react";
import { createContext, useContext, useRef, useState } from "react";
import { Link as RouterLink } from "react-router";
import type {
	PublishTemplateDraftRequest,
	TemplateDraft,
	TemplateDraftCheck,
	TemplateDraftFileDiff,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { Sidebar } from "#/components/FullPageLayout/Sidebar";
import {
	Topbar,
	TopbarData,
	TopbarDivider,
	TopbarIconButton,
} from "#/components/FullPageLayout/Topbar";
import { Loader } from "#/components/Loader/Loader";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { TemplateFileTree } from "#/modules/templates/TemplateFiles/TemplateFileTree";
import { ChatPanel, Transcript } from "./ChatPanel";
import { CheckBadge, CodePanel } from "./CodePanel";
import { DraftPanel } from "./DraftPanel";
import { PublishDraftDialog } from "./PublishDraftDialog";
import {
	buildFileTree,
	type CheckSummary,
	defaultPath,
	listSessionFiles,
	proposalKey,
	summarizeCheck,
} from "./sessionFiles";
import {
	type ChatFailure,
	type CheckProgress,
	describeNotReady,
	type NotReady,
	type TranscriptEntry,
} from "./templateSession";

type TemplateAIEditPageViewProps = {
	templateName: string;
	templateLink: string;
	isLoading: boolean;
	loadError: unknown;
	/** The session could not be loaded at all, so there is nothing to act on. */
	isUnavailable: boolean;
	/** Why a session cannot start here. Undefined when it can. */
	notReady: NotReady | undefined;
	/** The user may no longer update the template, so the draft is closed to them. */
	accessLost: boolean;
	/** The template's active version is no longer the one the draft started from. */
	baseChanged: boolean;
	/** Undefined until the first prompt opens the session. */
	draft: TemplateDraft | undefined;
	transcript: readonly TranscriptEntry[];
	hasOlderMessages: boolean;
	isBusy: boolean;
	checkProgress: CheckProgress;
	chatError: ChatFailure | undefined;
	/** Every file of the draft, with the waiting proposal applied. */
	files: Readonly<Record<string, string>>;
	proposal: readonly TemplateDraftFileDiff[];
	/** The newest check of the waiting proposal, when it was checked. */
	proposalCheck: TemplateDraftCheck | undefined;
	isSending: boolean;
	isResolving: boolean;
	isStartingCheck: boolean;
	isPublishing: boolean;
	actionError: unknown;
	publishError: unknown;
	/** Calls sent once the server has the prompt, so a failed send keeps the text. */
	onSend: (prompt: string, sent: () => void) => void;
	onAccept: () => void;
	onReject: () => void;
	onCheck: () => void;
	/** Called when the publish dialog opens, so it starts without an old error. */
	onOpenPublish: () => void;
	/** Calls published once the server has made the version. */
	onPublish: (
		request: PublishTemplateDraftRequest,
		published: () => void,
	) => void;
};

/**
 * The template writing session, laid out as the template editor is: the
 * files on the left, the open file and the check output in the middle, and
 * the conversation with the model on the right.
 */
export const TemplateAIEditPageView: React.FC<TemplateAIEditPageViewProps> = (
	props,
) => {
	const { templateName, templateLink, loadError, actionError } = props;
	const check = summarizeCheck(shownCheck(props), props.checkProgress);

	return (
		<div className="flex h-screen flex-col">
			<Topbar className="grid grid-cols-[1fr_2fr_1fr]">
				<div>
					<Tooltip>
						<TooltipTrigger asChild>
							<TopbarIconButton asChild>
								<RouterLink to={templateLink} aria-label="Back to the template">
									<ChevronLeftIcon />
								</RouterLink>
							</TopbarIconButton>
						</TooltipTrigger>
						<TooltipContent side="bottom">Back to the template</TooltipContent>
					</Tooltip>
				</div>
				<TopbarData>
					<RouterLink
						to={templateLink}
						className="text-content-primary no-underline hover:underline"
					>
						{templateName}
					</RouterLink>
					<TopbarDivider />
					<span className="text-content-secondary">draft, not published</span>
				</TopbarData>
				<div className="flex items-center justify-end gap-2 pr-4">
					<CheckBadge check={check} />
				</div>
			</Topbar>

			{(Boolean(loadError) || Boolean(actionError)) && (
				<div className="flex flex-col gap-2 p-3">
					{Boolean(loadError) && <ErrorAlert error={loadError} />}
					{Boolean(actionError) && <ErrorAlert error={actionError} />}
				</div>
			)}

			<SessionBody {...props} check={check} />
		</div>
	);
};

/**
 * The check the page reports. A waiting proposal shows its own check. With
 * no proposal the page shows the newest check of the accepted files, unless
 * it passed on files that have changed since.
 */
const shownCheck = ({
	proposal,
	proposalCheck,
	draft,
}: TemplateAIEditPageViewProps): TemplateDraftCheck | undefined => {
	if (proposal.length > 0 || draft === undefined) {
		return proposalCheck;
	}
	const last = draft.last_check;
	if (last?.status === "passed" && !draft.files_checked) {
		return undefined;
	}
	return last;
};

type SessionBodyProps = TemplateAIEditPageViewProps & {
	check: CheckSummary;
};

const SessionBody: React.FC<SessionBodyProps> = (props) => {
	const files = listSessionFiles(props.files, props.proposal);
	// The file the user picked is kept only for the proposal it was picked
	// in, so a new proposal opens on the first file it changes.
	const currentProposal = proposalKey(props.proposal);
	const [picked, setPicked] = useState<{ path: string; proposal: string }>();
	const pickedFile =
		picked?.proposal === currentProposal
			? files.find((file) => file.path === picked.path)
			: undefined;
	const activePath = pickedFile?.path ?? defaultPath(files);
	const activeFile = files.find((file) => file.path === activePath);

	if (props.isUnavailable) {
		return null;
	}
	if (props.isLoading) {
		return <Loader />;
	}
	if (props.notReady) {
		return <NotReadyNotice notReady={props.notReady} />;
	}
	if (props.accessLost) {
		return (
			<ClosedSession
				transcript={props.transcript}
				hasOlderMessages={props.hasOlderMessages}
			/>
		);
	}
	return (
		<div className="flex flex-1 basis-0 overflow-hidden">
			<Sidebar>
				<div className="flex h-10.5 items-center py-0 pl-4 pr-2">
					<span className="text-sm text-content-primary">Files</span>
				</div>
				<ChangedPathsContext
					value={
						new Set(
							files
								.filter((file) => file.change !== undefined)
								.map((file) => file.path),
						)
					}
				>
					<TemplateFileTree
						fileTree={buildFileTree(files)}
						activePath={activePath}
						Label={FileLabel}
						onSelect={(path) => {
							if (files.some((file) => file.path === path)) {
								setPicked({ path, proposal: currentProposal });
							}
						}}
					/>
				</ChangedPathsContext>
			</Sidebar>

			<CodePanel
				file={activeFile}
				changedFiles={props.proposal.length}
				check={props.check}
				isBusy={props.isBusy}
				isResolving={props.isResolving}
				onAccept={props.onAccept}
				onReject={props.onReject}
			>
				{props.draft && <DraftSection {...props} draft={props.draft} />}
			</CodePanel>

			<ChatPanel
				templateName={props.templateName}
				templateLink={props.templateLink}
				isPublished={props.draft?.published_version_id !== undefined}
				transcript={props.transcript}
				hasOlderMessages={props.hasOlderMessages}
				isBusy={props.isBusy}
				checkProgress={props.checkProgress}
				chatError={props.chatError}
				hasProposal={props.draft?.has_proposal ?? false}
				isSending={props.isSending}
				onSend={props.onSend}
			/>
		</div>
	);
};

type ClosedSessionProps = Pick<
	TemplateAIEditPageViewProps,
	"transcript" | "hasOlderMessages"
>;

/** What is left of a session for a user who lost access to the template. */
const ClosedSession: React.FC<ClosedSessionProps> = (props) => (
	<div className="mx-auto flex w-full max-w-3xl flex-col gap-4 overflow-y-auto p-6">
		<Alert severity="warning">
			<AlertTitle>You can no longer edit this template</AlertTitle>
			<AlertDescription>
				Your permission to change this template was removed. The conversation is
				kept below. The draft and its changes are closed to you, and nothing
				more can be published from this session.
			</AlertDescription>
		</Alert>
		<section aria-label="Conversation" className="flex flex-col gap-3">
			<Transcript {...props} />
		</section>
	</div>
);

type NotReadyNoticeProps = {
	notReady: NotReady;
};

const NotReadyNotice: React.FC<NotReadyNoticeProps> = ({ notReady }) => {
	const message = describeNotReady(notReady);
	return (
		<EmptyState
			message={message.title}
			description={message.detail}
			cta={
				message.fix && (
					<Button asChild>
						<RouterLink to={message.fix.to}>{message.fix.label}</RouterLink>
					</Button>
				)
			}
		/>
	);
};

type DraftSectionProps = Pick<
	TemplateAIEditPageViewProps,
	| "templateLink"
	| "baseChanged"
	| "isBusy"
	| "isStartingCheck"
	| "isPublishing"
	| "publishError"
	| "onCheck"
	| "onOpenPublish"
	| "onPublish"
> & { draft: TemplateDraft };

/** The draft's state, with the dialog its Publish button opens. */
const DraftSection: React.FC<DraftSectionProps> = ({
	draft,
	templateLink,
	baseChanged,
	isBusy,
	isStartingCheck,
	isPublishing,
	publishError,
	onCheck,
	onOpenPublish,
	onPublish,
}) => {
	const [isPublishOpen, setIsPublishOpen] = useState(false);
	const publishButtonRef = useRef<HTMLButtonElement>(null);
	const closePublish = () => setIsPublishOpen(false);

	return (
		<>
			<DraftPanel
				draft={draft}
				templateLink={templateLink}
				isBusy={isBusy}
				isStartingCheck={isStartingCheck}
				onCheck={onCheck}
				onOpenPublish={() => {
					onOpenPublish();
					setIsPublishOpen(true);
				}}
				publishButtonRef={publishButtonRef}
			/>
			{isPublishOpen && (
				<PublishDraftDialog
					suggestedMessage={draft.suggested_version_message}
					baseChanged={baseChanged}
					isPublishing={isPublishing}
					error={publishError}
					onClose={closePublish}
					returnFocusTo={publishButtonRef}
					onConfirm={(request) => onPublish(request, closePublish)}
				/>
			)}
		</>
	);
};

/** The paths the waiting proposal changes, for the labels of the file tree. */
const ChangedPathsContext = createContext<ReadonlySet<string>>(new Set());

type FileLabelProps = {
	path: string;
	label: string;
};

/** Marks a file the waiting proposal changes, as an editor marks an unsaved file. */
const FileLabel: React.FC<FileLabelProps> = ({ path, label }) => {
	const changed = useContext(ChangedPathsContext).has(path);
	return (
		<span className="flex grow items-center gap-2">
			<span className="grow">{label}</span>
			{changed && (
				<span
					role="img"
					aria-label="changed by AI"
					className="size-1.5 rounded-full bg-content-warning"
				/>
			)}
		</span>
	);
};
