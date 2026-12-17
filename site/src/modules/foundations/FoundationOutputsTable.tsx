import { LockIcon } from "lucide-react";
import type { FoundationOutput } from "#/api/typesGenerated";
import { Badge } from "#/components/Badge/Badge";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TableRowSkeleton } from "#/components/TableLoader/TableLoader";
import { formatOutputType, outputValueCell } from "./outputs";

type FoundationOutputsTableProps = {
	/** The outputs to list; undefined while they load. */
	outputs: readonly FoundationOutput[] | undefined;
	/** Shown in place of the rows when there are no outputs. */
	emptyMessage: string;
};

/** Lists outputs by name, type and value; a sensitive value is not shown. */
export const FoundationOutputsTable: React.FC<FoundationOutputsTableProps> = ({
	outputs,
	emptyMessage,
}) => {
	return (
		<Table aria-label="Outputs">
			<TableHeader>
				<TableRow>
					<TableHead className="w-2/5">Name</TableHead>
					<TableHead className="w-1/6">Type</TableHead>
					<TableHead>Value</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody>
				<OutputRows outputs={outputs} emptyMessage={emptyMessage} />
			</TableBody>
		</Table>
	);
};

const OutputRows: React.FC<FoundationOutputsTableProps> = ({
	outputs,
	emptyMessage,
}) => {
	if (!outputs) {
		return (
			<TableRowSkeleton>
				<TableCell colSpan={3}>
					<Skeleton variant="text" width={240} />
				</TableCell>
			</TableRowSkeleton>
		);
	}
	if (outputs.length === 0) {
		return <TableEmpty message={emptyMessage} isCompact />;
	}
	return outputs.map((output) => (
		<TableRow key={output.name}>
			<TableCell className="font-mono text-content-primary">
				{output.name}
			</TableCell>
			<TableCell>{formatOutputType(output.type)}</TableCell>
			<TableCell>
				<OutputValue output={output} />
			</TableCell>
		</TableRow>
	));
};

type OutputValueProps = {
	output: FoundationOutput;
};

const OutputValue: React.FC<OutputValueProps> = ({ output }) => {
	const cell = outputValueCell(output);
	if (cell.type === "sensitive") {
		return (
			<Badge>
				<LockIcon aria-hidden="true" />
				Sensitive
			</Badge>
		);
	}
	return <span className="font-mono break-all">{cell.text}</span>;
};
