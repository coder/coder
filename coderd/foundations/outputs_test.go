package foundations_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

func TestOutputs(t *testing.T) {
	t.Parallel()

	t.Run("Parse", func(t *testing.T) {
		t.Parallel()

		outputs, err := foundations.ParseOutputs([]byte(`{
			"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"},
			"db_password": {"type": "string", "sensitive": true, "value": "hunter2"},
			"subnets": {"type": ["list", "string"], "sensitive": false, "value": ["a", "b"]}
		}`))
		require.NoError(t, err)
		require.Equal(t, []foundations.Output{
			// The value of a sensitive output is left out.
			{Name: "db_password", Type: json.RawMessage(`"string"`), Sensitive: true, Value: nil},
			{Name: "subnets", Type: json.RawMessage(`["list", "string"]`), Sensitive: false, Value: json.RawMessage(`["a", "b"]`)},
			{Name: "vpc_id", Type: json.RawMessage(`"string"`), Sensitive: false, Value: json.RawMessage(`"vpc-1"`)},
		}, outputs)
	})

	t.Run("ParseNone", func(t *testing.T) {
		t.Parallel()

		for _, raw := range [][]byte{nil, {}, []byte(`{}`)} {
			outputs, err := foundations.ParseOutputs(raw)
			require.NoError(t, err)
			require.Empty(t, outputs)
		}
	})

	t.Run("ParseInvalid", func(t *testing.T) {
		t.Parallel()

		_, err := foundations.ParseOutputs([]byte(`["vpc_id"]`))
		require.Error(t, err)
	})
}

func TestEncodeOutputs(t *testing.T) {
	t.Parallel()

	// What an Apply stores is read back, with the value of a sensitive
	// output stored.
	t.Run("OK", func(t *testing.T) {
		t.Parallel()

		raw, err := foundations.EncodeOutputs([]*sdkproto.FoundationOutput{
			{Name: "vpc_id", Type: []byte(`"string"`), Value: []byte(`"vpc-1"`)},
			{Name: "db_password", Type: []byte(`"string"`), Value: []byte(`"hunter2"`), Sensitive: true},
			{Name: "subnets", Type: []byte(`["list", "string"]`), Value: []byte(`["a", "b"]`)},
		})
		require.NoError(t, err)
		require.JSONEq(t, `{
			"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"},
			"db_password": {"type": "string", "sensitive": true, "value": "hunter2"},
			"subnets": {"type": ["list", "string"], "sensitive": false, "value": ["a", "b"]}
		}`, string(raw))

		outputs, err := foundations.ParseOutputs(raw)
		require.NoError(t, err)
		require.Equal(t, []foundations.Output{
			{Name: "db_password", Type: json.RawMessage(`"string"`), Sensitive: true, Value: nil},
			{Name: "subnets", Type: json.RawMessage(`["list","string"]`), Sensitive: false, Value: json.RawMessage(`["a","b"]`)},
			{Name: "vpc_id", Type: json.RawMessage(`"string"`), Sensitive: false, Value: json.RawMessage(`"vpc-1"`)},
		}, outputs)
	})

	// An Apply that returns no outputs stores none.
	t.Run("None", func(t *testing.T) {
		t.Parallel()

		raw, err := foundations.EncodeOutputs(nil)
		require.NoError(t, err)
		require.Empty(t, raw)
	})

	t.Run("Refused", func(t *testing.T) {
		t.Parallel()

		// largest is the longest value with which one output named "a"
		// is stored in MaxOutputsBytes.
		overhead := len(`{"a":{"type":"string","sensitive":false,"value":""}}`)
		largest := strings.Repeat("v", foundations.MaxOutputsBytes-overhead)
		output := func(value string) []*sdkproto.FoundationOutput {
			return []*sdkproto.FoundationOutput{{Name: "a", Type: []byte(`"string"`), Value: []byte(`"` + value + `"`)}}
		}
		raw, err := foundations.EncodeOutputs(output(largest))
		require.NoError(t, err)
		require.Len(t, raw, foundations.MaxOutputsBytes)

		for _, tc := range []struct {
			name        string
			outputs     []*sdkproto.FoundationOutput
			wantRefusal string
		}{
			{
				name:        "TooLarge",
				outputs:     output(largest + "v"),
				wantRefusal: fmt.Sprintf("The build's outputs were not stored: they are %d bytes, and at most %d are stored.", foundations.MaxOutputsBytes+1, foundations.MaxOutputsBytes),
			},
			{
				name:        "NoName",
				outputs:     []*sdkproto.FoundationOutput{{Type: []byte(`"string"`), Value: []byte(`"a"`)}},
				wantRefusal: "The build's outputs were not stored: an output has no name.",
			},
			{
				name: "OneNameTwice",
				outputs: []*sdkproto.FoundationOutput{
					{Name: "a", Type: []byte(`"string"`), Value: []byte(`"a"`)},
					{Name: "a", Type: []byte(`"string"`), Value: []byte(`"b"`)},
				},
				wantRefusal: "The build's outputs were not stored: two outputs have one name.",
			},
			// A name is compared as it is stored, without NUL characters.
			{
				name:        "NameOfNULCharacters",
				outputs:     []*sdkproto.FoundationOutput{{Name: "\x00", Type: []byte(`"string"`), Value: []byte(`"a"`)}},
				wantRefusal: "The build's outputs were not stored: an output has no name.",
			},
			{
				name: "OneNameTwiceOnceCleaned",
				outputs: []*sdkproto.FoundationOutput{
					{Name: "a", Type: []byte(`"string"`), Value: []byte(`"a"`)},
					{Name: "a\x00", Type: []byte(`"string"`), Value: []byte(`"b"`)},
				},
				wantRefusal: "The build's outputs were not stored: two outputs have one name.",
			},
			{
				name:        "TypeIsNotJSON",
				outputs:     []*sdkproto.FoundationOutput{{Name: "a", Type: []byte(`string`), Value: []byte(`"a"`)}},
				wantRefusal: "The build's outputs were not stored: the type of an output is not JSON.",
			},
			{
				name:        "NoValue",
				outputs:     []*sdkproto.FoundationOutput{{Name: "a", Type: []byte(`"string"`)}},
				wantRefusal: "The build's outputs were not stored: the value of an output is not JSON.",
			},
		} {
			raw, err := foundations.EncodeOutputs(tc.outputs)
			require.Empty(t, raw, tc.name)
			refusal, refused := foundations.OutputsRefusal(err)
			require.True(t, refused, "%s: got %v", tc.name, err)
			require.Equal(t, tc.wantRefusal, refusal, tc.name)
		}

		_, refused := foundations.OutputsRefusal(sql.ErrNoRows)
		require.False(t, refused)
	})
}

func TestDroppedOutputs(t *testing.T) {
	t.Parallel()

	output := func(name, typ string, sensitive bool) foundations.Output {
		return foundations.Output{Name: name, Type: json.RawMessage(typ), Sensitive: sensitive, Value: json.RawMessage(`null`)}
	}
	current := []foundations.Output{
		output("vpc_id", `"string"`, false),
		output("subnets", `["list","string"]`, false),
		output("db", `["object",{"host":"string","port":"number"}]`, true),
	}
	for _, tc := range []struct {
		name string
		next []foundations.Output
		want []string
	}{
		{
			name: "SameOutputs",
			next: current,
			want: nil,
		},
		{
			// Spacing and the order of an object's keys are not part of
			// a type, and neither is the value.
			name: "SameTypesWrittenDifferently",
			next: []foundations.Output{
				output("db", `["object", {"port": "number", "host": "string"}]`, true),
				output("subnets", `[ "list", "string" ]`, false),
				{Name: "vpc_id", Type: json.RawMessage(`"string"`), Value: json.RawMessage(`"vpc-2"`)},
			},
			want: nil,
		},
		{
			name: "MoreOutputs",
			next: append([]foundations.Output{output("extra", `"string"`, false)}, current...),
			want: nil,
		},
		{
			name: "NoOutputs",
			next: nil,
			want: []string{"db", "subnets", "vpc_id"},
		},
		{
			name: "OneMissing",
			next: []foundations.Output{current[0], current[2]},
			want: []string{"subnets"},
		},
		{
			name: "AnotherType",
			next: []foundations.Output{current[0], output("subnets", `["set","string"]`, false), current[2]},
			want: []string{"subnets"},
		},
		{
			name: "NoLongerSensitive",
			next: []foundations.Output{current[0], current[1], output("db", `["object",{"host":"string","port":"number"}]`, false)},
			want: []string{"db"},
		},
		{
			name: "NowSensitive",
			next: []foundations.Output{output("vpc_id", `"string"`, true), current[1], current[2]},
			want: []string{"vpc_id"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, foundations.DroppedOutputs(current, tc.next))
		})
	}
}

func TestCheckOutputsKept(t *testing.T) {
	t.Parallel()

	f := newFixture(t)

	withOutputs := func(raw string) testFoundation {
		foundation := f.foundation(t, database.Foundation{})
		foundation.build(t, database.FoundationBuildTable{
			Action:  actionApply,
			Outputs: []byte(raw),
		}, succeededJob(minute(0), minute(1)))
		return foundation
	}
	network := withOutputs(`{
		"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"},
		"token": {"type": "string", "sensitive": true, "value": "one"}
	}`)
	sameOutputs := withOutputs(`{
		"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-2"},
		"token": {"type": "string", "sensitive": true, "value": "two"},
		"region": {"type": "string", "sensitive": false, "value": "eu"}
	}`)
	fewerOutputs := withOutputs(`{
		"vpc_id": {"type": ["list", "string"], "sensitive": false, "value": ["vpc-3"]}
	}`)
	neverApplied := f.foundation(t, database.Foundation{})
	// A Destroy that waits for a provisioner withdraws the outputs of the
	// Apply before it.
	destroying := withOutputs(`{"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-4"}}`)
	destroying.build(t, database.FoundationBuildTable{Action: actionDestroy}, queuedJob())

	t.Run("PublishedOutputs", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		published, err := foundations.PublishedOutputs(f.asAdmin(ctx), f.db, network.ID)
		require.NoError(t, err)
		require.Equal(t, []foundations.Output{
			{Name: "token", Type: json.RawMessage(`"string"`), Sensitive: true, Value: nil},
			{Name: "vpc_id", Type: json.RawMessage(`"string"`), Sensitive: false, Value: json.RawMessage(`"vpc-1"`)},
		}, published)
		for _, foundation := range []testFoundation{neverApplied, destroying} {
			published, err = foundations.PublishedOutputs(f.asAdmin(ctx), f.db, foundation.ID)
			require.NoError(t, err)
			require.Empty(t, published)
		}
	})

	for _, tc := range []struct {
		name string
		from uuid.NullUUID
		to   uuid.NullUUID
		want []string
	}{
		{name: "FirstAttach", from: uuid.NullUUID{}, to: nullUUID(fewerOutputs.ID)},
		{name: "SameFoundation", from: nullUUID(network.ID), to: nullUUID(network.ID)},
		{name: "SwitchKeepsOutputs", from: nullUUID(network.ID), to: nullUUID(sameOutputs.ID)},
		{name: "SwitchDropsOutputs", from: nullUUID(network.ID), to: nullUUID(fewerOutputs.ID), want: []string{"token", "vpc_id"}},
		{name: "SwitchToNeverApplied", from: nullUUID(network.ID), to: nullUUID(neverApplied.ID), want: []string{"token", "vpc_id"}},
		{name: "SwitchToDestroying", from: nullUUID(network.ID), to: nullUUID(destroying.ID), want: []string{"token", "vpc_id"}},
		{name: "SwitchFromNeverApplied", from: nullUUID(neverApplied.ID), to: nullUUID(fewerOutputs.ID)},
		{name: "Detach", from: nullUUID(network.ID), to: uuid.NullUUID{}, want: []string{"token", "vpc_id"}},
		{name: "DetachFromNeverApplied", from: nullUUID(neverApplied.ID), to: uuid.NullUUID{}},
		{name: "DetachFromDestroying", from: nullUUID(destroying.ID), to: uuid.NullUUID{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)

			err := foundations.CheckOutputsKept(f.asAdmin(ctx), f.db, tc.from, tc.to)
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			require.Equal(t, foundations.DroppedOutputsError{Outputs: tc.want}, err)
		})
	}

	t.Run("FoundationNotReadable", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		err := foundations.CheckOutputsKept(f.asMember(ctx), f.db, nullUUID(network.ID), nullUUID(sameOutputs.ID))
		require.ErrorIs(t, err, sql.ErrNoRows)
		err = foundations.CheckOutputsKept(f.asAdmin(ctx), f.db, nullUUID(network.ID), nullUUID(uuid.New()))
		require.ErrorIs(t, err, sql.ErrNoRows)
	})
}

func TestJobOutputs(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	foundation := f.foundation(t, database.Foundation{})
	apply := foundation.build(t, database.FoundationBuildTable{
		Action: actionApply,
		Outputs: []byte(`{
			"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"},
			"token": {"type": "string", "sensitive": true, "value": "hunter2"},
			"subnets": {"type": ["list", "string"], "sensitive": false, "value": ["a", "b"]}
		}`),
	}, succeededJob(minute(0), minute(1)))
	ctx := testutil.Context(t, testutil.WaitShort)
	want := []*sdkproto.FoundationOutput{
		{Name: "subnets", Type: []byte(`["list", "string"]`), Sensitive: false, Value: []byte(`["a", "b"]`)},
		{Name: "token", Type: []byte(`"string"`), Sensitive: true, Value: []byte(`"hunter2"`)},
		{Name: "vpc_id", Type: []byte(`"string"`), Sensitive: false, Value: []byte(`"vpc-1"`)},
	}

	// The provisioner and a template admin may apply the foundation.
	for name, subject := range map[string]context.Context{
		"Provisioner": dbauthz.AsProvisionerd(ctx),
		"Admin":       f.asAdmin(ctx),
	} {
		outputs, err := foundations.JobOutputs(subject, f.db, f.auth, foundation.Foundation, apply.ID)
		require.NoError(t, err, name)
		require.Len(t, outputs, len(want), name)
		for i := range want {
			require.True(t, proto.Equal(want[i], outputs[i]), "%s: got %v", name, outputs[i])
		}
	}

	// A subject that may read the foundation and not apply it is refused.
	_, err := foundations.JobOutputs(f.as(ctx, policy.ActionRead), f.db, f.auth, foundation.Foundation, apply.ID)
	require.True(t, httpapi.IsUnauthorizedError(err), "got %v", err)

	// What the API returns still has no sensitive value.
	published, err := foundations.PublishedOutputs(f.asAdmin(ctx), f.db, foundation.ID)
	require.NoError(t, err)
	require.Len(t, published, 3)
	require.Equal(t, "token", published[1].Name)
	require.Nil(t, published[1].Value)

	// A build that stores no outputs gives none.
	none := foundation.build(t, database.FoundationBuildTable{Action: actionApply}, succeededJob(minute(2), minute(3)))
	outputs, err := foundations.JobOutputs(f.asAdmin(ctx), f.db, f.auth, foundation.Foundation, none.ID)
	require.NoError(t, err)
	require.Empty(t, outputs)

	// A build of another foundation is refused.
	other := f.foundation(t, database.Foundation{})
	_, err = foundations.JobOutputs(f.asAdmin(ctx), f.db, f.auth, other.Foundation, apply.ID)
	require.Error(t, err)
}
