package agentsdk

import (
	"math"

	"golang.org/x/xerrors"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

// Coderd's PushContextState limits leave room above the agent's discovery
// defaults (agent/agentcontext/resolve.go) for excluded entries and base64
// expansion of resource payloads.
const (
	// MaxContextResources caps the number of resources per push, including
	// those nested in plugins.
	MaxContextResources = 1000
	// MaxContextResourceBodyBytes caps one JSON-encoded resource body.
	MaxContextResourceBodyBytes = 256 * 1024
	// MaxContextAggregateBodyBytes caps the sum of JSON body sizes per push,
	// independently of the dRPC request size limit.
	MaxContextAggregateBodyBytes = 4 * 1024 * 1024
	// MaxContextSourceBytes bounds both source and source_path. The source
	// must fit in a PostgreSQL primary key index entry.
	MaxContextSourceBytes = 1024
	// MaxContextErrorBytes caps each resource or snapshot error.
	MaxContextErrorBytes = 4096
	// MaxContextHashBytes caps each content or aggregate hash.
	MaxContextHashBytes = 64
)

// ValidateContextResource checks one PushContextState resource and returns its
// JSON body. An unknown status still returns the body so callers can check
// aggregate size first. Errors use location when the source cannot be quoted.
//
// Coderd separately checks plugin children and their placement, duplicate
// sources, duplicate OK plugin names, and snapshot limits. Encoded body sizes
// can vary across binaries, so coderd's size checks are authoritative.
func ValidateContextResource(r *agentproto.ContextResource, location string) ([]byte, error) {
	if r == nil {
		return nil, xerrors.Errorf("%s is nil", location)
	}
	if r.Source == "" {
		return nil, xerrors.Errorf("%s has empty source", location)
	}
	if len(r.Source) > MaxContextSourceBytes {
		return nil, xerrors.Errorf("%s has %d byte source, exceeds %d byte cap", location, len(r.Source), MaxContextSourceBytes)
	}
	if len(r.GetSourcePath()) > MaxContextSourceBytes {
		return nil, xerrors.Errorf("resource %q: source path is %d bytes, exceeds %d byte cap", r.Source, len(r.GetSourcePath()), MaxContextSourceBytes)
	}
	if len(r.Error) > MaxContextErrorBytes {
		return nil, xerrors.Errorf("resource %q: error is %d bytes, exceeds %d byte cap", r.Source, len(r.Error), MaxContextErrorBytes)
	}
	if len(r.ContentHash) > MaxContextHashBytes {
		return nil, xerrors.Errorf("resource %q: content hash is %d bytes, exceeds %d byte cap", r.Source, len(r.ContentHash), MaxContextHashBytes)
	}
	if r.SizeBytes > math.MaxInt64 {
		return nil, xerrors.Errorf("resource %q: size %d exceeds int64 range", r.Source, r.SizeBytes)
	}

	body, err := marshalContextResourceBody(r)
	if err != nil {
		return nil, xerrors.Errorf("resource %q: %w", r.Source, err)
	}
	if len(body) > MaxContextResourceBodyBytes {
		return nil, xerrors.Errorf("resource %q: body is %d bytes, exceeds %d byte cap", r.Source, len(body), MaxContextResourceBodyBytes)
	}
	if err := validateContextPluginName(r); err != nil {
		return nil, xerrors.Errorf("resource %q: %w", r.Source, err)
	}
	switch r.Status {
	case agentproto.ContextResource_OK, agentproto.ContextResource_OVERSIZE,
		agentproto.ContextResource_UNREADABLE, agentproto.ContextResource_INVALID,
		agentproto.ContextResource_EXCLUDED:
		return body, nil
	default:
		return body, xerrors.Errorf("resource %q: unknown status %d", r.Source, r.Status)
	}
}

func validateContextPluginName(r *agentproto.ContextResource) error {
	plugin, ok := r.Body.(*agentproto.ContextResource_Plugin)
	if !ok {
		return nil
	}
	name := plugin.Plugin.GetName()
	if name == "" {
		if r.Status == agentproto.ContextResource_OK {
			return xerrors.New("plugin name is required on an OK plugin resource")
		}
		return nil
	}
	return workspacesdk.ValidatePluginName(name)
}

// marshalContextResourceBody returns the stored ProtoJSON body using proto
// field names. Readers use body_kind to select the message type. Empty
// variants encode as {}. Nested plugin resources are stored separately.
func marshalContextResourceBody(r *agentproto.ContextResource) ([]byte, error) {
	var payload proto.Message
	switch b := r.Body.(type) {
	case *agentproto.ContextResource_InstructionFile:
		payload = b.InstructionFile
	case *agentproto.ContextResource_Skill:
		payload = b.Skill
	case *agentproto.ContextResource_McpConfig:
		payload = b.McpConfig
	case *agentproto.ContextResource_McpServer:
		payload = b.McpServer
	case *agentproto.ContextResource_AcpHarness:
		payload = b.AcpHarness
	case *agentproto.ContextResource_Plugin:
		// Nested resources have their own bodies and count separately.
		payload = &agentproto.PluginBody{
			Name:        b.Plugin.GetName(),
			Version:     b.Plugin.GetVersion(),
			Description: b.Plugin.GetDescription(),
		}
	case nil:
		// Even failed resources need a typed body so coderd can store their kind.
		return nil, xerrors.Errorf("missing body variant; status %s requires a typed body", r.Status)
	default:
		return nil, xerrors.Errorf("unsupported body variant %T", r.Body)
	}
	body, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(payload)
	if err != nil {
		return nil, xerrors.Errorf("marshal body: %w", err)
	}
	return body, nil
}
