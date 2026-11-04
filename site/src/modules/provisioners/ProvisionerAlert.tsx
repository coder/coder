import { cn } from "cn";
import {
	Alert,
	type AlertColor,
	AlertDescription,
	type AlertProps,
	AlertTitle,
} from "#/components/Alert/Alert";
import { ProvisionerTag } from "#/modules/provisioners/ProvisionerTag";

export enum AlertVariant {
	// Alerts are usually styled with a full rounded border and meant to use as a visually distinct element of the page.
	// The Standalone variant conforms to this styling.
	Standalone = "Standalone",
	// We show these same alerts in environments such as log drawers where we stream the logs from builds.
	// In this case the full border is incongruent with the surroundings of the component.
	// The Inline variant replaces the full rounded border with a left border and a divider so that it complements the surroundings.
	Inline = "Inline",
}

type ProvisionerAlertProps = {
	title: string;
	detail: string;
	severity: AlertColor;
	tags: Record<string, string>;
	variant?: AlertVariant;
};

const severityBorderColors: Record<AlertColor, string> = {
	info: "border-l-highlight-sky",
	success: "border-l-content-success",
	warning: "border-l-content-warning",
	error: "border-l-content-destructive",
};

const getAlertClassName = (variant: AlertVariant, severity: AlertColor) => {
	if (variant === AlertVariant.Inline) {
		return cn(
			"rounded-none border-0 border-b border-l-2 border-solid border-b-border",
			severityBorderColors[severity],
		);
	}
	return undefined;
};

type VariantAlertProps = AlertProps & {
	variant?: AlertVariant;
};

/**
 * An Alert drawn as a standalone box, or inline with a divider and a left
 * border in its severity's color.
 */
export const VariantAlert: React.FC<VariantAlertProps> = ({
	variant = AlertVariant.Standalone,
	severity = "info",
	className,
	...alertProps
}) => {
	return (
		<Alert
			severity={severity}
			className={cn(getAlertClassName(variant, severity), className)}
			{...alertProps}
		/>
	);
};

export const ProvisionerAlert: React.FC<ProvisionerAlertProps> = ({
	title,
	detail,
	severity,
	tags,
	variant = AlertVariant.Standalone,
}) => {
	return (
		<VariantAlert severity={severity} variant={variant}>
			<AlertTitle>{title}</AlertTitle>
			<AlertDescription>
				<div>{detail}</div>
				<div className="flex items-center gap-2 flex-wrap mt-2">
					{Object.entries(tags ?? {})
						.filter(([key]) => key !== "owner")
						.map(([key, value]) => (
							<ProvisionerTag key={key} tagName={key} tagValue={value} />
						))}
				</div>
			</AlertDescription>
		</VariantAlert>
	);
};
