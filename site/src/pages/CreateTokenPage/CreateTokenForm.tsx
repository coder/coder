import dayjs from "dayjs";
import utc from "dayjs/plugin/utc";
import type { FormikContextType } from "formik";
import { useEffect, useId, useState } from "react";
import { useNavigate } from "react-router";
import { Button } from "#/components/Button/Button";
import { FormFields, FormFooter } from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { Input } from "#/components/Input/Input";
import { Label } from "#/components/Label/Label";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
import { Spinner } from "#/components/Spinner/Spinner";
import { getFormHelpers, onChangeTrimmed } from "#/utils/formUtils";
import {
	type CreateTokenData,
	customLifetimeDay,
	determineDefaultLtValue,
	filterByMaxTokenLifetime,
	NANO_DAY,
} from "./utils";

dayjs.extend(utc);

type CreateTokenFormProps = {
	form: FormikContextType<CreateTokenData>;
	maxTokenLifetime?: number;
	formError: unknown;
	setFormError: (arg0: unknown) => void;
	isCreating: boolean;
	creationFailed: boolean;
	now?: Date;
};

export const CreateTokenForm: React.FC<CreateTokenFormProps> = ({
	form,
	maxTokenLifetime,
	formError,
	setFormError,
	isCreating,
	creationFailed,
	now,
}) => {
	const navigate = useNavigate();
	const lifetimeId = useId();
	const expiresOnId = useId();
	const expirationDescriptionId = useId();

	const [expDays, setExpDays] = useState<number>(1);
	const [lifetimeDays, setLifetimeDays] = useState<number | string>(
		determineDefaultLtValue(maxTokenLifetime),
	);
	const currentTime = dayjs(now ?? new Date());

	// Formik keeps setFieldValue stable across renders, unlike `form` itself.
	const { setFieldValue } = form;
	useEffect(() => {
		if (lifetimeDays !== "custom") {
			void setFieldValue("lifetime", lifetimeDays);
		} else {
			void setFieldValue("lifetime", expDays);
		}
	}, [lifetimeDays, expDays, setFieldValue]);

	const getFieldHelpers = getFormHelpers<CreateTokenData>(form, formError);

	return (
		<form
			className="flex flex-col gap-6 rounded-lg border p-6"
			onSubmit={form.handleSubmit}
		>
			<FormFields>
				<FormField
					field={getFieldHelpers("name", {
						helperText: "What is this token for?",
					})}
					label="Name"
					required
					onChange={onChangeTrimmed(form, () => setFormError(undefined))}
				/>
				<div>
					<div className="flex flex-col gap-4 sm:flex-row">
						<div className="flex flex-col gap-2 flex-1">
							<Label htmlFor={lifetimeId}>
								Lifetime{" "}
								<span className="text-xs font-bold text-content-destructive">
									*
								</span>
							</Label>
							<Select
								value={String(lifetimeDays)}
								onValueChange={setLifetimeDays}
							>
								<SelectTrigger
									id={lifetimeId}
									aria-describedby={expirationDescriptionId}
									className="w-full"
								>
									<SelectValue />
								</SelectTrigger>
								<SelectContent>
									{filterByMaxTokenLifetime(maxTokenLifetime).map((lt) => (
										<SelectItem key={lt.label} value={String(lt.value)}>
											{lt.label}
										</SelectItem>
									))}
									{(!maxTokenLifetime || maxTokenLifetime >= NANO_DAY) && (
										<SelectItem value={String(customLifetimeDay.value)}>
											{customLifetimeDay.label}
										</SelectItem>
									)}
								</SelectContent>
							</Select>
						</div>

						{lifetimeDays === "custom" && (
							<div className="flex flex-col gap-2 flex-1">
								<Label htmlFor={expiresOnId}>
									Expires on{" "}
									<span className="text-xs font-bold text-content-destructive">
										*
									</span>
								</Label>
								<Input
									id={expiresOnId}
									aria-describedby={expirationDescriptionId}
									type="date"
									data-pixel="ignore"
									defaultValue={dayjs()
										.add(expDays, "day")
										.format("YYYY-MM-DD")}
									min={dayjs().add(1, "day").format("YYYY-MM-DD")}
									max={
										maxTokenLifetime
											? dayjs()
													.add(maxTokenLifetime / NANO_DAY, "day")
													.format("YYYY-MM-DD")
											: undefined
									}
									required
									onChange={(event) => {
										const lt = Math.ceil(
											dayjs(event.target.value).diff(dayjs(), "day", true),
										);
										setExpDays(lt);
									}}
								/>
							</div>
						)}
					</div>
					<p
						id={expirationDescriptionId}
						className="mt-2 mb-0 text-sm text-content-secondary"
					>
						{form.values.lifetime ? (
							<>
								The token will expire on{" "}
								<span data-pixel="ignore">
									{currentTime
										.add(form.values.lifetime * 24, "hours")
										.utc()
										.format(
											form.values.lifetime < 1
												? "MMMM DD, YYYY [at] HH:mm [UTC]"
												: "MMMM DD, YYYY",
										)}
								</span>
							</>
						) : (
							"Please set a token expiration."
						)}
					</p>
				</div>
			</FormFields>

			<FormFooter className="mt-0">
				<Button
					type="button"
					onClick={() => navigate("/settings/tokens")}
					variant="outline"
				>
					Cancel
				</Button>
				<Button type="submit" disabled={isCreating}>
					<Spinner loading={isCreating} />
					{creationFailed ? "Retry" : "Create token"}
				</Button>
			</FormFooter>
		</form>
	);
};
