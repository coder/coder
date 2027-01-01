package chatd

import (
	"charm.land/fantasy"

	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/codersdk"
)

// filterMCPResults applies the chat-filter-mcp-results experiment to the MCP
// tools of a turn. Call it before the tools are described to the model.
func filterMCPResults(tools []fantasy.AgentTool, experiments turnExperiments) {
	for _, tool := range tools {
		filterer, ok := tool.(mcpclient.ResultFilterer)
		if ok && filterer.CanFilterResults() && experiments.apply(codersdk.ExperimentChatFilterMCPResults, chatloop.ExperimentArmOn) {
			filterer.FilterResults()
		}
	}
}
