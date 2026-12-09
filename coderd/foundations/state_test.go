package foundations_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/foundations"
)

func TestParseState(t *testing.T) {
	t.Parallel()

	t.Run("StateFile", func(t *testing.T) {
		t.Parallel()

		state, err := foundations.ParseState([]byte(`{
			"version": 4,
			"terraform_version": "1.9.8",
			"serial": 7,
			"lineage": "5b3a3f2a-5d0f-45d7-b2a0-5d3f3a8f6b0c",
			"outputs": {"vpc_id": {"value": "vpc-1", "type": "string"}},
			"resources": [
				{"mode": "managed", "type": "null_resource", "name": "a", "instances": []},
				{"mode": "data", "type": "null_data_source", "name": "b", "instances": []},
				{"mode": "managed", "type": "null_resource", "name": "c", "instances": []}
			],
			"check_results": null
		}`))
		require.NoError(t, err)
		require.Equal(t, foundations.State{
			Lineage:          "5b3a3f2a-5d0f-45d7-b2a0-5d3f3a8f6b0c",
			Serial:           7,
			ManagedResources: 2,
		}, state)
	})

	t.Run("NoResources", func(t *testing.T) {
		t.Parallel()

		state, err := foundations.ParseState([]byte(`{"version": 4, "serial": 0, "lineage": "a", "resources": []}`))
		require.NoError(t, err)
		require.Equal(t, foundations.State{Lineage: "a", Serial: 0, ManagedResources: 0}, state)
	})

	// wantReason is a word that only the reason for the case holds.
	for name, tc := range map[string]struct{ raw, wantReason string }{
		"Empty":             {``, "empty"},
		"Blank":             {" \n", "empty"},
		"NotJSON":           {`terraform`, "JSON"},
		"NotAnObject":       {`[{"version": 4, "serial": 1, "lineage": "a"}]`, "form"},
		"NoVersion":         {`{"serial": 1, "lineage": "a"}`, "no version"},
		"VersionNotInteger": {`{"version": "4", "serial": 1, "lineage": "a"}`, "form"},
		// Before Terraform 0.12 a state file kept its resources under
		// modules, where they would not be counted.
		"OlderVersion":     {`{"version": 3, "serial": 1, "lineage": "a", "modules": [{"path": ["root"], "resources": {"null_resource.a": {}}}]}`, "version is 3"},
		"NewerVersion":     {`{"version": 5, "serial": 1, "lineage": "a", "resources": []}`, "version is 5"},
		"NoLineage":        {`{"version": 4, "serial": 1}`, "no lineage"},
		"EmptyLineage":     {`{"version": 4, "serial": 1, "lineage": ""}`, "no lineage"},
		"LineageNotText":   {`{"version": 4, "serial": 1, "lineage": 5}`, "form"},
		"NoSerial":         {`{"version": 4, "lineage": "a"}`, "no serial"},
		"NegativeSerial":   {`{"version": 4, "serial": -1, "lineage": "a"}`, "negative"},
		"SerialNotInteger": {`{"version": 4, "serial": "1", "lineage": "a"}`, "form"},
		"ResourcesNotList": {`{"version": 4, "serial": 1, "lineage": "a", "resources": {}}`, "form"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := foundations.ParseState([]byte(tc.raw))
			var invalid foundations.StateInvalidError
			require.ErrorAs(t, err, &invalid)
			require.Contains(t, invalid.Reason, tc.wantReason)
		})
	}
}

func TestCheckStateContinues(t *testing.T) {
	t.Parallel()

	previous := &foundations.State{Lineage: "a", Serial: 5}
	for _, tc := range []struct {
		name     string
		previous *foundations.State
		next     foundations.State
		want     error
	}{
		{name: "HigherSerial", previous: previous, next: foundations.State{Lineage: "a", Serial: 6}},
		{name: "EqualSerial", previous: previous, next: foundations.State{Lineage: "a", Serial: 5}},
		{
			name:     "LowerSerial",
			previous: previous,
			next:     foundations.State{Lineage: "a", Serial: 4},
			want:     foundations.StateSerialError{Previous: 5, Next: 4},
		},
		{
			name:     "AnotherLineage",
			previous: previous,
			next:     foundations.State{Lineage: "b", Serial: 6},
			want:     foundations.StateLineageError{Previous: "a", Next: "b"},
		},
		{
			// The lineage is reported when both differ.
			name:     "AnotherLineageAndLowerSerial",
			previous: previous,
			next:     foundations.State{Lineage: "b", Serial: 1},
			want:     foundations.StateLineageError{Previous: "a", Next: "b"},
		},
		{name: "NoStateBefore", previous: nil, next: foundations.State{Lineage: "b", Serial: 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := foundations.CheckStateContinues(tc.previous, tc.next)
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			require.Equal(t, tc.want, err)
		})
	}
}

func TestCheckStateSize(t *testing.T) {
	t.Parallel()

	require.NoError(t, foundations.CheckStateSize(make([]byte, foundations.MaxStateBytes)))

	err := foundations.CheckStateSize(make([]byte, foundations.MaxStateBytes+1))
	var tooLarge foundations.StateTooLargeError
	require.ErrorAs(t, err, &tooLarge)
	require.Equal(t, foundations.MaxStateBytes+1, tooLarge.Size)
}
