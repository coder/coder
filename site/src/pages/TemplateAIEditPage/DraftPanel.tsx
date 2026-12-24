import { Link as RouterLink } from "react-router";
import type { TemplateDraft } from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { Spinner } from "#/components/Spinner/Spinner";

type DraftPanelProps = {
	draft: TemplateDraft;
	templateLink: string;
	/** A turn is running, so the files may still change. */
	isBusy: boolean;
	isStartingCheck: boolean;
	onCheck: () => void;
	onOpenPublish: () => void;
	/** Lets the page return focus here when the publish dialog closes. */
	publishButtonRef: React.Ref<HTMLButtonElement>;
};

/** Says whether the draft can be published, and offers the check and publish actions. */
export const DraftPanel: React.FC<DraftPanelProps> = ({
	draft,
	templateLink,
	isBusy,
	isStartingCheck,
	onCheck,
	onOpenPublish,
	publishButtonRef,
}) => {
	if (draft.published_version_id !== undefined) {
		return (
			<Alert severity="success">
				<AlertTitle>Published</AlertTitle>
				<AlertDescription>
					This draft is now a version of the template.{" "}
					<Link asChild>
						<RouterLink to={`${templateLink}/versions`}>
							View versions
						</RouterLink>
					</Link>
				</AlertDescription>
			</Alert>
		);
	}

	const isChecking = draft.last_check?.status === "running";
	const filesCanChange = isBusy || draft.has_proposal;
	const canCheck =
		!filesCanChange && !isChecking && !isStartingCheck && !draft.files_checked;
	const canPublish = draft.files_checked && !filesCanChange;

	return (
		<div className="flex flex-col gap-3 rounded-md border border-solid border-border p-3">
			<div role="status" className="text-sm text-content-secondary">
				<DraftState draft={draft} isChecking={isChecking} />
			</div>
			<div className="flex items-center gap-2">
				<Button variant="outline" onClick={onCheck} disabled={!canCheck}>
					<Spinner loading={isStartingCheck || isChecking} />
					Check files
				</Button>
				<Button
					ref={publishButtonRef}
					onClick={onOpenPublish}
					disabled={!canPublish}
				>
					Publish
				</Button>
			</div>
		</div>
	);
};

type DraftStateProps = {
	draft: TemplateDraft;
	isChecking: boolean;
};

const DraftState: React.FC<DraftStateProps> = ({ draft, isChecking }) => {
	if (isChecking) {
		return <>Checking the accepted files.</>;
	}
	if (draft.has_proposal) {
		return <>Accept or reject the proposed changes before you publish.</>;
	}
	if (draft.files_checked) {
		return <>The accepted files passed a check and can be published.</>;
	}
	if (draft.last_check?.status === "failed") {
		return (
			<span className="text-content-destructive">
				The last check failed: {draft.last_check.error || "Unknown error"}
			</span>
		);
	}
	return <>The accepted files need a passing check before you can publish.</>;
};
