package chatd

import (
	"context"
	"encoding/json"
	"sync"

	"charm.land/fantasy"
	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/codersdk"
)

// turnExperiments decides the user-scoped experiments of one step and keeps the
// arm of each one it decided.
//
// To add an experiment, list it in codersdk.ExperimentsUserScoped, keep its code
// in its own file, and guard the call to it with apply. The metrics pick it up
// from the list. To adopt it for everyone, remove the guard and the list entry.
type turnExperiments struct {
	enabled func() codersdk.Experiments
	arms    chatloop.ExperimentArms
}

// newTurnExperiments resolves the owner's experiments on first use and keeps
// the result, so one step reads the rules at most once and never mixes two
// versions of them.
func (p *Server) newTurnExperiments(ctx context.Context, ownerID uuid.UUID) turnExperiments {
	return turnExperiments{
		enabled: sync.OnceValue(func() codersdk.Experiments {
			if p.userExperiments == nil {
				return nil
			}
			return p.userExperiments(ctx, ownerID)
		}),
		arms: chatloop.ExperimentArms{},
	}
}

// apply reports whether the experiment is on, and records the arm of the turn:
// variant when it is on, the baseline otherwise. Call it only when the variant
// could change the turn, so that both arms cover the same kind of turns. It is
// not safe for concurrent use.
func (e turnExperiments) apply(experiment codersdk.Experiment, variant string) bool {
	on := e.enabled().Enabled(experiment)
	if !on {
		variant = chatloop.ExperimentArmBaseline
	}
	e.arms[experiment] = variant
	return on
}

// recordExperimentStep records an assistant step under the experiment arms of
// its turn. Calls must already have canonical tool names.
func (p *Server) recordExperimentStep(prepared turnEnvironment, step chatloop.PersistedStep) {
	if len(prepared.ExperimentArms) == 0 {
		return
	}
	model := prepared.Model.LanguageModel()
	var calls []chatloop.ExperimentToolCall
	for _, call := range withoutResolvedToolCalls(step.Content, chathooks.PendingToolCalls(step.Content)) {
		source := "mcp" // Also covers names that match no tool.
		switch {
		case prepared.BuiltinToolNames[call.ToolName]:
			source = "builtin"
		case prepared.DynamicToolNames[call.ToolName]:
			source = "dynamic"
		}
		calls = append(calls, chatloop.ExperimentToolCall{Source: source, Valid: toolCallMatchesSchema(prepared, call)})
	}
	p.metrics.RecordExperimentStep(model.Provider(), model.Model(), prepared.ExperimentArms, step.Usage, calls)
}

// toolCallMatchesSchema reports whether a call names a tool of the turn and
// its input satisfies the tool's schema. A schema that does not compile accepts
// any JSON input, because the model is not at fault.
func toolCallMatchesSchema(prepared turnEnvironment, call fantasy.ToolCallContent) bool {
	var input any
	if json.Unmarshal([]byte(call.Input), &input) != nil || prepared.portable.unresolved(call) {
		return false
	}
	for _, tool := range prepared.Tools {
		if info := tool.Info(); info.Name == call.ToolName {
			schema, err := compileToolInputSchema(info)
			return err != nil || schema.Validate(input) == nil
		}
	}
	return false
}
