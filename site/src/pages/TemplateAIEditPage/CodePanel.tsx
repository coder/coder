import { CircleCheckIcon, CircleXIcon } from "lucide-react";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";
import { SyntaxHighlighter } from "#/components/SyntaxHighlighter/SyntaxHighlighter";
import { ErrorLines } from "./ChatPanel";
import {
	type CheckSummary,
	countChangedLines,
	type SessionFile,
} from "./sessionFiles";
import { MAX_FAILED_CHECKS } from "./templateSession";

type CodePanelProps = {
	file: SessionFile | undefined;
	/** How many files the waiting proposal changes. Zero when none waits. */
	changedFiles: number;
	check: CheckSummary;
	isBusy: boolean;
	isResolving: boolean;
	onAccept: () => void;
	onReject: () => void;
	/** What can be done with the accepted files, shown above the output. */
	children?: React.ReactNode;
};

/** The open file, the decision on the waiting proposal and the check output. */
export const CodePanel: React.FC<CodePanelProps> = ({
	file,
	changedFiles,
	check,
	isBusy,
	isResolving,
	onAccept,
	onReject,
	children,
}) => {
	return (
		<section
			aria-label="Template files"
			className="flex min-w-0 flex-1 flex-col overflow-hidden"
		>
			<FileHeader
				file={file}
				changedFiles={changedFiles}
				check={check}
				isBusy={isBusy}
				isResolving={isResolving}
				onAccept={onAccept}
				onReject={onReject}
			/>
			<div className="flex-1 overflow-auto">
				{file === undefined ? (
					<p className="m-0 p-4 text-sm text-content-secondary">
						No file opened
					</p>
				) : (
					<SyntaxHighlighter
						// A file with a change shows as a diff against the accepted
						// files, so the lines the model added stand out.
						key={file.path}
						filename={file.path}
						value={file.value}
						compareWith={file.change?.before}
						diffStyle="unified"
						diffAgainstEmpty
						className="min-h-full"
					/>
				)}
			</div>
			{children && (
				<div className="shrink-0 border-0 border-t border-solid border-border p-3">
					{children}
				</div>
			)}
			<CheckOutput check={check} />
		</section>
	);
};

const FileHeader: React.FC<CodePanelProps> = ({
	file,
	changedFiles,
	check,
	isBusy,
	isResolving,
	onAccept,
	onReject,
}) => {
	const hasProposal = changedFiles > 0;
	const checkFailed = check.state === "failed";
	const cannotDecide = isBusy || isResolving;

	return (
		<header className="flex min-h-10.5 shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-0 border-b border-solid border-border px-4 py-1.5 text-sm">
			<span className="font-mono text-content-primary">
				{file?.path ?? "No file"}
			</span>
			{file?.change !== undefined && <ChangeSummary change={file.change} />}

			{hasProposal && (
				<div className="ml-auto flex items-center gap-2">
					<span className="text-xs text-content-secondary">
						{decisionHint({ isBusy, checkFailed, changedFiles })}
					</span>
					<Button
						size="sm"
						variant="outline"
						onClick={onReject}
						disabled={cannotDecide}
					>
						Reject
					</Button>
					{/* The server refuses to accept files whose check failed, so
					    the button does not offer it. */}
					<Button
						size="sm"
						onClick={onAccept}
						disabled={cannotDecide || checkFailed}
					>
						Accept change
					</Button>
				</div>
			)}
		</header>
	);
};

const decisionHint = ({
	isBusy,
	checkFailed,
	changedFiles,
}: {
	isBusy: boolean;
	checkFailed: boolean;
	changedFiles: number;
}): string => {
	if (isBusy) {
		return "You can decide when the model is done.";
	}
	if (checkFailed) {
		return "The import check failed, so this change cannot be accepted. Reject it, or ask for a fix.";
	}
	return changedFiles === 1
		? "1 file changed"
		: `${changedFiles} files changed`;
};

const ChangeSummary: React.FC<{
	change: NonNullable<SessionFile["change"]>;
}> = ({ change }) => {
	const { added, removed } = countChangedLines(change);
	return (
		<span className="flex items-center gap-2 text-xs text-content-secondary">
			<Badge size="sm">{change.status}</Badge>
			changed by AI · +{added} −{removed}
		</span>
	);
};

const checkTitles: Record<CheckSummary["state"], string> = {
	none: "No import check has run on these files.",
	running: "Import check running",
	passed: "Import check passed",
	failed: "Import check failed",
	stopped: `Stopped after ${MAX_FAILED_CHECKS} failed import checks. The proposed change was discarded.`,
};

type CheckProps = {
	check: CheckSummary;
};

/** The state of the import check, for the top bar. */
export const CheckBadge: React.FC<CheckProps> = ({ check }) => {
	switch (check.state) {
		case "passed":
			return (
				<Badge variant="green">
					<CircleCheckIcon />
					{checkTitles.passed}
				</Badge>
			);
		case "failed":
		case "stopped":
			return (
				<Badge variant="destructive">
					<CircleXIcon />
					{checkTitles.failed}
				</Badge>
			);
		case "running":
			return (
				<Badge variant="info">
					<Spinner loading size="sm" />
					{checkTitles.running}
				</Badge>
			);
		default:
			return null;
	}
};

/**
 * The output of the import check. A failed check shows what Terraform said
 * is wrong, which is what the user needs to decide whether to ask for a fix.
 */
const CheckOutput: React.FC<CheckProps> = ({ check }) => {
	const failed = check.state === "failed" || check.state === "stopped";
	return (
		<section
			aria-label="Output"
			className="flex max-h-70 shrink-0 flex-col overflow-hidden border-0 border-t border-solid border-border"
		>
			<h2 className="m-0 border-0 border-b border-solid border-border p-3 text-[10px] font-medium uppercase tracking-[0.5px] text-content-primary">
				Output
			</h2>
			<div className="flex flex-col gap-2 overflow-y-auto p-4 text-sm">
				<p
					className={
						failed
							? "m-0 font-medium text-content-destructive"
							: "m-0 text-content-secondary"
					}
				>
					{checkTitles[check.state]}
				</p>
				{failed && check.error !== "" && (
					<p className="m-0 font-mono text-xs text-content-secondary">
						{check.error}
					</p>
				)}
				{failed && check.errorLogs.length > 0 && (
					<ErrorLines lines={check.errorLogs} />
				)}
			</div>
		</section>
	);
};
