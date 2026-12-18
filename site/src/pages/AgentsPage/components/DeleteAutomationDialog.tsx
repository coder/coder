import { useMutation, useQueryClient } from "react-query";
import { getErrorMessage, getErrorStatus } from "#/api/errors";
import {
	chatAutomationPermissionKey,
	deleteChatAutomation,
} from "#/api/queries/chatAutomations";
import type {
	AuthorizationResponse,
	ChatAutomation,
} from "#/api/typesGenerated";
import { DeleteDialog } from "#/components/Dialog/DeleteDialog/DeleteDialog";
import { toast } from "#/components/Toaster/toast";

type DeleteAutomationDialogProps = {
	automation: ChatAutomation | null;
	permissions: AuthorizationResponse | undefined;
	isOpen: boolean;
	onCancel: () => void;
	onDeleted: (automation: ChatAutomation) => void;
	onCloseAutoFocus: (event: Event) => void;
};

/** Confirms deletion by name and keeps the dialog open for retries. */
export const DeleteAutomationDialog: React.FC<DeleteAutomationDialogProps> = ({
	automation,
	permissions,
	isOpen,
	onCancel,
	onDeleted,
	onCloseAutoFocus,
}) => {
	const deletion = useMutation(deleteChatAutomation(useQueryClient()));
	const canDelete =
		automation &&
		permissions?.[chatAutomationPermissionKey(automation, "delete")];
	return (
		<DeleteDialog
			isOpen={isOpen && (Boolean(canDelete) || deletion.isPending)}
			onConfirm={() => {
				if (!canDelete) return;
				deletion.mutate(automation, {
					onSuccess: () => onDeleted(automation),
					onError: (error) => {
						if (getErrorStatus(error) === 404) {
							onDeleted(automation);
							return;
						}
						toast.error(getErrorMessage(error, "Failed to delete automation."));
					},
				});
			}}
			onCancel={() => {
				if (!deletion.isPending) onCancel();
			}}
			onCloseAutoFocus={(event) => {
				if (isOpen && !canDelete) onCancel();
				onCloseAutoFocus(event);
			}}
			entity="automation"
			name={automation?.name ?? ""}
			confirmLoading={deletion.isPending}
			info="Existing chats will be kept."
		/>
	);
};
