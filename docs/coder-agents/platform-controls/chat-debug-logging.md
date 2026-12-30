---
title: Chat debug logging
description: Record detailed traces of each Coder Agents chat turn to troubleshoot agent behavior.
---

Records a detailed trace of each chat turn for troubleshooting: the normalized request sent to the large language model (LLM) provider, the full response, token usage, retry attempts, and errors.

Full debug logging is off by default.
Four layers control whether it runs for a given chat:

1. **Deployment override.**

   Setting `CODER_CHAT_DEBUG_LOGGING_ENABLED=true` (or `--chat-debug-logging-enabled` at server start) forces debug logging on for every chat.
   The **Let users record full chat debug logs**, **Record unexpected chat errors**, and **Record full debug logs for my chats** toggles become read-only.
1. **Runtime admin gate.**

   With the deployment override unset, the **Let users record full chat debug logs** toggle decides whether users can opt in.
   Configure it under **Admin settings** > **AI** > **Coder Agents** > **Lifecycle**, or at `GET/PUT /api/v2/chats/config/debug-logging`.
1. **Per-user toggle.**

   Users with the admin gate enabled can turn debug logging on for their own chats from **Agents** > **Settings** > **General** under **Record full debug logs for my chats**.
   The endpoint `PUT /api/v2/chats/config/user-debug-logging` returns `409 Conflict` if the deployment override is active and `403 Forbidden` if the admin has not enabled user opt-in.
1. **Administrator overrides.**

   Owners can turn debug logging on for every chat of one user, or for a single chat, regardless of the runtime admin gate and the user's own toggle.
   Use `PUT /api/v2/users/{user}/chat-debug-logging` or `PUT /api/v2/chats/{chat}/debug-logging` with `{"enabled": true}`.
   Send the same request with `{"enabled": false}` to remove the override.
   Removing an override doesn't turn off debug logging that another layer turns on, such as the user's own toggle.
   `{user}` accepts a username or user ID.
   Both endpoints return `409 Conflict` if the deployment override is active.
   `GET` on the same paths returns `enabled` and `forced_by_deployment`.
   A user override covers the user's subagent chats, but a chat override covers only that chat.
   The user's own toggle doesn't show an override, and Coder doesn't record override changes in the audit log.
   Changing an override requires permission to update deployment configuration, which only the Owner role has.
   Custom roles can't grant it.

> [!IMPORTANT]
> Debug logs can contain sensitive content from prompts, responses, tool calls, and errors.
> Treat them with the same care as conversation history.
> Anyone who can read a chat can fetch its debug runs through the API: the user who created it, users and groups the chat is [shared](../chat-sharing.md) with, Owners anywhere in the deployment, and Organization Admins in the chat's organization.

You can add a **Debug** tab to the right panel of any chat you can open.
The tab starts hidden: open the **Add panel** menu (the arrow next to **+** at the end of the right panel's tabs) and select **Debug**.
Coder records full runs only for chats where the deployment override, the chat owner's own toggle, or an administrator override turns debug logging on.
Otherwise, if error recording is on, Coder records a run only when a model call in a chat turn fails with an unexpected error, so the tab can be empty.
The tab lists recent debug runs and lets you expand a run into its per-step request, response, token usage, retry attempts, errors, and policy metadata.

An error run holds one step per failed model call, with the error message and, for provider errors, the HTTP status, but no request or response bodies.
Coder skips errors with a known cause, such as the following:

- Authentication errors
- Configuration errors
- Usage limit errors
- Rate limit errors
- Provider overloaded errors
- Provider unavailable errors
- Content filter errors
- Timeout errors

Coder also skips cancellations.
A completed run with failed steps means the turn recovered after a retry.

Error recording is on by default.
To turn it off, use the **Record unexpected chat errors** toggle under **Admin settings** > **AI** > **Coder Agents** > **Lifecycle**, or `PUT /api/v2/chats/config/debug-error-capture` with `{"enabled": false}`.
The setting doesn't affect full debug logging, and Coder records each change in the [audit log](../../admin/security/audit-logs.md).

## Export debug logs

You can export the same captured debug data from the UI:

1. Navigate to **Agents**.
1. Open a chat that has debug runs.
1. If the right panel has no **Debug** tab, select **Add panel** > **Debug** at the end of the panel's tabs.
1. Select the **Debug** tab.
1. Select **Export debug logs** to download the chat's recent debug runs as JSON.

   To download one run instead, expand the run and select **Export this run**.

The chat-level export includes the full run detail for the runs returned by the debug run list endpoint.
The current list endpoint returns up to 100 of the newest runs.

### API access

> [!NOTE]
> These endpoints are experimental and might change in a future release.

The same data is available through the API:

- `GET /api/experimental/chats/{chat}/debug/runs` lists the most recent runs for a chat (up to 100, newest first).
- `GET /api/experimental/chats/{chat}/debug/runs/{debugRun}` returns a single run with all of its steps, including normalized request and response bodies.

Fetch a single run and save it as JSON:

```sh
export CODER_URL="https://coder.example.com"
export CODER_SESSION_TOKEN="$(coder login token)"
export CHAT_ID="00000000-0000-0000-0000-000000000000"
export RUN_ID="11111111-1111-1111-1111-111111111111"

curl -fsS \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  "$CODER_URL/api/experimental/chats/$CHAT_ID/debug/runs/$RUN_ID" \
  | jq . > "coder-agents-debug-run-$RUN_ID.json"
```

Fetch every run returned by the list endpoint and save a chat-level export.
Using the same `CODER_URL`, `CODER_SESSION_TOKEN`, and `CHAT_ID` variables from above:

```sh
RUN_IDS=$(curl -fsS \
  -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  "$CODER_URL/api/experimental/chats/$CHAT_ID/debug/runs" \
  | jq -r '.[].id') || {
  echo "Failed to list debug runs" >&2
  exit 1
}

RUN_EXPORTS=$(mktemp)
trap 'rm -f "$RUN_EXPORTS"' EXIT

for RUN_ID in $RUN_IDS; do
  curl -fsS \
    -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
    "$CODER_URL/api/experimental/chats/$CHAT_ID/debug/runs/$RUN_ID" \
    >> "$RUN_EXPORTS" || {
      echo "Failed to fetch debug run $RUN_ID" >&2
      exit 1
    }
  echo >> "$RUN_EXPORTS"
done

jq -s \
  --arg chat_id "$CHAT_ID" \
  --arg exported_at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  '{
    version: 1,
    scope: "chat",
    exported_at: $exported_at,
    chat_id: $chat_id,
    run_count: length,
    limited_to_most_recent: 100,
    runs: .
  }' "$RUN_EXPORTS" > "coder-agents-debug-chat-$CHAT_ID.json"
```

Debug runs are stored alongside the chat and are removed when the parent conversation is deleted (manually, by retention, or by chat purge).
See [Data Retention](./chat-retention.md) for the conversation retention controls.
