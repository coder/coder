import type { PreviewParameter } from "#/api/typesGenerated";
import { MockPreviewParameter } from "#/testHelpers/entities";
import {
	initParameterValues,
	type ParameterValuesState,
	parameterValuesReducer,
	toBuildParameters,
} from "./parameterValues";

const parameter = (name: string, value: string): PreviewParameter => ({
	...MockPreviewParameter,
	name,
	value: { valid: true, value },
});

const init = (parameters: PreviewParameter[], edited: string[] = []) =>
	initParameterValues({
		parameters,
		initialValues: parameters.map((p) => ({
			name: p.name,
			value: p.value.value,
		})),
		edited,
	});

const valuesOf = (state: ParameterValuesState) =>
	Object.fromEntries(state.values);

describe("parameterValuesReducer", () => {
	it("syncs added parameters with their evaluated values and drops removed ones", () => {
		const state = parameterValuesReducer(
			init([parameter("advanced", "false"), parameter("removed", "x")]),
			{
				type: "sync",
				parameters: [parameter("advanced", "true"), parameter("size", "2")],
			},
		);

		expect(valuesOf(state)).toEqual({ advanced: "true", size: "2" });
	});

	it("keeps edited values when syncing", () => {
		let state = init([parameter("a", "default"), parameter("b", "default")]);
		state = parameterValuesReducer(state, {
			type: "edit",
			name: "a",
			value: "",
		});
		state = parameterValuesReducer(state, {
			type: "sync",
			parameters: [parameter("a", "default"), parameter("b", "evaluated")],
		});

		expect(valuesOf(state)).toEqual({ a: "", b: "evaluated" });
		expect(state.edited).toEqual(new Set(["a"]));
	});

	it("keeps every edit to parameters a response reveals together", () => {
		let state = parameterValuesReducer(init([parameter("advanced", "true")]), {
			type: "sync",
			parameters: [
				parameter("advanced", "true"),
				parameter("cpu", "2"),
				parameter("memory", "4"),
			],
		});
		// Both edits are dispatched before the component renders again.
		state = parameterValuesReducer(state, {
			type: "edit",
			name: "cpu",
			value: "8",
		});
		state = parameterValuesReducer(state, {
			type: "edit",
			name: "memory",
			value: "16",
		});

		expect(valuesOf(state)).toEqual({
			advanced: "true",
			cpu: "8",
			memory: "16",
		});
	});

	it("lists build parameters in the order of the parameters", () => {
		const state = parameterValuesReducer(init([parameter("b", "2")]), {
			type: "sync",
			parameters: [parameter("a", "1"), parameter("b", "2")],
		});

		expect(toBuildParameters(state)).toEqual([
			{ name: "a", value: "1" },
			{ name: "b", value: "2" },
		]);
	});
});
