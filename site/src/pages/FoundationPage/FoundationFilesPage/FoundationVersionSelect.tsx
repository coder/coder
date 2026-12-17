import { useId } from "react";
import { useInfiniteQuery } from "react-query";
import { foundationVersions } from "#/api/queries/foundations";
import type { FoundationVersion } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Label } from "#/components/Label/Label";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
import { Spinner } from "#/components/Spinner/Spinner";
import { foundationVersionLabel } from "#/modules/foundations/foundationVersions";

type FoundationVersionSelectProps = {
	organizationName: string;
	foundationName: string;
	/** Listed even when it is not among the loaded pages of versions. */
	selected: FoundationVersion;
	disabled: boolean;
	onSelect: (versionName: string) => void;
};

/**
 * Picks the version the Files tab shows, from the foundation's versions,
 * newest first, a page at a time.
 */
export const FoundationVersionSelect: React.FC<
	FoundationVersionSelectProps
> = ({ organizationName, foundationName, selected, disabled, onSelect }) => {
	const id = useId();
	const versionsQuery = useInfiniteQuery(
		foundationVersions(organizationName, foundationName),
	);
	const versions = versionsQuery.data?.pages.flat() ?? [];
	const options = versions.some((version) => version.id === selected.id)
		? versions
		: [...versions, selected];

	return (
		<div className="flex items-center gap-3">
			<Label htmlFor={id}>Version</Label>
			<Select
				value={selected.name}
				onValueChange={onSelect}
				disabled={disabled}
			>
				<SelectTrigger id={id} className="w-72">
					<SelectValue />
				</SelectTrigger>
				<SelectContent>
					{options.map((version) => (
						<SelectItem key={version.id} value={version.name}>
							{foundationVersionLabel(version)}
						</SelectItem>
					))}
				</SelectContent>
			</Select>
			{versionsQuery.hasNextPage && (
				<Button
					variant="subtle"
					size="sm"
					disabled={disabled || versionsQuery.isFetchingNextPage}
					onClick={() => versionsQuery.fetchNextPage()}
				>
					<Spinner loading={versionsQuery.isFetchingNextPage} />
					Load more versions
				</Button>
			)}
		</div>
	);
};
