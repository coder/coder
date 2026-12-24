import { cn } from "cn";
import { useRef, useState } from "react";
import { Link as RouterLink } from "react-router";
import type {
	PublishTemplateDraftRequest,
	TemplateDraft,
	TemplateDraftFileDiff,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { Link } from "#/components/Link/Link";
import { Loader } from "#/components/Loader/Loader";
import { Margins } from "#/components/Margins/Margins";
import {
	PageHeader,
	PageHeaderSubtitle,
	PageHeaderTitle,
} from "#/components/PageHeader/PageHeader";
import { Spinner } from "#/components/Spinner/Spinner";
import { SyntaxHighlighter } from "#/components/SyntaxHighlighter/SyntaxHighlighter";
import { Textarea } from "#/components/Textarea/Textarea";
import { DraftPanel } from "./DraftPanel";
import { PublishDraftDialog } from "./PublishDraftDialog";
import {
	type CheckProgress,
	describeNotReady,
	MAX_FAILED_CHECKS,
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
	/** Undefined until the first prompt opens the session. */
	draft: TemplateDraft | undefined;
	transcript: readonly TranscriptEntry[];
	hasOlderMessages: boolean;
	isBusy: boolean;
	checkProgress: CheckProgress;
	chatError: string | undefined;
	proposal: readonly TemplateDraftFileDiff[];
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

/** The template writing session: conversation on one side, proposal on the other. */
export const TemplateAIEditPageView: React.FC<TemplateAIEditPageViewProps> = ({
	templateName,
	templateLink,
	isLoading,
	loadError,
	isUnavailable,
	notReady,
	draft,
	transcript,
	hasOlderMessages,
	isBusy,
	checkProgress,
	chatError,
	proposal,
	isSending,
	isResolving,
	isStartingCheck,
	isPublishing,
	actionError,
	publishError,
	onSend,
	onAccept,
	onReject,
	onCheck,
	onOpenPublish,
	onPublish,
}) => {
	const publishButtonRef = useRef<HTMLButtonElement>(null);
	const closePublish = () => setIsPublishOpen(false);
	const [prompt, setPrompt] = useState("");
	const [isPublishOpen, setIsPublishOpen] = useState(false);
	const isPublished = draft?.published_version_id !== undefined;
	const canSend = prompt.trim() !== "" && !isBusy && !isSending && !isPublished;

	const handleSubmit = (event: React.FormEvent) => {
		event.preventDefault();
		if (!canSend) {
			return;
		}
		onSend(prompt.trim(), () => setPrompt(""));
	};

	return (
		<Margins className="pb-12">
			<PageHeader
				actions={
					<Button asChild variant="outline">
						<RouterLink to={templateLink}>Back to template</RouterLink>
					</Button>
				}
			>
				<PageHeaderTitle>Edit {templateName} with AI</PageHeaderTitle>
				<PageHeaderSubtitle>
					Describe a change. Accepting keeps it in this draft. The template
					itself is not changed.
				</PageHeaderSubtitle>
			</PageHeader>

			{Boolean(loadError) && <ErrorAlert error={loadError} className="mb-4" />}
			{Boolean(actionError) && (
				<ErrorAlert error={actionError} className="mb-4" />
			)}

			{isUnavailable ? null : isLoading ? (
				<Loader />
			) : notReady ? (
				<NotReadyNotice notReady={notReady} />
			) : (
				<div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
					<section aria-label="Conversation" className="flex flex-col gap-4">
						{transcript.length === 0 ? (
							<EmptyState
								isCompact
								message="No messages yet"
								description="Ask for a change to this template to start."
							/>
						) : (
							<>
								{hasOlderMessages && (
									<p className="m-0 text-sm text-content-secondary">
										Showing the latest messages only.
									</p>
								)}
								<ol className="m-0 flex list-none flex-col gap-2 p-0">
									{transcript.map((entry) => (
										<li
											key={entry.key}
											className={cn(
												"whitespace-pre-wrap rounded-md border border-solid border-border px-3 py-2 text-sm",
												entry.kind === "user" && "bg-surface-secondary",
												entry.kind === "tool" &&
													"border-none py-0 text-content-secondary",
												entry.kind === "tool-error" &&
													"border-none py-0 text-content-destructive",
											)}
										>
											{entry.text}
										</li>
									))}
								</ol>
							</>
						)}

						<SessionStatus
							isBusy={isBusy}
							checkProgress={checkProgress}
							chatError={chatError}
						/>

						<form onSubmit={handleSubmit} className="flex flex-col gap-2">
							<Textarea
								aria-label="Describe the change"
								placeholder="For example: add a parameter for the disk size"
								rows={3}
								disabled={isPublished}
								value={prompt}
								onChange={(event) => setPrompt(event.target.value)}
							/>
							<div>
								<Button type="submit" disabled={!canSend}>
									<Spinner loading={isSending} />
									Send
								</Button>
							</div>
							{isPublished && (
								<p className="m-0 text-sm text-content-secondary">
									This session is finished.{" "}
									<Link asChild>
										<RouterLink to={`${templateLink}/ai-edit`}>
											Start a new session
										</RouterLink>
									</Link>{" "}
									to make more changes.
								</p>
							)}
						</form>
					</section>

					<section
						aria-label="Proposed changes"
						className="flex flex-col gap-4"
					>
						{draft && (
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
						)}
						{proposal.length === 0 ? (
							<EmptyState
								isCompact
								message="No proposed changes"
								description="A change the model proposes shows up here for you to accept or reject."
							/>
						) : (
							<>
								<div className="flex items-center gap-2">
									<Button onClick={onAccept} disabled={isBusy || isResolving}>
										Accept
									</Button>
									<Button
										variant="outline"
										onClick={onReject}
										disabled={isBusy || isResolving}
									>
										Reject
									</Button>
									{isBusy && (
										<span className="text-sm text-content-secondary">
											You can decide when the model is done.
										</span>
									)}
								</div>
								{proposal.map((file) => (
									<article
										key={file.path}
										aria-label={file.path}
										className="overflow-hidden rounded-md border border-solid border-border"
									>
										<header className="flex items-center gap-2 border-0 border-b border-solid border-border px-3 py-2">
											<span className="font-mono text-sm">{file.path}</span>
											<Badge size="sm">{file.status}</Badge>
										</header>
										<SyntaxHighlighter
											filename={file.path}
											value={file.after}
											compareWith={file.before}
										/>
									</article>
								))}
							</>
						)}
					</section>
				</div>
			)}

			{draft && isPublishOpen && (
				<PublishDraftDialog
					suggestedMessage={draft.suggested_version_message}
					isPublishing={isPublishing}
					error={publishError}
					onClose={closePublish}
					returnFocusTo={publishButtonRef}
					onConfirm={(request) => onPublish(request, closePublish)}
				/>
			)}
		</Margins>
	);
};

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

type SessionStatusProps = {
	isBusy: boolean;
	checkProgress: CheckProgress;
	chatError: string | undefined;
};

const SessionStatus: React.FC<SessionStatusProps> = ({
	isBusy,
	checkProgress,
	chatError,
}) => {
	if (chatError !== undefined) {
		return (
			<Alert severity="error">
				<AlertTitle>The chat stopped with an error</AlertTitle>
				<AlertDescription>{chatError}</AlertDescription>
			</Alert>
		);
	}
	if (checkProgress.stopped) {
		return (
			<Alert severity="warning">
				<AlertTitle>Stopped after {MAX_FAILED_CHECKS} failed checks</AlertTitle>
				<AlertDescription>
					The proposed change was discarded. Last error:{" "}
					{checkProgress.lastError || "Unknown"}
				</AlertDescription>
			</Alert>
		);
	}
	if (!isBusy) {
		return null;
	}
	if (checkProgress.failedChecks > 0) {
		return (
			<Alert severity="info">
				<AlertTitle>
					Check failed, trying again ({checkProgress.failedChecks} of{" "}
					{MAX_FAILED_CHECKS})
				</AlertTitle>
				<AlertDescription>
					{checkProgress.lastError || "Unknown"}
				</AlertDescription>
			</Alert>
		);
	}
	return (
		<div
			role="status"
			className="flex items-center gap-2 text-sm text-content-secondary"
		>
			<Spinner loading size="sm" />
			Working on it
		</div>
	);
};
