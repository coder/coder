# Patches applied to the raw models.dev api.json before aibridgepricesgen
# consumes it. The Makefile pipes the fetched payload through this filter
# (jq -f scripts/aibridgepricesgen/overrides.jq) and every generated output
# (prices.json, knownModelsGenerated.json and capabilities.json) reads the
# patched snapshot.
#
# Every patch guards its assumption about upstream, so a stale override
# fails the pipeline loudly instead of silently patching nothing.

# gemini-4-argon: models.dev lists 32,768 output tokens, but Google documents
# 65,536 as the default synchronous limit. The limit includes thinking tokens,
# so the lower value cuts long coding turns short.
# Ref: https://ai.google.dev/gemini-api/docs/models/gemini-4-argon
if (.google.models | has("gemini-4-argon") | not) then
    error("overrides.jq: google/gemini-4-argon gone from upstream; drop its output pin")
  elif .google.models."gemini-4-argon".limit.output != 32768 then
    error("overrides.jq: google/gemini-4-argon output limit changed upstream; review or drop its output pin")
  else
    .google.models."gemini-4-argon".limit.output = 65536
  end

# gemini-4-carbon: same models.dev gap as gemini-4-argon above.
# Ref: https://ai.google.dev/gemini-api/docs/models/gemini-4-carbon
| if (.google.models | has("gemini-4-carbon") | not) then
    error("overrides.jq: google/gemini-4-carbon gone from upstream; drop its output pin")
  elif .google.models."gemini-4-carbon".limit.output != 32768 then
    error("overrides.jq: google/gemini-4-carbon output limit changed upstream; review or drop its output pin")
  else
    .google.models."gemini-4-carbon".limit.output = 65536
  end

# gemini-3.5-transcribe and gemini-transcribe-1: not listed on models.dev.
# Both answer a chat completion, and both reject a thinking config with HTTP
# 400 "Thinking is not enabled for this model" (verified live 2026-12-14).
# Record that they do not reason, so Coder Agents sends them none.
| reduce [
    {id: "gemini-3.5-transcribe", name: "Gemini 3.5 Transcribe"},
    {id: "gemini-transcribe-1", name: "Gemini Transcribe 1"}
  ][] as $model (.;
    if (.google.models | has($model.id)) then
      error("overrides.jq: google/\($model.id) now present upstream; review and drop the injection")
    else
      .google.models[$model.id] = ($model | .reasoning = false)
    end
  )

# claude-mythos-5: not listed on models.dev. Anthropic documents it as sharing
# claude-fable-5's specs and pricing, so inject it as a copy with its own
# id and display name.
# Ref: https://platform.claude.com/docs/en/about-claude/pricing#model-pricing
| if (.anthropic.models | has("claude-fable-5") | not) then
    error("overrides.jq: claude-fable-5 gone from upstream; the claude-mythos-5 copy has no source")
  elif (.anthropic.models | has("claude-mythos-5")) then
    error("overrides.jq: claude-mythos-5 now present upstream; drop the injection")
  else
    .anthropic.models."claude-mythos-5" = (
      .anthropic.models."claude-fable-5"
      | .id = "claude-mythos-5"
      | .name = "Claude Mythos 5"
    )
  end

# claude-mythos-5-1: same situation as claude-mythos-5. Anthropic prices it
# identically to claude-fable-5-1 (including the reduced cache-read rate),
# so inject it as a copy with its own id and display name.
# Ref: https://platform.claude.com/docs/en/about-claude/pricing#model-pricing
| if (.anthropic.models | has("claude-fable-5-1") | not) then
    error("overrides.jq: claude-fable-5-1 gone from upstream; the claude-mythos-5-1 copy has no source")
  elif (.anthropic.models | has("claude-mythos-5-1")) then
    error("overrides.jq: claude-mythos-5-1 now present upstream; drop the injection")
  else
    .anthropic.models."claude-mythos-5-1" = (
      .anthropic.models."claude-fable-5-1"
      | .id = "claude-mythos-5-1"
      | .name = "Claude Mythos 5.1"
    )
  end

# claude-mythos-5-2: same situation as claude-mythos-5. Anthropic prices it
# identically to claude-fable-5-2, so inject it as a copy with its own id and
# display name.
# Ref: https://platform.claude.com/docs/en/about-claude/pricing#model-pricing
| if (.anthropic.models | has("claude-fable-5-2") | not) then
    error("overrides.jq: claude-fable-5-2 gone from upstream; the claude-mythos-5-2 copy has no source")
  elif (.anthropic.models | has("claude-mythos-5-2")) then
    error("overrides.jq: claude-mythos-5-2 now present upstream; drop the injection")
  else
    .anthropic.models."claude-mythos-5-2" = (
      .anthropic.models."claude-fable-5-2"
      | .id = "claude-mythos-5-2"
      | .name = "Claude Mythos 5.2"
    )
  end

# Copilot does not charge for background utility calls using GPT-4o mini,
# GPT-4o, or GPT-4.1, so record zero prices for these models.
# Ref: https://docs.github.com/en/copilot/concepts/models/utility-models#list-of-utility-models
#
# Keep GPT-5.4 nano's upstream rates: utility calls are unbilled, but other
# usage has published prices. The model ID alone cannot distinguish them.
# Ref: https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing#openai
| if (has("github-copilot") | not) then
    error("overrides.jq: github-copilot missing upstream; update the utility model overrides")
  else
    reduce [
      {id: "gpt-4o-mini", name: "GPT-4o mini"},
      {id: "gpt-4o", name: "GPT-4o"},
      {id: "gpt-4.1", name: "GPT-4.1"}
    ][] as $model (.;
      if (."github-copilot".models | has($model.id)) then
        error("overrides.jq: github-copilot/\($model.id) now present upstream; review and drop the injection")
      else
        ."github-copilot".models[$model.id] = (
          $model | .cost = {input: 0, output: 0, cache_read: 0, cache_write: 0}
        )
      end
    )
  end

# Mapping of provider names on models.dev to our own names
# Ref. table definition for ai_provider_type
# amazon-bedrock -> bedrock
# github-copilot -> copilot
| if (has("amazon-bedrock") | not) then
   error("overrides.jq: amazon-bedrock not present upstream; drop or update the rename")
else
  .bedrock = ."amazon-bedrock" | del(."amazon-bedrock")
end
| if (has("github-copilot") | not) then
   error("overrides.jq: github-copilot not present upstream; drop or update the rename")
else
  .copilot = ."github-copilot" | del(."github-copilot")
end

# Bedrock global profiles use Claude API rates. Base and US IDs carry
# the 10% regional premium. Fill the gap until models.dev lists them.
# Ref: https://platform.claude.com/docs/en/about-claude/pricing#cloud-platform-pricing
# Ref: https://platform.claude.com/docs/en/build-with-claude/claude-on-amazon-bedrock-legacy#api-model-ids
| reduce ("claude-opus-5-6", "claude-sonnet-5-6") as $model (.;
    (.anthropic.models[$model] // error("overrides.jq: anthropic/\($model) missing upstream")) as $source
    | reduce [
        {prefix: "global.", suffix: " (Global)"},
        {prefix: "us.", suffix: " (US)"},
        {prefix: "", suffix: ""}
      ][] as $profile (.;
        ($profile.prefix + "anthropic." + $model) as $id
        | if (.bedrock.models | has($id)) then
            error("overrides.jq: bedrock/\($id) now present upstream; drop the injection")
          else
            .bedrock.models[$id] = ($source
              | .id = $id
              | .name += $profile.suffix
              | if $profile.prefix == "global." then . else .cost |= map_values(. * 1.1) end
            )
          end
      )
  )
