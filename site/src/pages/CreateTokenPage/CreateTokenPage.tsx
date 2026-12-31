import { useFormik } from "formik";
import { ArrowLeftIcon } from "lucide-react";
import { useState } from "react";
import { useMutation, useQuery } from "react-query";
import { Link, useNavigate } from "react-router";
import { API } from "#/api/api";
import { getErrorDetail } from "#/api/errors";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { CodeExample } from "#/components/CodeExample/CodeExample";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { Loader } from "#/components/Loader/Loader";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { toast } from "#/components/Toaster/toast";
import { pageTitle } from "#/utils/page";
import { CreateTokenForm } from "./CreateTokenForm";
import { type CreateTokenData, NANO_DAY } from "./utils";

const initialValues: CreateTokenData = {
	name: "",
	lifetime: 30,
};

type CreateTokenPageProps = {
	now?: Date;
};

const CreateTokenPage: React.FC<CreateTokenPageProps> = ({ now }) => {
	const navigate = useNavigate();

	const {
		mutate: saveToken,
		isPending: isCreating,
		isError: creationFailed,
		isSuccess: creationSuccessful,
		data: newToken,
	} = useMutation({ mutationFn: API.createToken });
	const {
		data: tokenConfig,
		isLoading: fetchingTokenConfig,
		isError: tokenFetchFailed,
		error: tokenFetchError,
	} = useQuery({
		queryKey: ["tokenconfig"],
		queryFn: API.getTokenConfig,
	});

	const [formError, setFormError] = useState<unknown>(undefined);

	const onCreateSuccess = () => {
		toast.success("Token has been created.");
		navigate("/settings/tokens");
	};

	const onCreateError = (error: unknown) => {
		setFormError(error);
		toast.error("Failed to create token.", {
			description: getErrorDetail(error),
		});
	};

	const form = useFormik<CreateTokenData>({
		initialValues,
		onSubmit: (values) => {
			saveToken(
				{
					lifetime: Math.min(
						Math.round(values.lifetime * NANO_DAY),
						tokenConfig?.max_token_lifetime || Number.POSITIVE_INFINITY,
					),
					token_name: values.name,
					scope: "all", // tokens are currently unscoped
				},
				{
					onError: onCreateError,
				},
			);
		},
	});

	const tokenDescription = (
		<>
			<p>Make sure you copy the below token before proceeding:</p>
			<CodeExample
				secret={false}
				code={newToken?.key ?? ""}
				className="min-h-0 select-all w-full mt-6"
			/>
		</>
	);

	return (
		<>
			<title>{pageTitle("New token", "Settings")}</title>

			<Button variant="subtle" asChild className="-ml-3">
				<Link to="/settings/tokens">
					<ArrowLeftIcon />
					Back to tokens
				</Link>
			</Button>

			<div className="pt-6">
				<SettingsHeader>
					<SettingsHeaderTitle>New token</SettingsHeaderTitle>
					<SettingsHeaderDescription>
						All tokens are unscoped and therefore have full resource access.
					</SettingsHeaderDescription>
				</SettingsHeader>

				{tokenFetchFailed && <ErrorAlert error={tokenFetchError} />}
				{fetchingTokenConfig ? (
					<Loader />
				) : (
					<CreateTokenForm
						form={form}
						maxTokenLifetime={tokenConfig?.max_token_lifetime}
						formError={formError}
						setFormError={setFormError}
						isCreating={isCreating}
						creationFailed={creationFailed}
						now={now}
					/>
				)}
			</div>

			<ConfirmDialog
				type="info"
				hideCancel
				title="Creation successful"
				description={tokenDescription}
				open={creationSuccessful && Boolean(newToken.key)}
				confirmLoading={isCreating}
				onConfirm={onCreateSuccess}
				onClose={onCreateSuccess}
			/>
		</>
	);
};

export default CreateTokenPage;
