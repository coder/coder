import type { Foundation, FoundationStatus } from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";

/**
 * Output values and Terraform types, such as `["list","string"]`, are JSON.
 * Strings read best unquoted.
 */
const formatOutputValue = (value: unknown): string => {
	if (typeof value === "string") {
		return value;
	}
	return JSON.stringify(value) ?? "null";
};

const emptyOutputsDescription = (status: FoundationStatus): string => {
	switch (status) {
		case "never_applied":
			return "Outputs appear after the first successful Apply.";
		case "destroyed":
			return "The foundation was destroyed, so it publishes no outputs.";
		default:
			return "The last successful Apply published no outputs.";
	}
};

type FoundationOutputsTableProps = {
	foundation: Foundation;
};

/**
 * Lists a foundation's published outputs. The API omits sensitive values, so
 * they show a fixed mask.
 */
export const FoundationOutputsTable: React.FC<FoundationOutputsTableProps> = ({
	foundation,
}) => {
	return (
		<Table aria-label="Outputs">
			<TableHeader>
				<TableRow>
					<TableHead className="w-1/4">Name</TableHead>
					<TableHead className="w-1/4">Type</TableHead>
					<TableHead>Value</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody>
				{foundation.outputs.length === 0 ? (
					<TableEmpty
						isCompact
						message="No outputs"
						description={emptyOutputsDescription(foundation.status)}
					/>
				) : (
					foundation.outputs.map((output) => (
						<TableRow key={output.name}>
							<TableCell className="font-mono text-content-primary">
								{output.name}
							</TableCell>
							<TableCell className="font-mono">
								{formatOutputValue(output.type)}
							</TableCell>
							<TableCell className="font-mono break-all text-content-primary">
								{output.sensitive ? (
									<span className="flex items-center gap-2">
										<span>********</span>
										<Badge size="sm">Sensitive</Badge>
									</span>
								) : (
									formatOutputValue(output.value)
								)}
							</TableCell>
						</TableRow>
					))
				)}
			</TableBody>
		</Table>
	);
};
