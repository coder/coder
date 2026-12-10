package chatprompt_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
)

const (
	nulProbe             = "before\x00middle\uE000\uE001after"
	naturalSentinelProbe = "before\uE000\uE001after"
)

func TestChatMessagePartNULAndSentinelCoverage(t *testing.T) {
	t.Parallel()

	partType := reflect.TypeFor[codersdk.ChatMessagePart]()
	for i := range partType.NumField() {
		field := partType.Field(i)
		transforms := isStringBearingType(field.Type)
		if !transforms && !isNULSafeType(field.Type) {
			t.Fatalf("ChatMessagePart.%s has unknown NUL coverage shape %s", field.Name, field.Type)
		}

		t.Run(field.Name, func(t *testing.T) {
			t.Parallel()

			// NUL probe: verify immutability, rejection or encoding, and round-trip.
			part := reflect.New(partType).Elem()
			part.Field(i).Set(probeValueForType(t, field.Type, nulProbe, `{"key\u0000":"value\u0000"}`))
			parts := []codersdk.ChatMessagePart{part.Interface().(codersdk.ChatMessagePart)}

			want := reflect.New(partType).Elem()
			want.Field(i).Set(probeValueForType(t, field.Type, nulProbe, `{"key\u0000":"value\u0000"}`))
			wantParts := []codersdk.ChatMessagePart{want.Interface().(codersdk.ChatMessagePart)}

			encoded, err := chatprompt.MarshalParts(parts)
			require.Equal(t, wantParts, parts, "MarshalParts mutated caller data")
			if err != nil {
				require.True(t, transforms, "rejected NUL-free field: %v", err)
				require.ErrorContains(t, err, "chat message part 0")
				require.ErrorContains(t, err, "field "+field.Name)
				require.ErrorContains(t, err, "contains NUL at byte 6")
			} else {
				if transforms {
					require.NotContains(t, string(encoded.RawMessage), `\u0000`)
				}
				decoded, err := chatprompt.ParseContent(database.ChatMessage{
					Role: database.ChatMessageRoleAssistant, Content: encoded, ContentVersion: chatprompt.CurrentContentVersion,
				})
				require.NoError(t, err)
				require.Equal(t, wantParts, decoded)
				require.Equal(t, wantParts, parts)
			}

			// Natural sentinel probe for string-bearing fields.
			if !transforms {
				return
			}
			sp := reflect.New(partType).Elem()
			sp.Field(i).Set(probeValueForType(t, field.Type, naturalSentinelProbe, `{"key":"value"}`))
			sParts := []codersdk.ChatMessagePart{sp.Interface().(codersdk.ChatMessagePart)}
			sEnc, err := chatprompt.MarshalParts(sParts)
			require.NoError(t, err)
			sDec, err := chatprompt.ParseContent(database.ChatMessage{
				Role: database.ChatMessageRoleAssistant, Content: sEnc, ContentVersion: chatprompt.CurrentContentVersion,
			})
			require.NoError(t, err)
			require.Equal(t, sParts, sDec)
		})
	}
}

func isStringBearingType(typ reflect.Type) bool {
	if typ == reflect.TypeFor[json.RawMessage]() || typ.Kind() == reflect.String {
		return true
	}
	for typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array {
		typ = typ.Elem()
		if typ.Kind() == reflect.String {
			return true
		}
	}
	return false
}

func isNULSafeType(typ reflect.Type) bool {
	switch typ {
	case reflect.TypeFor[bool](), reflect.TypeFor[int](), reflect.TypeFor[int64](),
		reflect.TypeFor[[]byte](), reflect.TypeFor[uuid.UUID](), reflect.TypeFor[uuid.NullUUID](), reflect.TypeFor[*time.Time]():
		return true
	default:
		return false
	}
}

func probeValueForType(t *testing.T, typ reflect.Type, strProbe, rawJSON string) reflect.Value {
	t.Helper()
	switch {
	case typ == reflect.TypeFor[json.RawMessage]():
		return reflect.ValueOf(json.RawMessage(rawJSON))
	case typ == reflect.TypeFor[[][]string]():
		return reflect.ValueOf([][]string{{strProbe}, nil})
	case typ.Kind() == reflect.String:
		v := reflect.New(typ).Elem()
		v.SetString(strProbe)
		return v
	case typ.Kind() == reflect.Slice && isStringBearingType(typ):
		v := reflect.MakeSlice(typ, 1, 1)
		v.Index(0).Set(probeValueForType(t, typ.Elem(), strProbe, rawJSON))
		return v
	case typ.Kind() == reflect.Array && isStringBearingType(typ):
		require.NotZero(t, typ.Len())
		v := reflect.New(typ).Elem()
		v.Index(0).Set(probeValueForType(t, typ.Elem(), strProbe, rawJSON))
		return v
	case typ == reflect.TypeFor[bool]():
		return reflect.ValueOf(true)
	case typ == reflect.TypeFor[int]():
		return reflect.ValueOf(42)
	case typ == reflect.TypeFor[int64]():
		return reflect.ValueOf(int64(42))
	case typ == reflect.TypeFor[[]byte]():
		return reflect.ValueOf([]byte{0, 1, 2})
	case typ == reflect.TypeFor[uuid.UUID]():
		return reflect.ValueOf(uuid.MustParse("00000000-0000-0000-0000-000000000002"))
	case typ == reflect.TypeFor[uuid.NullUUID]():
		return reflect.ValueOf(uuid.NullUUID{UUID: uuid.MustParse("00000000-0000-0000-0000-000000000001"), Valid: true})
	case typ == reflect.TypeFor[*time.Time]():
		return reflect.ValueOf(new(time.Date(2026, time.August, 25, 1, 2, 3, 0, time.UTC)))
	default:
		t.Fatalf("no probe for %s", typ)
		return reflect.Value{}
	}
}
