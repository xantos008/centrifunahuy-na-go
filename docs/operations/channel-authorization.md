# Channel authorization

## Route slash-prefixed channels to namespaces

Enable `channel.patterns` and give each route a named namespace. Existing channels with a slash can change namespace when this switch is enabled. Inventory them before rolling out a route table.

```json
{
  "channel": {
    "patterns": true,
    "namespaces": [
      {"name": "team_members", "pattern": "/teams/:team/members", "allow_subscribe_for_client": true},
      {"name": "staff_members", "pattern": "/teams/staff/members"}
    ]
  }
}
```

Here, an authenticated client can subscribe to `/teams/ops/members`. The specific staff route takes precedence and uses its own permissions. Resolution prefers a complete static match. If a static branch ends too soon, the matcher tries the next matching variable branch. A prefix inside a segment can also be literal, as in `/users/id_:id`. Each variable must capture a nonempty value within one segment.

The matcher checks the entire channel including its leading and trailing slashes. An unmatched slash-prefixed channel gets error 102. In a pattern namespace, `channel_regex` checks the whole channel. Pattern namespaces are addressed by their matched paths. Other named namespaces keep their normal separator syntax. With the switch off, ordinary namespace lookup still applies.

Configuration validation rejects non-ASCII patterns, repeated variable names, unnamed variables, wildcards, double slashes and routes of identical shape. Only named namespaces can define a pattern. A failed reload keeps the active table. The proposed proxy capture map is tracked separately. [Proxy extension design](../architecture/adr/0033-channel-pattern-vars-in-proxies.md)

## Grant channel operations with CEL

Configure `subscribe_cel`, `publish_cel`, `history_cel` or `presence_cel` on a namespace or under `channel.without_namespace`. For example, on `/teams/:team/members` the subscription expression `'team' in labels && vars.team == labels.team` grants access to a connection carrying the matching team label. Keep other grant paths for that operation disabled when the expression should make the decision.

Each expression has access to `user`, `channel`, `subscribed`, `vars`, `labels` and object-valued connection `meta`. A subscription check sees `subscribed == false`. Missing maps are empty. A missing key, invalid metadata or any result other than boolean true grants no access. Presence and presence stats use the same expression. History and presence expressions apply to commands only. Positioning, recovery and join/leave requests on subscribe use the existing subscription options and permissions.

Cedrazeka compiles expressions before activating a configuration. A compile error rejects startup or preserves the previous configuration on reload. Each expression is limited to 4,096 UTF-8 bytes. Each evaluation gets 10,000 CEL cost units and a 10 ms deadline, shortened by caller cancellation. CEL accepts up to 64 KiB of JSON metadata and nesting through depth 64. Integer metadata retains integer precision. These are Cedrazeka limits. Other grants and the established proxy and token decisions keep their precedence.

## Grant operations to a connection or subscription

A signed connection JWT or a successful connect proxy result can grant operations across channels. The following example permits both subscription and publication on `news:local`, and subscription on the other matching channels.

```json
{
  "caps": [
    {"channels": ["news:*"], "match": "wildcard", "allow": ["sub"]},
    {"channels": ["news:local"], "allow": ["pub"]}
  ]
}
```

Omit `match` for an exact channel name. A wildcard covers the whole channel. Its `*` can span any number of characters, including slashes, and `?` matches one character. A regex uses Go's RE2 syntax and searches for a substring. Use anchors when the whole name must match. Matching rules combine their permissions. Cedrazeka accepts up to 256 rules and 256 total channel entries per connection, up to 1,024 bytes per entry and 64 KiB across entries. The baseline documents the three match modes. [Additional explorer mode under investigation](../research/open-questions.md)

A signed subscription JWT or an accepted subscribe proxy result grants operations for its own active subscription through `"allow": ["pub", "hst", "prs"]`. Here `pub` grants publication, `hst` grants history and `prs` grants presence and presence stats. The last two also authorize requested positioning or recovery and requested join/leave delivery, subject to the channel's delivery settings. Subscribe stream proxies support join/leave requests with presence permission. The established stream transport rules govern positioning and recovery. Connection-level `sub` can authorize a subscription after the private-channel, subscription-token, user-limited and subscribe-proxy checks. A configured publish proxy still decides publication. The legacy option to skip token signature verification supplies no token-based capability grants.

Return the current connection rules in each successful refresh. Omitting `caps` clears the proposed set. Changing the set triggers a reconnect so the new connection receives its permissions at admission. Rearranging equivalent entries preserves the connection. A temporary refresh proxy failure follows the existing retry interval.

A subscription JWT refresh can add or remove operation grants on the current subscription. A token grant with an effective subscription expiry stops authorizing commands at that deadline, including during the client's refresh grace period. Unsubscribing removes subscription-specific permissions. Refreshing a token changes permission for subsequent commands. To change delivery options already negotiated at subscribe, require resubscription. Proxy-granted operations last for the active subscription. [Pinned capabilities contract](https://github.com/centrifugal/centrifugal.dev/blob/69da71466274f741bfe924bbf4a62a9124ec5776/docs/pro/capabilities.md)
