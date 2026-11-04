import type { WorkspaceBuild } from "#/api/typesGenerated";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { shortSnapshotId } from "#/modules/foundations/outputs";
import { useOpenerFocusReturn } from "#/modules/foundations/useOpenerFocusReturn";

type RetryWithCurrentFoundationDialogProps = {
	/** The failed stop or delete to retry. */
	build: WorkspaceBuild;
	open: boolean;
	onClose: () => void;
	onConfirm: () => void;
};

/**
 * Confirms retrying a failed stop or delete with the template's current
 * foundation snapshot, explaining when that is the right fix.
 */
export const RetryWithCurrentFoundationDialog: React.FC<
	RetryWithCurrentFoundationDialogProps
> = ({ build, open, onClose, onConfirm }) => {
	const focusReturn = useOpenerFocusReturn();
	const foundationName = build.foundation?.name ?? "its foundation";

	return (
		<ConfirmDialog
			{...focusReturn}
			open={open}
			onClose={onClose}
			onConfirm={onConfirm}
			hideCancel={false}
			title="Retry with current foundation outputs?"
			confirmText="Retry"
			description={
				<>
					<p>
						The failed {build.transition} used the outputs of {foundationName}{" "}
						that this workspace&apos;s resources were built with
						{build.foundation &&
							` (snapshot ${shortSnapshotId(build.foundation.snapshot_id)})`}
						. The retry uses the outputs that the template&apos;s foundation
						publishes now instead, which come from another foundation if the
						template switched, and are empty if it was detached.
					</p>
					<p>
						Use it when the old outputs are stale, for example because the
						foundation rotated a credential or endpoint that the template reads.
						If the current outputs no longer reach this workspace&apos;s
						resources, the retry can fail again or leave them behind.
					</p>
				</>
			}
		/>
	);
};
