---
title: AI Governance cost control
description: Configure AI Gateway budgets, enforcement, notifications, and spend reporting.
state: [premium]
---

> [!NOTE]
> AI Gateway is part of [AI Governance](../index.md), which is included with a Premium license.

AI Governance Cost Control governs AI spend in two complementary ways:

- **Enforcement** stops a user's requests routed via AI Gateway once their spend reaches their budget.
- **Reporting** shows what each user and group has approximately spent in the current budget period.

AI Governance Cost Control requires:

- Coder v2.36 or later.
- AI Gateway [enabled and configured](../connect/setup.md) with at least one provider.

> [!NOTE]
> AI Governance Cost Control reports approximate spend rather than billed cost.
> These figures will not match your provider invoices exactly.
> For details, visit [How spend is calculated](#how-spend-is-calculated).

These terms appear throughout this page and in the Coder dashboard:

| Term                  | What it means                                                                                                      | Where it is set                        |
|-----------------------|--------------------------------------------------------------------------------------------------------------------|----------------------------------------|
| **Budget period**     | The window spend accumulates in before it resets. Defaults to the Coordinated Universal Time (UTC) calendar month. | Deployment settings                    |
| **Budget policy**     | The rule that selects a user's effective group. Defaults to the highest budget.                                    | Deployment settings                    |
| **Group budget**      | A spend limit granted to each member of a group.                                                                   | **Groups** > {group} > **Settings**    |
| **User override**     | A spend limit for one user that supersedes their group budget.                                                     | **Groups** > {group} > **Members** tab |
| **Effective group**   | The group that supplies a user's budget and has their spend associated with it.                                    | Resolved automatically                 |
| **Approximate spend** | A user's approximate spend in the current budget period.                                                           | Calculated from usage                  |

## Deployment settings

Two deployment-wide settings govern budget resolution and the reset window.
Each accepts a single value today.

| Setting       | Flag                 | Environment variable     | Supported values | Default   |
|---------------|----------------------|--------------------------|------------------|-----------|
| Budget policy | `--ai-budget-policy` | `CODER_AI_BUDGET_POLICY` | `highest`        | `highest` |
| Budget period | `--ai-budget-period` | `CODER_AI_BUDGET_PERIOD` | `month`          | `month`   |

- **Budget policy** determines which budget wins when a user belongs to more than one budgeted group.
  `highest` selects the largest.
- **Budget period** sets the reset window.
  `month` is the UTC calendar month, so spend resets at 00:00 UTC on the first day of each month.

These settings are deployment-wide.

## Budget

**Every user's spend is recorded against a group.**
A user only has a budget when one is set on a group they belong to, or when they are given a user override.

> [!NOTE]
> When AI Governance Cost Control is first deployed, users have **unlimited spend** until an administrator sets budgets.
> Their spend is recorded against the `Everyone` group.

### Group budget

Setting a group budget requires the Owner, User Admin, Organization Admin, or Organization User Admin role.
Refer to [Groups and roles](../../admin/users/groups-roles.md) for the deployment roles.
The [Organization roles](../../admin/users/groups-roles.md#organization-roles) section covers the organization roles.

A group budget applies to each member individually rather than to the group as a whole.
For example, if a group has ten members and a budget of $200 United States dollars (USD), each member can spend $200 USD and the group has a total spend limit of $2,000 USD.

1. Go to **Groups** and select a group.
1. Select **Settings**.
1. Under **AI budget**, set **Monthly limit per member**.
1. Select **Save**.

![Group AI budget settings](../../images/aibridge/group-ai-budget.png)

Budget values behave as follows:

- An empty field means no budget is set.
  The field displays `no budget`.
- `$0 USD` blocks every request routed via AI Gateway from members whose effective group is this group.
- The maximum is `$1,000,000 USD` per member per budget period.

Note: Members who belong to other groups with budgets are still governed by whichever group the budget policy selects.
See [Effective group resolution](#effective-group-resolution).

### User override

Adding or removing an override requires the Owner or User Admin [role](../../admin/users/groups-roles.md).
Other administrator roles can view overrides but cannot change them.

Override a group budget when one user needs a different limit from the rest of their group.

1. Go to **Groups**, select a group, then open the **Members** tab.
1. Find the member to apply the override to, open their action menu, and select **Manage AI budget**.
1. Enable **Override group budget**.
1. Set **Custom monthly budget**, then choose the group in **Budget assigned to**.
1. Select **Update**.

![User AI budget override](../../images/aibridge/user-override-ai-budget.png)

Overrides behave as follows:

- A user can have only one override at a time.
- An override applies to requests in the organization of its assigned group, where it supersedes every group budget the user belongs to.
  It doesn't apply to requests in other organizations.
  For details, refer to [Request organization](./request-organization.md#effective-group-and-budget).
- Spend is always attributed to a group, so an override must name the assigned group.
  This group can be different from the group selected in the **Members** tab.
  The user must belong to the assigned group.
- The `$0 USD` to `$1,000,000 USD` range applies to overrides as well.
- Disabling **Override group budget** removes the override and returns the user to the budget of their [effective group](#effective-group-resolution).

### Effective group resolution

A user can belong to several groups that have budgets, and can also hold an override.
AI Gateway assigns each request to one organization, then resolves a single effective group for the request within that organization, in this order:

1. The user's [override](#user-override) takes precedence over every group budget.
1. Otherwise, the [budget policy](#deployment-settings) selects one of the user's groups.

   The default policy, `highest`, selects the group with the largest budget.
1. If none of those groups has a budget, the user has *effectively* unlimited spend.

   Their spend is recorded against the organization's `Everyone` group.

When a request authenticates with a workspace session token or comes from a Coder Agents chat, only the user's groups in that organization count.
When it comes from any other client, AI Gateway resolves the effective group across all of the user's organizations, and the request takes that group's organization.
For the full rules, refer to [Request organization](./request-organization.md).

> [!NOTE]
> Groups with identical budgets are ranked by the organization membership the user joined first, then by group ID.
> To see the effective group resolved across all of a user's organizations, see [Monitor spend](#monitor-spend).

Recorded spend is immutable.
Changing which budget applies to a user affects future requests only: spend that Coder has already recorded stays with the group it was attributed to, so a user's history can span several groups.
The effective group is resolved at request time, so changing a group budget can change which group applies to a user on future requests.

## How enforcement works

AI Gateway checks each request before forwarding it upstream.
The check compares the user's spend in the current budget period with the budget that applies to the request:

- Spend below the budget: the request proceeds.
- Spend at or above the budget: AI Gateway rejects the request with a message that describes the issue, in the error format of the provider API the client calls, with the error code `budget_exceeded`.
  Requests to the Anthropic Messages API get `402 Payment Required` with the error type `billing_error`.
  Requests to OpenAI-compatible APIs get `429 Too Many Requests` with the error type `insufficient_quota`.
  Both responses set `X-Should-Retry: false`, so clients don't retry a request that can't succeed until the budget changes.

Users without a budget have **unlimited spend**, so their requests proceed without enforcement.
A blocked user's access resumes when the budget period resets, when an administrator raises the budget, or when an override is added for a group in the request's organization.

> [!NOTE]
> Enforcement is approximate.
> A request's cost is known only after the provider response reaches AI Gateway, so concurrent in-flight requests can carry a user slightly past their budget.
> Subsequent requests are blocked after the recorded spend reaches the budget.

### Notifications

The first time a user's spend crosses a threshold within a budget period, Coder notifies the user and deployment-wide Owners and User Admins, excluding the affected user:

| Threshold | User notification              | Admin notification                       |
|-----------|--------------------------------|------------------------------------------|
| 85%       | You're approaching your budget | `<username>` is approaching their budget |
| 100%      | You've reached your budget     | `<username>` has reached their budget    |

- A single expensive request can cross both thresholds at once.
- Budgets of `$0 USD` and unpriced usage cross no thresholds.
- Notifications are informational.
  Enforcement does not depend on them.

Owners also receive **Missing AI Model Prices** weekly, listing models used in the past week that have no price.

For delivery methods, see [Notifications](../../admin/monitoring/notifications/index.md).

## How spend is calculated

Coder multiplies the token usage of each request by the published price of its model.
Prices come from a curated [models.dev](https://models.dev) snapshot that ships with every Coder release, so no configuration is required.

When the prompt of a request is over the long-context size of its model, every token of that request uses the long-context price.
The prompt size counts the input, cache read, and cache write tokens of the request.
When a model has more than one long-context size, the largest size that the prompt is over applies.
A long-context price that isn't set uses the base price, except a long-context 1-hour cache write price, which uses the long-context cache write price.
A cache write with a 1-hour TTL costs twice the input price on Claude models served through Anthropic, Amazon Bedrock, or GitHub Copilot.
Other providers don't report 1-hour cache writes, so every cache write of their requests uses the cache write price.

Coder prices a request by the model the client requested.
When that model has no price, Coder uses the price of the model the provider reports serving, for example when the provider resolves an alias to a specific model.
Coder uses the first price it finds, in this order:

1. The price of the requested model in the [request's organization](./request-organization.md).
1. A custom price for the requested model.
1. The default price for the requested model.
1. The price of the model the provider reports in the request's organization.
1. A custom price for the model the provider reports.
1. The default price for the model the provider reports.

A price for the requested model always takes precedence, even when the model the provider reports has a custom price.

An organization price belongs to one configured provider, so it applies only to requests that provider serves.
It holds only the input, output, cache read, and cache write prices.
Coder uses it as a whole, the same as a custom price, so for a model with an organization price:

- A long prompt uses the organization price, because an organization price has no long-context prices.
- A 1-hour cache write uses the organization's cache write price, because an organization price has no 1-hour cache write price.
- A price that the organization price leaves unset counts as zero.
  It isn't filled in from the custom or default price.

Spend accumulates only from the moment v2.36 is deployed.
Upgrading mid-month therefore produces a partial first period.

To see the prices this deployment uses, list them.
The `source` column reports whether each is a default price or a custom price set on this deployment:

```sh
coder exp ai-model-prices list
```

A custom price takes precedence over its default, so it is the one listed.
To see the default for such a model, filter to it:

```sh
coder exp ai-model-prices list --source default
```

Default prices come from the price book that ships with each Coder release.
To see the price book for a release:

```text
https://github.com/coder/coder/blob/release/<VERSION>/coderd/aibridge/prices/data/prices.json
```

Replace `<VERSION>` with a Coder minor version, for example `2.36`.

To use your own price for any of these models, see [Configure model prices](#configure-model-prices).

> [!IMPORTANT]
> Spend is an approximation.
> It can differ from what the provider bills, and some usage does not count toward it at all:
>
> - Default prices are list prices.
>   A custom price brings spend closer to the rates a deployment actually pays, though billing rules that are not a per-token rate, such as committed-use discounts, cannot be represented.
> - A model with no price adds nothing to spend.
>   Its token usage is still recorded, but it never counts toward a limit, so a user who calls only unpriced models is effectively unlimited.
>   Setting a price for the model closes the gap.

Monitor `coder_ai_gateway_cost_control_unpriced_token_usage_records_total`, labeled by `provider`, `provider_type`, `model`, and `provider_model`, to detect unpriced usage.
`model` is the model the client requested, and `provider_model` is the model the provider reported, or empty when the provider didn't report one.
Set a price for either model under its `provider_type` to close the gap.
Any non-zero value means spend is under-counted.
Because the price book ships with the release, a newly launched model is unpriced until you upgrade Coder or set a price for it yourself.

Coder also notifies Owners weekly about models used in the past week that have no price.

### Configure model prices

Use the experimental `coder exp ai-model-prices` command to set model prices for your deployment.
It requires AI Governance, which is included with a Premium license, and the Owner [role](../../admin/users/groups-roles.md).
Run `coder exp ai-model-prices --help` for the full reference.

List the prices this deployment holds, optionally narrowed to one provider or model.
The `source` column reports whether a price is a default price (`default`) or one set on this deployment (`custom`):

```sh
coder exp ai-model-prices list --provider anthropic
```

List only the prices you have set:

```sh
coder exp ai-model-prices list --source custom
```

A listing reports one price per model, so an overridden model's default is not shown.
To see every price a model holds, both at once:

```sh
coder exp ai-model-prices list --source all
```

The table leaves out the 1-hour cache write price and the long-context prices.
To see them, add `--output json`, which reports them as `cache_write_1h_price` and `tiers`.

Price a single model.
Prices are micro-units per million tokens, so `3000000` is $3.00 per million tokens.
Use `null` for a price you do not have, and `0` to declare a model free:

```sh
coder exp ai-model-prices update --provider anthropic --model my-model \
  --input-price 3000000 --output-price 15000000 \
  --cache-read-price null --cache-write-price null
```

Price several models at once from a JSON document.
The document is an array of prices that uses the keys `coder exp ai-model-prices list --output json` prints, not the keys of the price book.
The 1-hour cache write price goes in `cache_write_1h_price`, and long-context prices go in `tiers`, in ascending `threshold_tokens` order:

```json
[
  {
    "provider": "anthropic",
    "model": "my-model",
    "input_price": 3000000,
    "output_price": 15000000,
    "cache_read_price": 300000,
    "cache_write_price": 3750000,
    "cache_write_1h_price": 6000000,
    "tiers": [
      {
        "threshold_tokens": 200000,
        "input_price": 6000000,
        "output_price": 22500000,
        "cache_read_price": 600000,
        "cache_write_price": 7500000,
        "cache_write_1h_price": 12000000
      }
    ]
  }
]
```

```sh
coder exp ai-model-prices update prices.json
```

> [!IMPORTANT]
>
> - Prices are not retroactive.
>   Usage recorded before you set a price stays unpriced, so past spend does not change.
> - A price you set takes precedence over the default and stays in effect across upgrades, so it does not pick up later price books.
>   It also replaces the default 1-hour and long-context prices, so set `cache_write_1h_price` and `tiers` on it too.
>   Set the 1-hour price with `--cache-write-1h-price` or in a JSON document.
>   Long-context prices can only be set from a JSON document.
>   An update that leaves out `cache_write_1h_price` or `tiers` clears that price.
> - A price is keyed by provider type and model, so every configured provider of that type shares it.
> - `openai-compat` providers cannot be priced.
>   They pass through to any upstream vendor, so a single price would be wrong for most of them.
> - This command is experimental and can change without notice.

## Monitor spend

Spend reporting is available in the Coder dashboard and as a CSV export.
Prometheus metrics report enforcement and pricing gaps.

### Dashboard

Visibility follows the viewer's role:

| Who                                                  | Sees                                                                 |
|------------------------------------------------------|----------------------------------------------------------------------|
| Every user                                           | Their own spend and budget, or unlimited state, in their avatar menu |
| Members of a group                                   | The group's spend and budget, and their own member row               |
| Owners, User Admins, and organization administrators | Spend and budgets for every group and every member                   |
| Readers of an organization's group members           | Organization totals and per-user spend on the **Spend** page         |

- The [**Spend** page](#spend-page) shows total and per-user AI Gateway spend for an organization.
- The **Groups** page compares each group's spend with the combined limits of the members it covers.
- The **Members** tab of a group reports each member's spend, their budget, and its source, labeled `Custom limit` for an override or `Group limit` for a group budget.
  If the effective group is another group in the same organization, the row shows `Budget managed by another group`.
  If the effective group is in a different organization, the row shows a dash and explains that the group is not visible there.
  Because the organization's `Everyone` group includes every member, its **Members** tab is a quick way to look up any user's effective group.
- The avatar menu reports the signed-in user's own spend for the budget period as `$<spend> / $<budget> USD`, or `$<spend> / Unlimited USD` when no budget applies.
  A user in more than one organization can choose an organization in the menu to see their spend and budget there, and the badge on their avatar follows that choice.
  Once spend reaches the budget, the menu shows `Limit exceeded` and the date the budget period ends, when AI requests resume.

Administrators can also use the [Get user AI spend](../../reference/api/enterprise.md#get-user-ai-spend) API endpoint to see a user's current effective group.
This endpoint resolves the effective group across all of the user's organizations, so it can be a group in a different organization.
To see the user's effective group, budget, and spend in each of their organizations that you can read, use the [Get user AI spend by organization](../../reference/api/enterprise.md#get-user-ai-spend-by-organization) API endpoint.
To see the budget and spend that apply to a user in one organization, use the [Get organization member AI spend](../../reference/api/enterprise.md#get-organization-member-ai-spend) API endpoint.
Users can read their own spend, and administrators can read the spend of a user whose membership in that organization they can read.

For a user in several organizations, some of these reports can differ from the budget that applied to a request.
Refer to [Where spend reports can differ](./request-organization.md#where-spend-reports-can-differ).

### Spend page

The **Spend** page shows the total AI Gateway spend for an organization and the spend of each user.
Usage of models without a [price](#configure-model-prices) isn't counted, so the total and per-user spend can be lower than the actual cost.

1. Go to **Admin settings** > **AI** > **Spend**.
1. If more than one organization is listed, select one.
1. Select a range of up to 31&nbsp;days.

The page has two tabs:

- **Overview** shows the total spend, the spend per day, the top spenders, and the models without a price.
- **Detailed report** shows each user's spend, with the providers, models, and clients they used.
  Users with usage of models without a price are flagged.
  Select **Run report** to build it, then **Export CSV** to download it.
  To see a breakdown for one user, open the menu on the user's row and select **Cost details**.

The page only covers days within the AI Gateway [data retention](../connect/setup.md#data-retention) period.

### Spend export

If you can read the organization's group members, you can export approximate spend for reporting and internal cost allocation.

```sh
curl -H "Coder-Session-Token: $CODER_SESSION_TOKEN" \
  "https://coder.example.com/api/v2/organizations/<organization>/ai/spend/export"
```

- Without parameters, the export covers the current budget period.
- To select a range, pass `period_start` and `period_end` together as Request for Comments (RFC) 3339 timestamps.
  A range can span at most 31&nbsp;days.
- Spend is attributed through each request's effective budget group, which falls back to the organization's `Everyone` group when no budget applies, so only usage recorded without any effective group is excluded.
- Each CSV row breaks spend down by user, group, model, provider, and client, with the underlying token counts.
  Usage without a recorded client is reported as `Unknown`.
- To narrow the export, pass `user_id`, `group_id`, `provider_name`, `model`, or `client`.
  Use `client=Unknown` for usage without a recorded client.
- New columns are only added at the end, so existing columns keep their position.

<!-- TODO(AIGOV-685): Restore once the per-user spend endpoint moves out of /api/experimental.
For programmatic per-user reporting, refer to the [List organization AI spend by user API reference](../../reference/api/enterprise.md#list-organization-ai-spend-by-user).
-->

### Prometheus Metrics

Prometheus metrics report blocked requests, users over budget, unpriced usage, and enforcement latency.
For the full metric list, including types and labels, see [Prometheus metrics](../../admin/integrations/prometheus.md).

## Migrate from Coder Agents Cost Control

In v2.36, AI Governance Cost Control replaces Coder Agents Cost Control.
The legacy Coder Agents Spend page is removed in v2.37.

> [!WARNING]
> Spend limits configured on the legacy Coder Agents Spend page are no longer enforced by Coder Agents.
> To enforce spend, set an AI Governance budget.

To migrate existing limits:

1. Before you upgrade to v2.37, record the default, group, and user limits from the legacy Coder Agents Spend page.
1. Recreate group limits as [group budgets](#group-budget).
1. Recreate per-user limits as [user overrides](#user-override).

Expect the following differences:

- No deployment-wide default exists.
  Each group that needs a limit requires its own budget.
- The UTC calendar month is the only period.
  Daily and weekly periods are not currently supported.
- Users in several budgeted groups receive the highest budget.
  Coder Agents Cost Control applied the lowest.
- Budgets cover priced AI Gateway traffic.
  Chat, IDE extensions, and CLI agents draw on the same budget when their provider and model are priced.
  See [How spend is calculated](#how-spend-is-calculated).
- Recorded spend does not carry over.
  Every user starts the first period at $0 USD.
- Coder Agents users who exceed their budget see a usage limit error in chat.
  The error details include the AI Governance budget limit.

## Cost controls without conversation content

Cost control reads none of the tables that store prompts, tool call arguments or model thoughts.
It depends only on the interception and token usage records, the model prices and the budget tables.

A deployment that wants budgets and spend reporting without retaining conversation content can therefore set [`--ai-gateway-disable-content-recording`](../connect/setup.md#disable-content-recording) and keep every cost control feature on this page.

> [!NOTE]
> [`--ai-gateway-retention`](../connect/setup.md#data-retention) can't do this.
> It purges the interception and token usage records too, so the **Spend** page and the spend export only cover the retention period.

## Next steps

- [Monitoring](../capture/monitoring.md)
- [Auditing AI sessions](../capture/ai-sessions.md)
- [AI Gateway API reference](../../reference/api/enterprise.md)
