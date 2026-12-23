package workspacesdk

import (
	"bytes"
	"encoding"
	"encoding/json"
	"net/http"
	"reflect"
	"sync"

	"golang.org/x/xerrors"
)

// A byte limit alone does not bound the memory that a JSON body decodes
// to. A 32 MiB body of "{}," decodes to about 1.5 GiB as a slice of
// small structs, and a 3 MiB one to about 2 GiB as a slice of
// codersdk.ChatMessagePart. decodeAgentJSON therefore counts the values
// and array elements in a body before it decodes the body, against
// budgets derived from the Go type it decodes into.
const (
	// agentResponseHeapTarget bounds the heap that decoding one agent
	// response reaches beyond the body and the strings copied from it,
	// which the byte limit bounds. Array elements get half of it and
	// other values the other half.
	agentResponseHeapTarget = 256 << 20
	// allocPeakFactor converts the decoded size of a value to the peak
	// heap that decoding it reaches. Slices copy themselves as they grow,
	// and the garbage collector lets the heap double before it runs.
	// Typed slices measured 3.0 to 3.5 times their element size.
	allocPeakFactor = 4
	// minValueCost is charged to every value. A value decoded into a
	// struct field allocates at most its string bytes, so this cost only
	// caps the value count, and with it the decoding time, at 4 Mi.
	minValueCost = 8
	// mapEntryOverhead is the cost of a map entry beyond its key and
	// element: control bytes, free slots, and growth. A map[string]string
	// entry measured 148 bytes of heap at peak.
	mapEntryOverhead = 16
	// mapBaseCost is the cost of a map header. The map's first group of
	// mapGroupSlots entries is charged with it.
	mapBaseCost   = 64
	mapGroupSlots = 8
	// anyValueCost is the cost of a value decoded into an interface,
	// which allocates for every value. "[]," in a []any measured about
	// 240 bytes of heap at peak.
	anyValueCost = 64
	// agentResponseMaxDepth bounds array and object nesting in an agent
	// response. Agent response types nest a few levels, and the rest
	// leaves room for MCP structured results. It keeps recursive
	// consumers of decoded values, such as model provider encoders, far
	// from encoding/json's own limit of 10,000.
	agentResponseMaxDepth = 128
)

// agentJSONLimits bounds the JSON in one agent response.
type agentJSONLimits struct {
	// maxValues bounds the objects, arrays, strings, numbers, booleans,
	// and nulls. Object keys are not values.
	maxValues int
	// maxElements bounds the values directly inside arrays.
	maxElements int
	// maxDepth bounds array and object nesting, up to
	// agentResponseMaxDepth.
	maxDepth int
}

var agentJSONLimitsCache sync.Map // reflect.Type -> agentJSONLimits

// agentJSONLimitsFor returns the limits for decoding into a value of
// type t. Each budget is half of agentResponseHeapTarget over the peak
// cost of the costliest value of its kind that t can hold.
func agentJSONLimitsFor(t reflect.Type) agentJSONLimits {
	if cached, ok := agentJSONLimitsCache.Load(t); ok {
		if limits, ok := cached.(agentJSONLimits); ok {
			return limits
		}
	}
	cost := agentJSONCost{
		element: minValueCost,
		value:   minValueCost,
		inline:  map[reflect.Type]int{},
		walking: map[reflect.Type]bool{},
	}
	cost.walk(t)
	if cost.recursive {
		// A recursive type can nest pointers as deep as its JSON does,
		// so every value may allocate a pointer target.
		cost.value = max(cost.value, cost.pointee)
	}
	const share = agentResponseHeapTarget / 2
	limits := agentJSONLimits{
		maxValues: share / (allocPeakFactor * cost.value),
		maxDepth:  agentResponseMaxDepth,
	}
	limits.maxElements = min(limits.maxValues, share/(allocPeakFactor*cost.element))
	agentJSONLimitsCache.Store(t, limits)
	return limits
}

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// agentJSONCost holds the largest decoded size, in bytes, of one JSON
// value of each kind in a type.
type agentJSONCost struct {
	// element is the cost of an array element: the slice element and
	// what decoding it allocates outside the slice, such as pointer
	// targets and maps.
	element int
	// value is the cost of a value that is not an array element: a map
	// entry, or any value decoded into an interface.
	value int
	// pointee is the largest pointer target.
	pointee int
	// recursive reports whether the type contains itself.
	recursive bool
	// inline caches walk, and walking holds the types it is in.
	inline  map[reflect.Type]int
	walking map[reflect.Type]bool
}

// walk returns the bytes that decoding one value into type t allocates
// outside of t, other than the elements of its slices and the entries
// of its maps, which it charges to c.element and c.value.
func (c *agentJSONCost) walk(t reflect.Type) int {
	if t == nil {
		return 0
	}
	if n, ok := c.inline[t]; ok {
		return n
	}
	if c.walking[t] {
		c.recursive = true
		return 0
	}
	// Types that decode themselves in agent responses, such as
	// json.RawMessage, time.Time, and uuid.UUID, allocate at most their
	// bytes. The MCP results that coderd decodes again with the MCP SDK
	// are bounded by CallMCPTool.
	if p := reflect.PointerTo(t); p.Implements(jsonUnmarshalerType) || p.Implements(textUnmarshalerType) {
		return 0
	}
	c.walking[t] = true
	n := 0
	switch t.Kind() {
	case reflect.Pointer:
		size := int(t.Elem().Size())
		c.pointee = max(c.pointee, size)
		n = size + c.walk(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if f := t.Field(i); f.IsExported() || f.Anonymous {
				n += c.walk(f.Type)
			}
		}
	case reflect.Array:
		n = t.Len() * c.walk(t.Elem())
	case reflect.Slice:
		c.element = max(c.element, int(t.Elem().Size())+c.walk(t.Elem()))
	case reflect.Map:
		entry := int(t.Key().Size() + t.Elem().Size())
		c.value = max(c.value, entry+mapEntryOverhead+c.walk(t.Elem()))
		n = mapBaseCost + mapGroupSlots*entry
	case reflect.Interface:
		c.element = max(c.element, anyValueCost)
		c.value = max(c.value, anyValueCost)
		n = anyValueCost
	default:
	}
	delete(c.walking, t)
	c.inline[t] = n
	return n
}

// decodeAgentJSON decodes an agent-direct HTTP response body. Agent
// endpoints are served by the workspace agent over tailnet, not the
// Coder control plane, so no reverse proxy or SSO portal can intercept
// the response and codersdk.ReadBodyAsJSON's proxy/SSO-oriented error
// guidance would be misleading here.
//
// Workspace code can impersonate the agent API, so the body is read
// within its byte limit, and checked against the limits for v's type
// and the request's own value limit before any Go value is decoded. The
// buffer grows only as bytes arrive, whatever Content-Length declares.
// As with json.Decoder, only the first JSON value in the body is
// decoded.
//
//nolint:gocritic // See doc comment.
func decodeAgentJSON(res *http.Response, v any) error {
	body, ok := res.Body.(*limitedResponseBody)
	if !ok {
		body = newLimitedResponseBody(res.Body, agentResponseMaxBytes)
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(body); err != nil {
		return err
	}
	t := reflect.TypeOf(v)
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	limits := agentJSONLimitsFor(t)
	if body.maxValues > 0 {
		limits.maxValues = min(limits.maxValues, body.maxValues)
		limits.maxElements = min(limits.maxElements, body.maxValues)
	}
	data := buf.Bytes()
	n, err := scanAgentJSON(data, limits)
	if err != nil {
		return err
	}
	return json.Unmarshal(data[:n], v)
}

// scanAgentJSON returns the length of the first JSON value in data, or
// an error once that value exceeds limits. The scan does not allocate.
//
// The scan does not validate data. json.Unmarshal checks the syntax of
// the returned value before it decodes any of it, and the counts are
// exact for valid JSON, so invalid JSON that the scan miscounts fails to
// decode.
func scanAgentJSON(data []byte, limits agentJSONLimits) (int, error) {
	maxDepth := min(limits.maxDepth, agentResponseMaxDepth)
	// inArray[d] reports whether the container at depth d+1 is an array.
	var inArray [agentResponseMaxDepth]bool
	values, elements, depth := 0, 0, 0
	for i := 0; i < len(data); i++ {
		c := data[i]
		switch c {
		case ' ', '\t', '\n', '\r', ',', ':':
			continue
		case '}', ']':
			if depth <= 1 {
				// The first value ends here, or data is not JSON.
				return i + 1, nil
			}
			depth--
			continue
		case '"':
			for i++; i < len(data) && data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
				}
			}
			// A string followed by a colon is an object key.
			j := i + 1
			for j < len(data) && isJSONSpace(data[j]) {
				j++
			}
			if j < len(data) && data[j] == ':' {
				i = j
				continue
			}
		case '{', '[':
		default:
			// A number or literal ends at the next structural byte.
			for i+1 < len(data) && !isJSONStructural(data[i+1]) {
				i++
			}
		}
		values++
		if values > limits.maxValues {
			return 0, xerrors.Errorf("workspace agent response exceeds %d JSON values", limits.maxValues)
		}
		if depth > 0 && inArray[depth-1] {
			elements++
			if elements > limits.maxElements {
				return 0, xerrors.Errorf("workspace agent response exceeds %d JSON array elements", limits.maxElements)
			}
		}
		if c == '{' || c == '[' {
			if depth == maxDepth {
				return 0, xerrors.Errorf("workspace agent response exceeds JSON nesting depth %d", maxDepth)
			}
			inArray[depth] = c == '['
			depth++
			continue
		}
		if depth == 0 {
			return min(i+1, len(data)), nil
		}
	}
	return len(data), nil
}

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func isJSONStructural(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', ',', ':', '[', ']', '{', '}', '"':
		return true
	}
	return false
}
