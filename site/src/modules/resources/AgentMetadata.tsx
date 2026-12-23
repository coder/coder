import { cn } from "cn";
import dayjs from "dayjs";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { browserStreams } from "#/api/api";
import type {
	WorkspaceAgent,
	WorkspaceAgentMetadata,
} from "#/api/typesGenerated";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { createStreamNotice } from "#/utils/streamNotice";

type ItemStatus = "stale" | "valid" | "loading";

type AgentMetadataViewProps = {
	metadata: WorkspaceAgentMetadata[];
};

export const AgentMetadataView: React.FC<AgentMetadataViewProps> = ({
	metadata,
}) => {
	if (metadata.length === 0) {
		return null;
	}
	return (
		<section className="flex items-baseline flex-wrap gap-8 gap-y-4">
			{metadata.map((m) => (
				<MetadataItem key={m.description.key} item={m} />
			))}
		</section>
	);
};

type AgentMetadataProps = {
	agent: WorkspaceAgent;
	initialMetadata?: WorkspaceAgentMetadata[];
};

export const AgentMetadata: React.FC<AgentMetadataProps> = ({
	agent,
	initialMetadata,
}) => {
	const [activeMetadata, setActiveMetadata] = useState(initialMetadata);
	const [current, setCurrent] = useState(true);
	useEffect(() => {
		// Stories and tests pass fixed readings instead of opening a stream.
		if (initialMetadata !== undefined) {
			return;
		}
		const notice = createStreamNotice(
			`Live metadata for "${agent.name}" is unavailable.`,
		);
		return browserStreams.watchAgentMetadata(agent.id, {
			onStateChange(state) {
				notice.onStateChange(state);
				if (state !== "open") setCurrent(false);
				// A new agent's subscription must not show the old agent's readings.
				if (state === "disposed") setActiveMetadata(undefined);
			},
			onMessage(metadata) {
				notice.clear();
				setActiveMetadata(metadata);
				setCurrent(true);
			},
			onError: (error) =>
				notice.showError(error, "Unable to load agent metadata."),
		}).dispose;
	}, [agent.id, agent.name, initialMetadata]);

	if (activeMetadata === undefined) {
		return (
			<section className="flex items-baseline flex-wrap gap-8 gap-y-4">
				<AgentMetadataSkeleton />
			</section>
		);
	}

	return (
		<AgentMetadataView
			metadata={current ? activeMetadata : activeMetadata.map(markStale)}
		/>
	);
};

/** While the stream is down, an infinite age makes MetadataItem show readings as stale. */
const markStale = (item: WorkspaceAgentMetadata): WorkspaceAgentMetadata => ({
	...item,
	result: { ...item.result, age: Number.POSITIVE_INFINITY },
});

const AgentMetadataSkeleton: React.FC = () => {
	return (
		<div className="flex items-baseline gap-12">
			<div className="leading-relaxed flex flex-col overflow-visible shrink-0">
				<Skeleton width={40} height={6} variant="text" />
				<Skeleton width={65} height={8} variant="text" />
			</div>

			<div className="leading-relaxed flex flex-col overflow-visible shrink-0">
				<Skeleton width={40} height={6} variant="text" />
				<Skeleton width={65} height={8} variant="text" />
			</div>

			<div className="leading-relaxed flex flex-col overflow-visible shrink-0">
				<Skeleton width={40} height={6} variant="text" />
				<Skeleton width={65} height={8} variant="text" />
			</div>
		</div>
	);
};

type MetadataItemProps = {
	item: WorkspaceAgentMetadata;
};

const MetadataItem: React.FC<MetadataItemProps> = ({ item }) => {
	const staleThreshold = Math.max(
		item.description.interval + item.description.timeout * 2,
		// In case there is intense backpressure, we give a little bit of slack.
		5,
	);

	const status: ItemStatus = (() => {
		const year = dayjs(item.result.collected_at).year();
		if (year <= 1970 || Number.isNaN(year)) {
			return "loading";
		}
		// There is a special circumstance for metadata with `interval: 0`. It is
		// expected that they run once and never again, so never display them as
		// stale.
		if (item.result.age > staleThreshold && item.description.interval > 0) {
			return "stale";
		}
		return "valid";
	})();

	// Stale data is as good as no data. Plus, we want to build confidence in our
	// users that what's shown is real. If times aren't correctly synced this
	// could be buggy. But, how common is that anyways?
	const value =
		status === "loading" ? (
			<Skeleton width={65} height={12} variant="text" className="mt-1.5" />
		) : status === "stale" ? (
			<Tooltip>
				<TooltipTrigger asChild>
					<StaticWidth className="truncate max-w-64 text-sm text-content-disabled cursor-pointer">
						{item.result.value}
					</StaticWidth>
				</TooltipTrigger>
				<TooltipContent side="bottom">
					This data is stale and no longer up to date
				</TooltipContent>
			</Tooltip>
		) : (
			<StaticWidth
				className={cn(
					"truncate max-w-64 text-sm text-content-success",
					item.result.error.length > 0 && "text-content-destructive",
				)}
			>
				{item.result.value}
			</StaticWidth>
		);

	return (
		<div className="leading-relaxed flex flex-col overflow-visible shrink-0">
			<div className="text-content-secondary truncate text-[13px]">
				{item.description.display_name}
			</div>
			<div>{value}</div>
		</div>
	);
};

const StaticWidth: React.FC<Omit<React.ComponentProps<"div">, "ref">> = ({
	children,
	...attrs
}) => {
	const ref = useRef<HTMLDivElement>(null);

	useLayoutEffect(() => {
		// Ignore this in storybook
		if (!ref.current || process.env.STORYBOOK === "true") {
			return;
		}

		// A min width keeps values from jittering as they change while still
		// letting user text spacing overrides widen the text.
		ref.current.style.minWidth = `${ref.current.getBoundingClientRect().width}px`;
	}, [children]);

	return (
		<div ref={ref} {...attrs}>
			{children}
		</div>
	);
};
