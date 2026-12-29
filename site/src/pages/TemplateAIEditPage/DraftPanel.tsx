import { Link as RouterLink } from "react-router";
import type { TemplateDraft } from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { Spinner } from "#/components/Spinner/Spinner";
import type { CheckSummary } from "./sessionFiles";

type DraftPanelProps = {
	draft: TemplateDraft;
	/** The one check the page reports. It can differ from draft.last_check. */
	check: CheckSummary;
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
	check,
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

	const isChecking = check.state === "running";
	const filesCanChange = isBusy || draft.has_proposal;
	const canCheck =
		!filesCanChange && !isChecking && !isStartingCheck && !draft.files_checked;
	const canPublish = draft.files_checked && !filesCanChange;

	return (
		<div className="flex flex-col gap-3 rounded-md border border-solid border-border p-3">
			<div role="status" className="text-sm text-content-secondary">
				<DraftState draft={draft} check={check} isBusy={isBusy} />
			</div>
			<div className="flex items-center gap-2">
				<Button variant="outline" onClick={onCheck} disabled={!canCheck}>
					{/* The model checks its own proposal. The user did not ask for
					    that check, so the button does not spin for it. */}
					<Spinner
						loading={isStartingCheck || (isChecking && !draft.has_proposal)}
					/>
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

type DraftStateProps = Pick<DraftPanelProps, "draft" | "check" | "isBusy">;

const DraftState: React.FC<DraftStateProps> = ({ draft, check, isBusy }) => {
	if (draft.has_proposal) {
		return check.state === "running" ? (
			<>Checking the proposed change.</>
		) : (
			<>Accept or reject the proposed change before you publish.</>
		);
	}
	if (check.state === "running") {
		return <>Checking the accepted files.</>;
	}
	if (isBusy) {
		return (
			<>The model is working. You can check and publish when it is done.</>
		);
	}
	if (draft.files_checked) {
		return <>The accepted files passed a check and can be published.</>;
	}
	if (check.state === "failed") {
		return (
			<span className="text-content-destructive">
				The last check failed: {check.error || "Unknown error"}
			</span>
		);
	}
	return <>The accepted files need a passing check before you can publish.</>;
};
