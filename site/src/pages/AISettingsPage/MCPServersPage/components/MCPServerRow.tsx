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
	/** Path of the server's edit page; omitted when the user cannot open it. */
	link?: string;
};

export const MCPServerRow: React.FC<MCPServerRowProps> = ({ server, link }) => {
	const navigate = useNavigate();
	const clickableProps = useClickableTableRow({
		onClick: () => {
			if (link) {
				navigate(link);
			}
		},
	});
	const enabled = server.enabled;

	return (
		<TableRow {...(link ? clickableProps : {})}>
			<TableCell className="min-w-0 px-4 py-3">
				<div className="flex min-w-0 items-center gap-3">
					<MCPServerIcon
						iconUrl={server.icon_url}
						className={cn("size-10", !enabled && "opacity-50")}
					/>
					<span
						className={cn(
							"min-w-0 text-sm font-medium",
							!link && "truncate",
							enabled ? "text-content-primary" : "text-content-secondary",
						)}
					>
						{link ? (
							<TableRowLink to={link} className="block max-w-full truncate">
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
				{link && (
					<ChevronRightIcon className="size-icon-sm text-content-secondary" />
				)}
			</TableCell>
		</TableRow>
	);
};
