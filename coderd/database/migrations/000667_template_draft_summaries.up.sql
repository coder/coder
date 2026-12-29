ALTER TABLE template_drafts
	ADD COLUMN proposal_summary text NOT NULL DEFAULT '',
	ADD COLUMN accepted_summaries text[] NOT NULL DEFAULT '{}';

COMMENT ON COLUMN template_drafts.proposal_summary IS 'One sentence from the agent that says what the waiting proposal does.';
COMMENT ON COLUMN template_drafts.accepted_summaries IS 'The summaries of the proposals the user accepted, oldest first. The suggested version message is built from them.';
