import type { FormikContextType } from "formik";
import { Alert, AlertDescription } from "#/components/Alert/Alert";
import { FormField } from "#/components/FormField/FormField";
import {
	InputGroup,
	InputGroupAddon,
	InputGroupInput,
} from "#/components/InputGroup/InputGroup";
import { Link } from "#/components/Link/Link";
import { docs } from "#/utils/docs";
import { getFormHelpers } from "#/utils/formUtils";
import { priceFields } from "../ModelPage/modelPricing";
import {
	type CreateModelFormValues,
	countUnpricedFields,
} from "./createModelFormLogic";

/** The organization's price for the model, in USD per million tokens. */
export const OrgPriceFields: React.FC<{
	form: FormikContextType<CreateModelFormValues>;
	disabled: boolean;
}> = ({ form, disabled }) => {
	const getFieldHelpers = getFormHelpers(form);
	const unpriced = countUnpricedFields(form.values.prices);

	return (
		<section className="flex flex-col gap-3">
			<div>
				<h3 className="m-0 text-sm font-medium text-content-primary">
					Cost estimate
				</h3>
				<p className="m-0 text-xs text-content-secondary">
					Add prices to estimate costs for this model.{" "}
					<Link
						href={docs(
							"/ai-governance/ai-gateway/cost-controls#configure-model-prices",
						)}
						size="sm"
						target="_blank"
						rel="noreferrer"
					>
						View docs
					</Link>
				</p>
			</div>
			<div className="grid grid-cols-2 gap-4 md:grid-cols-4">
				{priceFields.map(([label, key]) => {
					const field = getFieldHelpers(`prices.${key}`);
					return (
						<FormField
							key={key}
							field={field}
							label={label}
							description="USD per 1M tokens"
							descriptionPosition="below"
							control={(controlProps) => (
								<InputGroup>
									<InputGroupAddon align="inline-start">$</InputGroupAddon>
									<InputGroupInput
										{...controlProps}
										name={field.name}
										value={field.value}
										onChange={field.onChange}
										onBlur={field.onBlur}
										inputMode="decimal"
										placeholder="Not set"
										disabled={disabled}
									/>
								</InputGroup>
							)}
						/>
					);
				})}
			</div>
			{unpriced > 0 && (
				<Alert severity="warning">
					<AlertDescription>
						{unpriced === 1 ? "1 field" : `${unpriced} fields`} will be
						unpriced. Leave all blank to use the site-wide price.
					</AlertDescription>
				</Alert>
			)}
		</section>
	);
};
