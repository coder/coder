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
} from "#/components/FullPageLayout/Topbar";
import { TopbarBackLink } from "#/components/FullPageLayout/TopbarBackLink";
import { Loader } from "#/components/Loader/Loader";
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
	type SessionFile,
	summarizeCheck,
} from "./sessionFiles";
import { TemplateChangedAlert } from "./TemplateChangedAlert";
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
	/** The deployment takes no prompts. A session that is open stays open. */
	isWritingTurnedOff: boolean;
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
	/** The error of the last send, shown beside the prompt box. */
	sendError: unknown;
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
	const { loadError } = props;
	// An action is refused once access is lost, and the notice of the closed
	// session already says why.
	const actionError = props.accessLost ? undefined : props.actionError;
	const check = summarizeCheck(shownCheck(props), props.checkProgress);

	return (
		<PageFrame
			templateName={props.templateName}
			templateLink={props.templateLink}
			draft={props.draft}
			check={check}
		>
			{(Boolean(loadError) || Boolean(actionError)) && (
				<div className="flex flex-col gap-2 p-3">
					{Boolean(loadError) && <ErrorAlert error={loadError} />}
					{Boolean(actionError) && <ErrorAlert error={actionError} />}
				</div>
			)}

			<SessionBody {...props} check={check} />
		</PageFrame>
	);
};

type TemplateAIEditNoticeProps = Pick<
	TemplateAIEditPageViewProps,
	"templateName" | "templateLink"
> & { notReady: NotReady };

/** The page when there is no session to show, only the reason why. */
export const TemplateAIEditNotice: React.FC<TemplateAIEditNoticeProps> = ({
	templateName,
	templateLink,
	notReady,
}) => (
	<PageFrame
		templateName={templateName}
		templateLink={templateLink}
		draft={undefined}
		check={undefined}
	>
		<NotReadyNotice notReady={notReady} />
	</PageFrame>
);

type PageFrameProps = Pick<
	TemplateAIEditPageViewProps,
	"templateName" | "templateLink" | "draft"
> & {
	check: CheckSummary | undefined;
	children: React.ReactNode;
};

const PageFrame: React.FC<PageFrameProps> = ({
	templateName,
	templateLink,
	draft,
	check,
	children,
}) => (
	<div className="flex h-screen flex-col">
		<Topbar className="grid grid-cols-[1fr_2fr_1fr]">
			<div>
				<TopbarBackLink to={templateLink} label="Back to the template" />
			</div>
			<TopbarData>
				<RouterLink
					to={templateLink}
					className="text-content-primary no-underline hover:underline"
				>
					{templateName}
				</RouterLink>
				{draft && (
					<>
						<TopbarDivider />
						<span className="text-content-secondary">
							{draft.published_version_id === undefined
								? "draft, not published"
								: "published"}
						</span>
					</>
				)}
			</TopbarData>
			<div className="flex items-center justify-end gap-2 pr-4">
				{check && <CheckBadge check={check} />}
			</div>
		</Topbar>
		{children}
	</div>
);

/** The one check the page reports, in the badge, the draft panel and Output. */
const shownCheck = ({
	proposal,
	proposalCheck,
	draft,
}: TemplateAIEditPageViewProps): TemplateDraftCheck | undefined =>
	proposal.length > 0 || draft?.has_proposal
		? proposalCheck
		: draft?.last_check;

type SessionBodyProps = TemplateAIEditPageViewProps & {
	check: CheckSummary;
};

/** Shows why there is no session to work in, or the session itself. */
const SessionBody: React.FC<SessionBodyProps> = (props) => {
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
	return <SessionEditor {...props} />;
};

/** The files, the open file with its check, and the conversation. */
const SessionEditor: React.FC<SessionBodyProps> = (props) => {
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

	return (
		<div className="flex flex-1 basis-0 overflow-hidden">
			<FilesSidebar
				files={files}
				activePath={activePath}
				onSelect={(path) => setPicked({ path, proposal: currentProposal })}
			/>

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
				isWritingTurnedOff={props.isWritingTurnedOff}
				transcript={props.transcript}
				hasOlderMessages={props.hasOlderMessages}
				isBusy={props.isBusy}
				checkProgress={props.checkProgress}
				chatError={props.chatError}
				hasProposal={props.draft?.has_proposal ?? false}
				isSending={props.isSending}
				sendError={props.sendError}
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

type FilesSidebarProps = {
	files: readonly SessionFile[];
	activePath: string | undefined;
	onSelect: (path: string) => void;
};

const FilesSidebar: React.FC<FilesSidebarProps> = ({
	files,
	activePath,
	onSelect,
}) => (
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
						onSelect(path);
					}
				}}
			/>
		</ChangedPathsContext>
	</Sidebar>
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
> & { draft: TemplateDraft; check: CheckSummary };

/** The draft's state, with the dialog its Publish button opens. */
const DraftSection: React.FC<DraftSectionProps> = ({
	draft,
	check,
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
		<div className="flex flex-col gap-3">
			{baseChanged && <TemplateChangedAlert />}
			<DraftPanel
				draft={draft}
				check={check}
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
		</div>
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
