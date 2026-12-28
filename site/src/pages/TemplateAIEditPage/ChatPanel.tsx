import { cn } from "cn";
import { CheckIcon, SendIcon, SparklesIcon, XIcon } from "lucide-react";
import { useState } from "react";
import { Link as RouterLink } from "react-router";
import { getErrorMessage } from "#/api/errors";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { Markdown } from "#/components/Markdown/Markdown";
import { Spinner } from "#/components/Spinner/Spinner";
import { Textarea } from "#/components/Textarea/Textarea";
import {
	type ChatFailure,
	type CheckProgress,
	MAX_FAILED_CHECKS,
	type TranscriptEntry,
} from "./templateSession";
import { useFollowNewest } from "./useFollowNewest";

type ChatPanelProps = {
	templateName: string;
	templateLink: string;
	/** A published draft cannot change, so it takes no more prompts. */
	isPublished: boolean;
	/** The deployment takes no prompts, but the draft can still be published. */
	isWritingTurnedOff: boolean;
	transcript: readonly TranscriptEntry[];
	hasOlderMessages: boolean;
	isBusy: boolean;
	checkProgress: CheckProgress;
	chatError: ChatFailure | undefined;
	/** A change the model made before it stopped still waits for a decision. */
	hasProposal: boolean;
	isSending: boolean;
	sendError: unknown;
	/** Calls sent once the server has the prompt, so a failed send keeps the text. */
	onSend: (prompt: string, sent: () => void) => void;
};

/** The conversation with the model and the box for the next prompt. */
export const ChatPanel: React.FC<ChatPanelProps> = ({
	templateName,
	templateLink,
	isPublished,
	isWritingTurnedOff,
	transcript,
	hasOlderMessages,
	isBusy,
	checkProgress,
	chatError,
	hasProposal,
	isSending,
	sendError,
	onSend,
}) => {
	const { viewportRef, contentRef, onScroll, follow } = useFollowNewest();

	return (
		<aside
			aria-label="Conversation"
			className="flex h-full w-[420px] shrink-0 flex-col border-0 border-l border-solid border-border"
		>
			<header className="flex h-10.5 shrink-0 items-center gap-2 border-0 border-b border-solid border-border px-4 text-sm">
				<SparklesIcon className="size-icon-xs text-content-link" />
				<span className="font-medium text-content-primary">Coder Agents</span>
				<span className="truncate text-content-secondary">
					· working on {templateName}
				</span>
			</header>

			<div
				ref={viewportRef}
				onScroll={onScroll}
				role="region"
				aria-label="Messages"
				className="flex-1 overflow-y-auto"
			>
				<div ref={contentRef} className="flex flex-col gap-3 p-4">
					<Transcript
						transcript={transcript}
						hasOlderMessages={hasOlderMessages}
					/>
					<SessionStatus
						isBusy={isBusy}
						checkProgress={checkProgress}
						stopped={
							chatError && (
								<ChatStopped chatError={chatError} hasProposal={hasProposal} />
							)
						}
					/>
				</div>
			</div>

			<PromptForm
				templateLink={templateLink}
				isPublished={isPublished}
				isWritingTurnedOff={isWritingTurnedOff}
				isBusy={isBusy}
				isSending={isSending}
				sendError={sendError}
				onSend={(prompt, sent) => {
					// The user's own prompt is always brought into view.
					follow();
					onSend(prompt, sent);
				}}
			/>
		</aside>
	);
};

type TranscriptProps = Pick<ChatPanelProps, "transcript" | "hasOlderMessages">;

export const Transcript: React.FC<TranscriptProps> = ({
	transcript,
	hasOlderMessages,
}) => {
	if (transcript.length === 0) {
		return (
			<p className="m-0 text-sm text-content-secondary">
				Describe a change to this template. The model proposes it, you review it
				in the editor, and nothing is published until you say so.
			</p>
		);
	}
	return (
		<>
			{hasOlderMessages && (
				<p className="m-0 text-xs text-content-secondary">
					Showing the latest messages only.
				</p>
			)}
			<ol className="m-0 flex list-none flex-col gap-2 p-0">
				{transcript.map((entry) => (
					<TranscriptLine key={entry.key} entry={entry} />
				))}
			</ol>
		</>
	);
};

const TranscriptLine: React.FC<{ entry: TranscriptEntry }> = ({ entry }) => {
	switch (entry.kind) {
		case "user":
			return (
				<li className="ml-8 self-end whitespace-pre-wrap rounded-lg bg-surface-secondary px-3 py-2 text-sm">
					{entry.text}
				</li>
			);
		case "assistant":
			return (
				<li className="text-sm">
					{/* The model answers in Markdown, so tables and code read as such. */}
					<Markdown className="text-sm [&_table]:text-xs">
						{entry.text}
					</Markdown>
				</li>
			);
		default:
			return <ToolLine entry={entry} />;
	}
};

const ToolLine: React.FC<{ entry: TranscriptEntry }> = ({ entry }) => {
	const failed = entry.kind === "tool-error";
	const Icon = failed ? XIcon : CheckIcon;
	return (
		<li
			className={cn(
				"flex flex-col gap-1 text-xs",
				failed ? "text-content-destructive" : "text-content-secondary",
			)}
		>
			<span className="flex items-start gap-1.5">
				<Icon className="mt-0.5 size-3 shrink-0" />
				{entry.text}
			</span>
			{entry.details !== undefined && entry.details.length > 0 && (
				<ErrorLines lines={entry.details} className="ml-4.5" />
			)}
		</li>
	);
};

type ErrorLinesProps = {
	lines: readonly string[];
	className?: string;
};

/** What Terraform wrote about a failed import, kept as it was written. */
export const ErrorLines: React.FC<ErrorLinesProps> = ({ lines, className }) => (
	<pre
		className={cn(
			"m-0 overflow-x-auto whitespace-pre-wrap rounded-md bg-surface-secondary p-2 font-mono text-xs text-content-primary",
			className,
		)}
	>
		{lines.join("\n")}
	</pre>
);

type PromptFormProps = Pick<
	ChatPanelProps,
	| "templateLink"
	| "isPublished"
	| "isWritingTurnedOff"
	| "isBusy"
	| "isSending"
	| "sendError"
	| "onSend"
>;

const PromptForm: React.FC<PromptFormProps> = ({
	templateLink,
	isPublished,
	isWritingTurnedOff,
	isBusy,
	isSending,
	sendError,
	onSend,
}) => {
	const [prompt, setPrompt] = useState("");
	const takesNoPrompts = isPublished || isWritingTurnedOff;
	const canSend =
		prompt.trim() !== "" && !isBusy && !isSending && !takesNoPrompts;

	const handleSubmit = (event: React.FormEvent) => {
		event.preventDefault();
		if (canSend) {
			onSend(prompt.trim(), () => setPrompt(""));
		}
	};

	return (
		<form
			onSubmit={handleSubmit}
			className="flex shrink-0 flex-col gap-2 border-0 border-t border-solid border-border p-4"
		>
			<Textarea
				aria-label="Describe the change"
				placeholder="Describe a change to this template…"
				rows={3}
				disabled={takesNoPrompts}
				value={prompt}
				onChange={(event) => setPrompt(event.target.value)}
			/>
			<div className="flex justify-end">
				<Button type="submit" size="sm" disabled={!canSend}>
					<Spinner loading={isSending}>
						<SendIcon />
					</Spinner>
					Send
				</Button>
			</div>
			{Boolean(sendError) && (
				<p role="alert" className="m-0 text-sm text-content-destructive">
					{getErrorMessage(sendError, "The prompt could not be sent.")}
				</p>
			)}
			<NoPromptsNote
				templateLink={templateLink}
				isPublished={isPublished}
				isWritingTurnedOff={isWritingTurnedOff}
			/>
		</form>
	);
};

type NoPromptsNoteProps = Pick<
	ChatPanelProps,
	"templateLink" | "isPublished" | "isWritingTurnedOff"
>;

/** Why the prompt box is off, and what the user can do instead. */
const NoPromptsNote: React.FC<NoPromptsNoteProps> = ({
	templateLink,
	isPublished,
	isWritingTurnedOff,
}) => {
	if (isPublished) {
		return (
			<p className="m-0 text-sm text-content-secondary">
				This session is finished.
				{/* A new session cannot start while the feature is turned off. */}
				{!isWritingTurnedOff && (
					<>
						{" "}
						<Link asChild>
							<RouterLink to={`${templateLink}/ai-edit`}>
								Start a new session
							</RouterLink>
						</Link>{" "}
						to make more changes.
					</>
				)}
			</p>
		);
	}
	if (isWritingTurnedOff) {
		return (
			<p className="m-0 text-sm text-content-secondary">
				AI template writing is turned off. You can still check and publish this
				draft.
			</p>
		);
	}
	return null;
};

type SessionStatusProps = Pick<ChatPanelProps, "isBusy" | "checkProgress"> & {
	/** The notice to show when the chat stopped with an error. */
	stopped: React.ReactNode;
};

type ChatStoppedProps = {
	chatError: ChatFailure;
	hasProposal: boolean;
};

const ChatStopped: React.FC<ChatStoppedProps> = ({
	chatError,
	hasProposal,
}) => (
	<Alert severity="error">
		<AlertTitle>The model stopped before it finished</AlertTitle>
		<AlertDescription>
			<span className="block">{chatError.message}</span>
			{chatError.detail && <span className="block">{chatError.detail}</span>}
			<span className="block">
				{hasProposal
					? "The change it made before it stopped is kept. It has not passed a check. You can accept or reject it, or send another prompt."
					: "No change was lost. You can send another prompt."}
			</span>
		</AlertDescription>
	</Alert>
);

const SessionStatus: React.FC<SessionStatusProps> = ({
	isBusy,
	checkProgress,
	stopped,
}) => {
	if (stopped) {
		return stopped;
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
