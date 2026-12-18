import { RotateCcwIcon } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";

type AgentAlertProps = {
	title: string;
	detail: React.ReactNode;
	severity: "info" | "warning";
	prominent: boolean;
	troubleshootingURL?: string;
	/** When set, Restart is the primary action and the docs link is secondary. */
	onRestart?: () => void;
};

export const AgentAlert: React.FC<AgentAlertProps> = ({
	title,
	detail,
	severity,
	prominent,
	troubleshootingURL,
	onRestart,
}) => {
	const hasActions = Boolean(onRestart || troubleshootingURL);

	return (
		<Alert
			severity={severity}
			prominent={prominent}
			actions={
				hasActions && (
					<>
						{onRestart && (
							<Button size="sm" onClick={onRestart}>
								<RotateCcwIcon />
								Restart
							</Button>
						)}
						{troubleshootingURL && (
							<Button
								size="sm"
								variant={onRestart ? "outline" : "default"}
								asChild
							>
								<a href={troubleshootingURL} target="_blank" rel="noreferrer">
									View docs to troubleshoot
								</a>
							</Button>
						)}
					</>
				)
			}
		>
			<AlertTitle>{title}</AlertTitle>
			<AlertDescription>{detail}</AlertDescription>
		</Alert>
	);
};
