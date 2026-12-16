package foundations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// TemplateJobOutputs is what the job of a template version import or dry-run
// gets of a foundation's outputs.
type TemplateJobOutputs struct {
	// BuildNumber is the number of the build that the outputs are read from.
	// It is 0 when the foundation has no successful Apply.
	BuildNumber int32
	// Applied is true when that build is the foundation's applied build.
	Applied bool
	// Outputs are the outputs that the build stores, ordered by name, each
	// with its stored type and sensitivity. An output of the applied build
	// that is not sensitive has its stored value. Every other output has the
	// zero value of its type.
	Outputs []*sdkproto.FoundationOutput
}

// ReadTemplateJobOutputs returns the outputs that the job of a template
// version import or dry-run gets from the foundation: those of its applied
// build, or, when it has none, those of its newest successful Apply. A deleted
// foundation has no applied build.
func ReadTemplateJobOutputs(ctx context.Context, db database.Store, foundation database.Foundation) (TemplateJobOutputs, error) {
	applied, err := templateJobAppliedBuild(ctx, db, foundation)
	if err != nil {
		return TemplateJobOutputs{}, err
	}
	var build database.FoundationBuild
	if applied.Valid {
		build, err = db.GetFoundationBuildByID(ctx, applied.UUID)
		if err != nil {
			return TemplateJobOutputs{}, xerrors.Errorf("get build %s: %w", applied.UUID, err)
		}
	} else {
		build, err = db.GetLatestSucceededFoundationApplyByFoundationID(ctx, foundation.ID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return TemplateJobOutputs{}, nil
			}
			return TemplateJobOutputs{}, xerrors.Errorf("get newest successful apply of foundation %s: %w", foundation.ID, err)
		}
	}
	row, err := db.GetFoundationBuildOutputsByID(ctx, build.ID)
	if err != nil {
		return TemplateJobOutputs{}, xerrors.Errorf("get outputs of build %s: %w", build.ID, err)
	}
	stored, err := ParseOutputs(row.Outputs)
	if err != nil {
		return TemplateJobOutputs{}, xerrors.Errorf("parse outputs of build %s: %w", build.ID, err)
	}
	result := TemplateJobOutputs{BuildNumber: build.BuildNumber, Applied: applied.Valid}
	for _, output := range stored {
		value := output.Value
		if output.Sensitive || !applied.Valid {
			value, err = zeroValue(output.Type)
			if err != nil {
				return TemplateJobOutputs{}, xerrors.Errorf("zero value of output %q of build %s: %w", output.Name, build.ID, err)
			}
		}
		result.Outputs = append(result.Outputs, &sdkproto.FoundationOutput{
			Name:      output.Name,
			Type:      output.Type,
			Sensitive: output.Sensitive,
			Value:     value,
		})
	}
	return result, nil
}

// templateJobAppliedBuild returns the foundation's applied build. A deleted
// foundation has none.
func templateJobAppliedBuild(ctx context.Context, db database.Store, foundation database.Foundation) (uuid.NullUUID, error) {
	if foundation.Deleted {
		return uuid.NullUUID{}, nil
	}
	summary, err := SummaryByID(ctx, db, foundation.ID)
	if err != nil {
		return uuid.NullUUID{}, err
	}
	return summary.AppliedBuildID, nil
}

// zeroValue returns the zero value, as JSON, of the Terraform type that typ
// holds in the JSON encoding of cty. A type that has no zero value, or that
// is not known, gives null.
func zeroValue(typ json.RawMessage) (json.RawMessage, error) {
	raw, err := json.Marshal(zeroOf(typ))
	if err != nil {
		return nil, xerrors.Errorf("marshal zero value: %w", err)
	}
	return raw, nil
}

// zeroOf returns the zero value of the Terraform type that typ holds in the
// JSON encoding of cty, or nil for a type that has none or is not known.
// Lists and sets are empty, maps are empty objects, and objects and tuples
// hold the zero value of each attribute or element.
func zeroOf(typ json.RawMessage) any {
	var primitive string
	if err := json.Unmarshal(typ, &primitive); err == nil {
		switch primitive {
		case "string":
			return ""
		case "number":
			return 0
		case "bool":
			return false
		default:
			// "dynamic" has no zero value, and no other name is a type.
			return nil
		}
	}
	var form []json.RawMessage
	if err := json.Unmarshal(typ, &form); err != nil || len(form) < 2 {
		return nil
	}
	var kind string
	if err := json.Unmarshal(form[0], &kind); err != nil {
		return nil
	}
	switch {
	case (kind == "list" || kind == "set") && len(form) == 2:
		return []any{}
	case kind == "map" && len(form) == 2:
		return map[string]any{}
	case kind == "object" && len(form) <= 3:
		// The third element, when present, names the optional attributes.
		var attributes map[string]json.RawMessage
		if err := json.Unmarshal(form[1], &attributes); err != nil || attributes == nil {
			return nil
		}
		zero := make(map[string]any, len(attributes))
		for name, attributeType := range attributes {
			zero[name] = zeroOf(attributeType)
		}
		return zero
	case kind == "tuple" && len(form) == 2:
		var elements []json.RawMessage
		if err := json.Unmarshal(form[1], &elements); err != nil || elements == nil {
			return nil
		}
		zero := make([]any, 0, len(elements))
		for _, elementType := range elements {
			zero = append(zero, zeroOf(elementType))
		}
		return zero
	default:
		return nil
	}
}
