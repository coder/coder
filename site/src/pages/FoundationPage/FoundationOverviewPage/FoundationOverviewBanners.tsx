import { Link as RouterLink } from "react-router";
import type { FoundationBuild, FoundationVersion } from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { BannerText } from "#/modules/foundations/BannerText";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { foundationBuildStatusText } from "#/modules/foundations/foundationBuildStatus";
import { foundationVersionLabel } from "#/modules/foundations/foundationVersions";
import type { QueryRead } from "#/modules/foundations/queryRead";
import type {
	OverviewBanner,
	UnappliedVersionPlanState,
	UnappliedVersionReason,
} from "./overview";
import { UnappliedVersionPlan } from "./UnappliedVersionPlan";

type FoundationOverviewBannersProps = {
	banners: readonly OverviewBanner[];
	getBuildLink: (build: FoundationBuild) => string;
	latestVersion: QueryRead<FoundationVersion>;
	inProgressBuild: QueryRead<FoundationBuild>;
	planState: UnappliedVersionPlanState;
	now: Date;
};

/** The banners at the top of the Overview, one alert each. */
export const FoundationOverviewBanners: React.FC<
	FoundationOverviewBannersProps
> = ({ banners, ...props }) => {
	return (
		<>
			{banners.map((banner) => (
				<OverviewBannerAlert key={banner.type} banner={banner} {...props} />
			))}
		</>
	);
};

type OverviewBannerAlertProps = Omit<
	FoundationOverviewBannersProps,
	"banners"
> & {
	banner: OverviewBanner;
};

const OverviewBannerAlert: React.FC<OverviewBannerAlertProps> = ({
	banner,
	getBuildLink,
	latestVersion,
	inProgressBuild,
	planState,
	now,
}) => {
	switch (banner.type) {
		case "failed":
			return (
				<Alert severity="error" prominent>
					<BannerText title="The newest apply or destroy failed.">
						A new plan and apply clear this status.
					</BannerText>
					{banner.stateMayBeIncomplete && <StateNote />}
				</Alert>
			);
		case "stateNotStored":
			return (
				<Alert severity="error" prominent>
					<BannerText title="No plan can run until a state is pushed." />
					<StateNote />
				</Alert>
			);
		case "inProgress":
			return (
				<Alert
					role="note"
					actions={
						inProgressBuild.data && (
							<Button asChild variant="outline" size="sm">
								<RouterLink to={getBuildLink(inProgressBuild.data)}>
									View {foundationBuildName(inProgressBuild.data)}
								</RouterLink>
							</Button>
						)
					}
				>
					<BannerText
						title={
							inProgressBuild.data
								? `${foundationBuildName(inProgressBuild.data)} is in progress.`
								: "An apply or destroy is in progress."
						}
					>
						<InProgressStatus build={inProgressBuild} now={now} />
					</BannerText>
				</Alert>
			);
		case "unappliedVersion":
			return (
				<Alert role="note">
					<BannerText
						title={
							<UnappliedVersionTitle
								reason={banner.reason}
								latestVersion={latestVersion}
							/>
						}
					>
						<UnappliedVersionPlan
							getBuildLink={getBuildLink}
							reason={banner.reason}
							state={planState}
							now={now}
						/>
					</BannerText>
				</Alert>
			);
		case "destroyProtectionOff":
			return (
				<Alert severity="warning">
					<BannerText title="Destroy protection is off.">
						A destroy and a delete can run while workspaces depend on this
						foundation.
					</BannerText>
				</Alert>
			);
		case "noVersion":
			return (
				<Alert>
					<BannerText title="This foundation has no version yet." />
				</Alert>
			);
	}
};

const StateNote: React.FC = () => {
	return (
		<p className="m-0 mt-2 text-content-secondary">
			The newest apply or destroy left no state, or its Terraform was killed. If
			Terraform created resources that the state lacks, import them and push the
			state before the next apply.
		</p>
	);
};

type InProgressStatusProps = {
	build: QueryRead<FoundationBuild>;
	now: Date;
};

const InProgressStatus: React.FC<InProgressStatusProps> = ({ build, now }) => {
	if (build.data) {
		return foundationBuildStatusText(build.data, now);
	}
	if (build.error) {
		return "Status unknown.";
	}
	return <Skeleton variant="text" width={200} />;
};

type UnappliedVersionTitleProps = {
	reason: UnappliedVersionReason;
	latestVersion: QueryRead<FoundationVersion>;
};

const UnappliedVersionTitle: React.FC<UnappliedVersionTitleProps> = ({
	reason,
	latestVersion,
}) => {
	if (reason === "noApply") {
		return "No apply is in effect. Workspace starts get no outputs.";
	}
	if (latestVersion.data) {
		const label = foundationVersionLabel(latestVersion.data);
		return reason === "neverApplied"
			? `Version ${label} hasn't been applied.`
			: `Version ${label} is not the applied version.`;
	}
	if (latestVersion.error) {
		return reason === "neverApplied"
			? "The latest version hasn't been applied."
			: "The latest version is not the applied version.";
	}
	return <Skeleton variant="text" width={240} />;
};
