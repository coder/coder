import type {
	PreviewParameter,
	WorkspaceBuildParameter,
} from "#/api/typesGenerated";

/**
 * The working values of a dynamic parameters form, keyed by parameter name.
 *
 * Values are keyed by name rather than stored in an array so that updates
 * never depend on an index, which shifts as responses add and remove
 * parameters.
 */
export type ParameterValuesState = Readonly<{
	/** The parameters these values were last synced with. */
	parameters: readonly PreviewParameter[];
	values: ReadonlyMap<string, string>;
	/**
	 * Names of the parameters set by the user, autofill or a preset. Syncing
	 * with a response keeps their values instead of using the evaluated ones.
	 */
	edited: ReadonlySet<string>;
}>;

type ParameterValuesAction =
	| Readonly<{ type: "edit"; name: string; value: string }>
	| Readonly<{ type: "sync"; parameters: readonly PreviewParameter[] }>;

export const initParameterValues = ({
	parameters,
	initialValues,
	edited,
}: {
	parameters: readonly PreviewParameter[];
	initialValues: readonly WorkspaceBuildParameter[];
	edited: Iterable<string>;
}): ParameterValuesState => ({
	parameters,
	values: new Map(initialValues.map((p) => [p.name, p.value])),
	edited: new Set(edited),
});

export const parameterValuesReducer = (
	state: ParameterValuesState,
	action: ParameterValuesAction,
): ParameterValuesState => {
	switch (action.type) {
		case "edit": {
			if (
				state.values.get(action.name) === action.value &&
				state.edited.has(action.name)
			) {
				return state;
			}
			const values = new Map(state.values);
			values.set(action.name, action.value);
			const edited = new Set(state.edited);
			edited.add(action.name);
			return { ...state, values, edited };
		}
		case "sync": {
			// Parameters the response added get their evaluated value, removed
			// ones are dropped, and edited ones keep the value that was set.
			const values = new Map<string, string>();
			for (const parameter of action.parameters) {
				const current = state.values.get(parameter.name);
				values.set(
					parameter.name,
					state.edited.has(parameter.name) && current !== undefined
						? current
						: parameter.value.valid
							? parameter.value.value
							: "",
				);
			}
			return { ...state, parameters: action.parameters, values };
		}
	}
};

/** Lists the values in the order of `parameters`, as builds expect them. */
export const toBuildParameters = (
	state: ParameterValuesState,
): WorkspaceBuildParameter[] =>
	state.parameters.flatMap((parameter) => {
		const value = state.values.get(parameter.name);
		return value === undefined ? [] : [{ name: parameter.name, value }];
	});
