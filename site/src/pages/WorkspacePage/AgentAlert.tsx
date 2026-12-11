import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { docs } from "#/utils/docs";

type AgentAlertProps = {
	title: string;
	detail: React.ReactNode;
	severity: "info" | "warning";
	prominent: boolean;
	troubleshootingURL?: string;
	showWorkspaceLogsLink?: boolean;
};

export const AgentAlert: React.FC<AgentAlertProps> = ({
	title,
	detail,
	severity,
	prominent,
	troubleshootingURL,
	showWorkspaceLogsLink,
}) => {
	return (
		<Alert
			severity={severity}
			prominent={prominent}
			actions={
				troubleshootingURL || showWorkspaceLogsLink ? (
					<div className="flex flex-wrap items-center gap-2">
						{troubleshootingURL && (
							<Button size="sm" asChild>
								<a href={troubleshootingURL} target="_blank" rel="noreferrer">
									View docs to troubleshoot
								</a>
							</Button>
						)}
						{showWorkspaceLogsLink && (
							<Button size="sm" variant="outline" asChild>
								<a
									href={docs("/admin/monitoring/logs#workspace-logs")}
									target="_blank"
									rel="noreferrer"
								>
									View workspace logs docs
								</a>
							</Button>
						)}
					</div>
				) : undefined
			}
		>
			<AlertTitle>{title}</AlertTitle>
			<AlertDescription>{detail}</AlertDescription>
		</Alert>
	);
};
