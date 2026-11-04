import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { CodeExample } from "#/components/CodeExample/CodeExample";

type NeedsReconciliationAlertProps = {
	reconcileCommand: string;
};

/**
 * Explains why Apply and Destroy are blocked for a foundation that needs
 * reconciliation, and how an operator reconciles it.
 */
export const NeedsReconciliationAlert: React.FC<
	NeedsReconciliationAlertProps
> = ({ reconcileCommand }) => {
	return (
		<Alert severity="error" prominent>
			<AlertTitle>This foundation needs reconciliation</AlertTitle>
			<AlertDescription>
				<p className="m-0">
					An Apply or Destroy was interrupted before Coder received the final
					Terraform state. Apply and Destroy are blocked until an operator
					reconciles the foundation, keeping the last known state or uploading a
					replacement.
				</p>
				<CodeExample code={reconcileCommand} secret={false} className="mt-3" />
			</AlertDescription>
		</Alert>
	);
};
