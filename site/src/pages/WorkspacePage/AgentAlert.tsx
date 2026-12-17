import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import type { AgentAlertDocsLink } from "#/modules/workspaces/health";
import { docs } from "#/utils/docs";

type AgentAlertProps = {
	title: string;
	detail: React.ReactNode;
	severity: "info" | "warning";
	prominent: boolean;
	troubleshootingURL?: string;
	secondaryDocsLink?: AgentAlertDocsLink;
};

export const AgentAlert: React.FC<AgentAlertProps> = ({
	title,
	detail,
	severity,
	prominent,
	troubleshootingURL,
	secondaryDocsLink,
}) => {
	return (
		<Alert
			severity={severity}
			prominent={prominent}
			actions={
				troubleshootingURL || secondaryDocsLink ? (
					<div className="flex flex-wrap items-center gap-2">
						{troubleshootingURL && (
							<Button size="sm" asChild>
								<a href={troubleshootingURL} target="_blank" rel="noreferrer">
									View docs to troubleshoot
								</a>
							</Button>
						)}
						{secondaryDocsLink && (
							<Button size="sm" variant="outline" asChild>
								<a
									href={docs(secondaryDocsLink.path)}
									target="_blank"
									rel="noreferrer"
								>
									{secondaryDocsLink.label}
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
