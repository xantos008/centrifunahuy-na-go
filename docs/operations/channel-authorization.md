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
