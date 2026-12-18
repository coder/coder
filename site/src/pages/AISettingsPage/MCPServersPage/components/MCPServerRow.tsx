import { cn } from "cn";
import { ChevronRightIcon } from "lucide-react";
import { useNavigate } from "react-router";
import type * as TypesGen from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { TableCell, TableRow, TableRowLink } from "#/components/Table/Table";
import { useClickableTableRow } from "#/hooks/useClickableTableRow";
import { MCPServerIcon } from "#/modules/mcpServers/MCPServerIcon";
import { AUTH_TYPE_LABELS, AVAILABILITY_LABELS } from "./mcpServerFormLogic";

type MCPServerRowProps = {
	server: TypesGen.MCPServerConfig;
	/** Path of the server's edit page; omit when the user cannot open it. */
	to?: string;
};

export const MCPServerRow: React.FC<MCPServerRowProps> = ({ server, to }) => {
	const navigate = useNavigate();
	const clickableProps = useClickableTableRow({
		onClick: () => {
			if (to) {
				navigate(to);
			}
		},
	});
	const enabled = server.enabled;

	return (
		<TableRow {...(to ? clickableProps : {})}>
			<TableCell className="min-w-0 px-4 py-3">
				<div className="flex min-w-0 items-center gap-3">
					<MCPServerIcon
						iconUrl={server.icon_url}
						className={cn("size-10", !enabled && "opacity-50")}
					/>
					<span
						className={cn(
							"min-w-0 text-sm font-medium",
							!to && "truncate",
							enabled ? "text-content-primary" : "text-content-secondary",
						)}
					>
						{to ? (
							<TableRowLink to={to} className="block truncate">
								{server.display_name}
							</TableRowLink>
						) : (
							server.display_name
						)}
					</span>
					{!enabled && (
						<Badge variant="default" className="shrink-0">
							Disabled
						</Badge>
					)}
				</div>
			</TableCell>
			<TableCell
				className={cn("w-1/5 text-sm", !enabled && "text-content-disabled")}
			>
				{AUTH_TYPE_LABELS[server.auth_type] ?? server.auth_type}
			</TableCell>
			<TableCell
				className={cn("w-1/5 text-sm", !enabled && "text-content-disabled")}
			>
				{AVAILABILITY_LABELS[server.availability] ?? server.availability}
			</TableCell>
			<TableCell className="w-12">
				{to && (
					<ChevronRightIcon className="size-icon-sm text-content-secondary" />
				)}
			</TableCell>
		</TableRow>
	);
};
