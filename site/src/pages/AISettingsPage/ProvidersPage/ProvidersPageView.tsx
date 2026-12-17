import { useNavigate } from "react-router";
import type { AIProvider } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { DropdownMenuItem } from "#/components/DropdownMenu/DropdownMenu";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderDocsLink,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import {
	Table,
	TableBody,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TableLoader } from "#/components/TableLoader/TableLoader";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import { SelectProviderDropdown } from "#/pages/AISettingsPage/components/SelectProviderDropdown";
import { addableProviders } from "#/pages/AISettingsPage/ProvidersPage/components/addableProviderTypes";
import { ProviderRow } from "#/pages/AISettingsPage/ProvidersPage/components/ProviderRow";
import { docs } from "#/utils/docs";

type ProvidersPageViewProps = {
	isLoading: boolean;
	isFetching: boolean;
	error: unknown;
	providers: AIProvider[];
};

const AddProviderDropdown: React.FC<{ align?: "start" | "end" }> = ({
	align = "end",
}) => {
	const navigate = useNavigate();
	return (
		<SelectProviderDropdown label="Add provider" align={align}>
			{addableProviders.map((entry) => (
				<DropdownMenuItem
					key={entry.value}
					onSelect={() =>
						void navigate(
							`/ai/settings/providers/add?type=${encodeURIComponent(entry.value)}`,
						)
					}
				>
					<ProviderIcon provider={entry.value} />
					<span>{entry.label}</span>
				</DropdownMenuItem>
			))}
		</SelectProviderDropdown>
	);
};

const ProvidersPageView: React.FC<ProvidersPageViewProps> = ({
	isLoading,
	isFetching,
	error,
	providers,
}) => {
	const navigate = useNavigate();

	return (
		<div>
			<SettingsHeader actions={<AddProviderDropdown />}>
				<SettingsHeaderTitle>Providers</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Connect third-party services like OpenAI, Anthropic, or Amazon
					Bedrock. Providers configured here power Coder Agents, AI Gateway, and
					other capabilities such as APIs, CLI or IDEs that use LLMs. By
					default, users can supply their own keys for any provider.{" "}
					<SettingsHeaderDocsLink
						href={docs("/ai-governance/connect/setup#configure-providers")}
					/>
				</SettingsHeaderDescription>
			</SettingsHeader>
			{Boolean(error) && (
				<div className="mb-4">
					<ErrorAlert error={error} />
				</div>
			)}
			<Table
				className="table-fixed"
				aria-label="AI providers"
				aria-busy={isFetching}
			>
				<TableHeader>
					<TableRow>
						<TableHead className="w-1/3">Name</TableHead>
						<TableHead className="w-1/3">Base URL</TableHead>
						<TableHead>
							<span className="sr-only">Status</span>
						</TableHead>
						<TableHead className="w-12">
							<span className="sr-only">Open provider</span>
						</TableHead>
					</TableRow>
				</TableHeader>
				<TableBody size="lg">
					{isLoading ? (
						<TableLoader />
					) : providers.length === 0 ? (
						<TableEmpty
							message="No providers configured"
							cta={<AddProviderDropdown align="start" />}
						/>
					) : (
						providers.map((provider) => (
							<ProviderRow
								key={provider.name}
								provider={provider}
								onClick={() =>
									navigate(`/ai/settings/providers/${provider.name}`)
								}
							/>
						))
					)}
				</TableBody>
			</Table>
		</div>
	);
};

export default ProvidersPageView;
