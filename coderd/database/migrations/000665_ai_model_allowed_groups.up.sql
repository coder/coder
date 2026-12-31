-- Targets of the composite foreign keys below, so an allowlist entry can only
-- pair a model and a group of the same organization.
ALTER TABLE ai_models
    ADD CONSTRAINT ai_models_id_organization_id_key UNIQUE (id, organization_id);
ALTER TABLE groups
    ADD CONSTRAINT groups_id_organization_id_key UNIQUE (id, organization_id);

CREATE TABLE ai_model_allowed_groups (
    ai_model_id     UUID        NOT NULL,
    group_id        UUID        NOT NULL,
    organization_id UUID        NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (ai_model_id, group_id),
    FOREIGN KEY (ai_model_id, organization_id)
        REFERENCES ai_models (id, organization_id) ON DELETE CASCADE,
    -- Deleting a group removes it from every allowlist.
    FOREIGN KEY (group_id, organization_id)
        REFERENCES groups (id, organization_id) ON DELETE CASCADE
);

COMMENT ON TABLE ai_model_allowed_groups IS 'Group allowlist of an AI Governance model. Members of a listed group may use the model through AI Gateway in the model''s organization. An empty allowlist means only users with the unrestricted organization role can use the model. A retired model keeps its entries.';

-- Serves the lookup of the models a group is allowed to use.
CREATE INDEX idx_ai_model_allowed_groups_group_id
    ON ai_model_allowed_groups (group_id);
