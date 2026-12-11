import { InfoIcon } from "lucide-react";
import { hasError, isApiValidationError } from "#/api/errors";
import type { AIBridgeSession } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import {
	PaginationContainer,
	type PaginationResult,
} from "#/components/PaginationWidget/PaginationContainer";
import {
	Table,
	TableBody,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TableLoader } from "#/components/TableLoader/TableLoader";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useSkipLinkTarget } from "#/modules/dashboard/SkipLinkTarget";
import { PremiumPaywallAIGovernance } from "#/modules/paywall/PremiumPaywallAIGovernance";
import { DATE_FORMAT, formatDateTime } from "#/utils/time";
import { AIBridgeSetupAlert } from "../AIBridgeSetupAlert";
import { ListSessionsFilter } from "./ListSessionsFilter";
import { ListSessionsRow } from "./ListSessionsRow";

type ListSessionsPageViewProps = {
	isLoading: boolean;
	isFetching: boolean;
	isPlaceholderData: boolean;
	isAISessionsEntitled: boolean;
	isAISessionsEnabled: boolean;
	sessions?: readonly AIBridgeSession[];
	sessionsQuery: PaginationResult;
	filterProps: React.ComponentProps<typeof ListSessionsFilter>;
	onSessionRowClick?: (sessionId: string) => void;
};

const ThreadTooltip: React.FC<React.PropsWithChildren> = ({ children }) => (
	<Tooltip>
		<TooltipTrigger asChild>
			<button
				type="button"
				aria-label="About threads"
				className="m-0 flex items-center bg-transparent p-0 text-inherit rounded-sm focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
			>
				{children}
			</button>
		</TooltipTrigger>
		<TooltipContent
			side="top"
			align="end"
			className="max-w-xs text-sm font-normal"
		>
			A thread is a multi-part interaction between human and agent involving an
			initial human prompt and a subsequent agentic loop.
		</TooltipContent>
	</Tooltip>
);

export const ListSessionsPageView: React.FC<ListSessionsPageViewProps> = ({
	isLoading,
	isFetching,
	isPlaceholderData,
	isAISessionsEntitled,
	isAISessionsEnabled,
	sessions,
	sessionsQuery,
	filterProps,
	onSessionRowClick,
}) => {
	const skipLinkTargetRef = useSkipLinkTarget();

	if (!isAISessionsEntitled) {
		return (
			<PremiumPaywallAIGovernance
				variant="sessions"
				source="aibridge_sessions"
			/>
		);
	}

	if (!isAISessionsEnabled) {
		return <AIBridgeSetupAlert />;
	}

	const utcOffset = formatDateTime(new Date(), DATE_FORMAT.UTC_OFFSET);

	return (
		<>
			<div className="mb-4 flex flex-col gap-4">
				{hasError(filterProps.error) &&
					!isApiValidationError(filterProps.error) && (
						<ErrorAlert error={filterProps.error} />
					)}
				<ListSessionsFilter {...filterProps} />
			</div>

			<PaginationContainer
				query={sessionsQuery}
				paginationUnitLabel={{ singular: "session", plural: "sessions" }}
			>
				<Table
					aria-label="Sessions"
					ref={skipLinkTargetRef}
					tabIndex={-1}
					className="text-sm font-normal focus:outline-hidden"
					aria-busy={isFetching}
				>
					<TableHeader>
						<TableRow>
							<TableHead className="text-nowrap">Last prompt</TableHead>
							<TableHead className="text-nowrap">User</TableHead>
							<TableHead className="text-nowrap">Provider</TableHead>
							<TableHead className="text-nowrap">Client</TableHead>
							<TableHead className="text-nowrap">In/Out tokens</TableHead>
							<TableHead className="text-nowrap">Network</TableHead>
							<TableHead>
								<div className="flex items-center flex-nowrap gap-1">
									Threads
									<ThreadTooltip>
										<InfoIcon className="size-icon-xs" />
									</ThreadTooltip>
								</div>
							</TableHead>
							<TableHead>
								<div className="flex items-center flex-nowrap gap-1">
									Last active
									<Tooltip>
										<TooltipTrigger asChild>
											<button
												type="button"
												aria-label="About last active time"
												className="m-0 flex items-center bg-transparent p-0 text-inherit rounded-sm focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
											>
												<InfoIcon className="size-icon-xs" />
											</button>
										</TooltipTrigger>
										<TooltipContent
											side="top"
											align="end"
											className="max-w-60 text-sm font-normal"
										>
											Times are shown in your local timezone{" "}
											<span className="whitespace-nowrap">
												(UTC{utcOffset}).
											</span>
										</TooltipContent>
									</Tooltip>
								</div>
							</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{isLoading || isPlaceholderData ? (
							<TableLoader />
						) : sessions?.length === 0 ? (
							<TableEmpty message="No session logs available" />
						) : (
							sessions?.map((session) => (
								<ListSessionsRow
									session={session}
									key={session.id}
									onClick={() => onSessionRowClick?.(session.id)}
								/>
							))
						)}
					</TableBody>
				</Table>
			</PaginationContainer>
		</>
	);
};
