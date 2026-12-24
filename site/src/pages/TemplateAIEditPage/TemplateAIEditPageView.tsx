import { cn } from "cn";
import { useState } from "react";
import { Link as RouterLink } from "react-router";
import type { TemplateDraftFileDiff } from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { EmptyState } from "#/components/EmptyState/EmptyState";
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
import {
	type CheckProgress,
	MAX_FAILED_CHECKS,
	type TranscriptEntry,
} from "./templateSession";

type TemplateAIEditPageViewProps = {
	templateName: string;
	templateLink: string;
	isLoading: boolean;
	loadError: unknown;
	/** The session could not be loaded at all, so there is nothing to act on. */
	isUnavailable: boolean;
	transcript: readonly TranscriptEntry[];
	hasOlderMessages: boolean;
	isBusy: boolean;
	checkProgress: CheckProgress;
	chatError: string | undefined;
	proposal: readonly TemplateDraftFileDiff[];
	isSending: boolean;
	isResolving: boolean;
	actionError: unknown;
	/** Calls sent once the server has the prompt, so a failed send keeps the text. */
	onSend: (prompt: string, sent: () => void) => void;
	onAccept: () => void;
	onReject: () => void;
};

/** The template writing session: conversation on one side, proposal on the other. */
export const TemplateAIEditPageView: React.FC<TemplateAIEditPageViewProps> = (
	props,
) => {
	const { templateName, templateLink, loadError, actionError } = props;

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

			<SessionBody {...props} />
		</Margins>
	);
};

const SessionBody: React.FC<TemplateAIEditPageViewProps> = (props) => {
	if (props.isUnavailable) {
		return null;
	}
	if (props.isLoading) {
		return <Loader />;
	}
	return (
		<div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
			<section aria-label="Conversation" className="flex flex-col gap-4">
				<Transcript
					transcript={props.transcript}
					hasOlderMessages={props.hasOlderMessages}
				/>
				<SessionStatus
					isBusy={props.isBusy}
					checkProgress={props.checkProgress}
					chatError={props.chatError}
				/>
				<PromptForm
					isBusy={props.isBusy}
					isSending={props.isSending}
					onSend={props.onSend}
				/>
			</section>
			<section aria-label="Proposed changes" className="flex flex-col gap-4">
				<Proposal
					proposal={props.proposal}
					isBusy={props.isBusy}
					isResolving={props.isResolving}
					onAccept={props.onAccept}
					onReject={props.onReject}
				/>
			</section>
		</div>
	);
};

type TranscriptProps = Pick<
	TemplateAIEditPageViewProps,
	"transcript" | "hasOlderMessages"
>;

const Transcript: React.FC<TranscriptProps> = ({
	transcript,
	hasOlderMessages,
}) => {
	if (transcript.length === 0) {
		return (
			<EmptyState
				isCompact
				message="No messages yet"
				description="Ask for a change to this template to start."
			/>
		);
	}
	return (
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
							entryClassNames[entry.kind],
						)}
					>
						{entry.text}
					</li>
				))}
			</ol>
		</>
	);
};

const entryClassNames: Record<TranscriptEntry["kind"], string> = {
	user: "bg-surface-secondary",
	assistant: "",
	tool: "border-none py-0 text-content-secondary",
	"tool-error": "border-none py-0 text-content-destructive",
};

type PromptFormProps = Pick<
	TemplateAIEditPageViewProps,
	"isBusy" | "isSending" | "onSend"
>;

const PromptForm: React.FC<PromptFormProps> = ({
	isBusy,
	isSending,
	onSend,
}) => {
	const [prompt, setPrompt] = useState("");
	const canSend = prompt.trim() !== "" && !isBusy && !isSending;

	const handleSubmit = (event: React.FormEvent) => {
		event.preventDefault();
		if (canSend) {
			onSend(prompt.trim(), () => setPrompt(""));
		}
	};

	return (
		<form onSubmit={handleSubmit} className="flex flex-col gap-2">
			<Textarea
				aria-label="Describe the change"
				placeholder="For example: add a parameter for the disk size"
				rows={3}
				value={prompt}
				onChange={(event) => setPrompt(event.target.value)}
			/>
			<div>
				<Button type="submit" disabled={!canSend}>
					<Spinner loading={isSending} />
					Send
				</Button>
			</div>
		</form>
	);
};

type ProposalProps = Pick<
	TemplateAIEditPageViewProps,
	"proposal" | "isBusy" | "isResolving" | "onAccept" | "onReject"
>;

const Proposal: React.FC<ProposalProps> = ({
	proposal,
	isBusy,
	isResolving,
	onAccept,
	onReject,
}) => {
	if (proposal.length === 0) {
		return (
			<EmptyState
				isCompact
				message="No proposed changes"
				description="A change the model proposes shows up here for you to accept or reject."
			/>
		);
	}
	const cannotDecide = isBusy || isResolving;
	return (
		<>
			<div className="flex items-center gap-2">
				<Button onClick={onAccept} disabled={cannotDecide}>
					Accept
				</Button>
				<Button variant="outline" onClick={onReject} disabled={cannotDecide}>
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
