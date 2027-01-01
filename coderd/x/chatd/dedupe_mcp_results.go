package chatd

import (
	"charm.land/fantasy"

	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/codersdk"
)

// dedupeMCPResults applies the chat-dedupe-mcp-results experiment to the MCP
// tools of a turn. Only new results are affected, so toggling it never rewrites
// the prompt history.
func dedupeMCPResults(tools []fantasy.AgentTool, experiments turnExperiments) {
	for _, tool := range tools {
		deduper, ok := tool.(mcpclient.ResultDeduper)
		if ok && experiments.apply(codersdk.ExperimentChatDedupeMCPResults, chatloop.ExperimentArmOn) {
			deduper.DedupeResults()
		}
	}
}
