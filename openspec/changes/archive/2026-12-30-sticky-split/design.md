# Design

## Context

See proposal.md for the motivation. What shapes the design:

- The gateway router owns the split of a production `HTTPRoute`: it weights every
  rule, appends copies of the rules for `match`, and records what it changed in a
  route annotation so that it can restore the route.
- Gateway API's own `sessionPersistence` cannot do this. GEP-1619 says that it
  applies after the weighted choice and must not override it.
- Standard Gateway API matches headers but cannot hash one. A regular-expression
  header match is implementation-specific; `match.cookie` relies on it already.
- A route holds at most 16 rules and fewer than 128 matches, and a rule at most 64
  matches, or one when a filter replaces the matched path prefix.
- ingress-nginx has announced its retirement, and its canaries cannot express this
  without changing how production balances its pods.

## Goals / Non-Goals

**Goals:**
- One user, one side, for browsers and for API clients that send an ID.
- The controller stays independent of who computes the bucket.
- A failure at the edge sends users to production, never to an experiment.

**Non-Goals:**
- Pinning a client that sends neither a cookie nor an ID. Nothing links its
  requests, so it always gets production.
- The `nginx` backend, and synced mode.
- Choosing an experiment by a link or query parameter. It would need the edge
  filter and can come later.
- The same side for one person on two devices before login.

## Decisions

### Buckets are the contract between edge and controller

```
request --> [edge: cookie | hash(ID) | random] --> x-expo-bucket --> route rules
```

The edge sets `x-expo-bucket`; the controller matches it. A site can replace the
filter without a change in Expo.

*Alternatives:*
- *Expo sets a cookie per side with route filters.* No help for API clients, and
  changing the percentage needs versioned cookies to move pinned users.
- *Match the end of the raw ID.* Needs no filter, but fails for emails and tokens,
  and Expo cannot detect a skewed ID.
- *Envoy's own hash-based choice of a weighted cluster* (Envoy 1.36+). Specific to
  Envoy, and Envoy Gateway may only reach it through a raw patch.
- *All host traffic through the splitter.* Puts Expo in the path of production.

### Cookie before ID, and random only for page loads

A browser may send its ID on API calls but not on page loads. With the ID first,
one page could mix versions. Random buckets are limited to page loads because a
client that keeps no cookie would get a new one for every request.

### `splitBy` is a mode, not a boolean

`trafficPercent` chooses requests or users. A chosen user gets the experiment
exclusively. `splitBy: user | request` says that; `sticky: true` left open what the
percentage then means.

*Alternative:* also divide the requests of the chosen users, with a second
percentage. Left out: those users would cross versions on retries again, and
choosing fewer users lowers the exposure as well.

### Rule order carries the precedence

Rules that copy one production rule and add one header tie under Gateway API
precedence, and the first in the route wins. The controller therefore writes its
rules in this order:

1. name rules, one per experiment with `selectByHeader`
2. the `production` name rule, with the original production backends and weights
3. `match` rules
4. bucket rules, one per sticky experiment

They follow the production rules. A copy has one more header than its original and
wins over it wherever it stands, and a redirect or another platform rule that ties
with a copy keeps its precedence. Positions of the production rules also stay as
they were, which the restore of their weights relies on.

Envoy Gateway ranks an exact header match above a regular expression before it looks
at the order, which agrees with this order: names are exact, buckets are not.

### Experiment rules are merged

Every rule that an experiment adds sends to the same Service, so the copies of
several production rules can be one rule with all their matches. Production rules
with different filters, timeouts or other settings keep separate copies, and so do
matches beyond 64. A rule whose filter replaces the path prefix gets one copy per
match. Only the `production` name rules need one per production rule,
since their backends differ. Experiments that fit when all use both fields and no
`match`:

| Production rules | One copy per rule | Merged |
|---|---|---|
| 1 | 7 | 7 |
| 3 | 1 | 5 |
| 4 | 1 | 4 |
| 5 | 0 | 3 |

*Alternative:* a separate `HTTPRoute` owned by Expo. It would escape the limit and
leave the production route alone, but policies attached to the production route,
such as authentication, would not apply to it.

### Splits by user and by request are not mixed on a host

Bucket rules outrank the weighted production rules, so the users of a sticky
experiment would stay on it. The users pinned to production would not: a split by
request would send some of their requests to its experiment, which breaks the
promise for them and blurs the comparison with production. Refusing the mix can be
relaxed later; allowing it could not be taken back as easily.

### Buckets belong to the experiment's status

The status holds an ordered list of owned buckets. A pass keeps the list, takes
free buckets when the percentage rises, and drops from the end when it falls. The
route annotation cannot hold it, because routing is withdrawn when no pod is ready
and the users would then move.

The first bucket is a hash of the experiment's name modulo 100, and the search for
free buckets goes up from there and wraps around. If two experiments claim a
bucket in concurrent passes, the route's record decides, since its update carries
a resource version: the later pass conflicts, reads again, and picks others. A pass
also leaves alone the buckets that another enabled experiment lists in its status
while it waits for its pods.

### `selectByHeader` is a field of the experiment

It is off by default and each experiment opts in, so nobody exposes an experiment
by enabling another. The header name is fixed, so testers learn one header. Both
name forms are exact matches, so this part needs no regular expression and no edge
filter, and can ship alone.

`x-expo-served-by` is set by a response filter on the name rules only. If a copied
rule already has a response header filter, the header is added to that filter,
because a rule can hold one of each kind.

### An annotation on the route declares the edge

The controller cannot see whether the edge sets and protects the header, so the
platform owner declares it on the production route, as with the traffic budget.
This avoids a sticky experiment that silently gets no traffic.

*Alternative:* a manager flag, like `--group-edge-isolation`. It covers the whole
cluster, while edges differ per Gateway, so a host without the filter would pass
the check. The cost of the annotation is that a missing one shows in the
experiment's status and not at admission.

### The filter is a separate chart

An Envoy Gateway extension policy must be in the namespace of the Gateway it
targets, which is usually not the controller's. `charts/expo-edge-buckets` has
values for the targets, the ID header, and the cookie's lifetime and domain. The
filter is Lua: it sets the header, clears Envoy's route cache so that the route is
picked again, and adds the cookie to the response.

Task 1.1 tested this on Envoy Gateway 1.10.1 (Envoy 1.40.2):

- 10,000 emails: 10.07% in buckets 00 to 09, and every ID kept its side. Page
  loads: the cookie always agreed with the side that served the first page. A
  forged header, a bad cookie and an error in the script all led to production.
- Lua policies are off by default. The gateway's operator must set
  `extensionApis.enableLua`. When it is off, or the policy is refused, Envoy
  Gateway answers **500 to every request** of the policy's target, and with Lua
  off the policy can still show an old `Accepted` status. So the policy targets one
  `HTTPRoute` by default, not the Gateway, and the chart fails to install when it
  can read the Envoy Gateway configuration and Lua is off.
- The validation of Lua policies does not know `clearRouteCache`, although Envoy
  has it. The script calls it only when it exists, which keeps strict validation.
- `math.random` is not seeded per worker and spread users unevenly. A new
  visitor's bucket is a hash of Envoy's `x-request-id` instead.
- The filter runs after Envoy Gateway's authentication filters by default, so an ID
  header that they set from a verified token can be used.

## Risks / Trade-offs

- [A refused or disabled Lua policy takes its target down with status 500] → One
  route as the default target, a check at install time, and the order of steps in
  the docs: enable Lua, install, check, then annotate the route.
- [A policy that a team attaches to its route replaces one on the Gateway, so the
  bucket header is not stripped there] → The route's annotation is what declares
  the edge, per route, and the docs name this case.
- [An experiment that can be chosen by name is reachable by anyone who can guess
  the name] → Off by default, per experiment. The docs show how to remove the
  header at a public edge.
- [16 rules per route] → Rules are merged. A route with many production rules can
  still reach the limit; the error gives the numbers, and the docs show the
  arithmetic.
- [Merging changes how `match` rules look on routes that are split already] → The
  next pass after an upgrade replaces them; cleanup must also find the old names.
- [A client edits its cookie to choose a side] → Accepted: it moves only that
  client, and the cookie grants no access.
- [The user ID header is not verified, or is added after routing] → The docs state
  that it must be set, by a trusted party, before the filter runs.
- [A shared cache in front of the gateway serves one side's page, or its cookie, to
  others] → Exists for pages today. The docs say not to cache split hosts by URL
  alone.
- [A share of users is not a share of requests] → The budget counts buckets. With
  many users the two are close. With few large clients they are not: for an API
  with 20 customers, 10% of the buckets can hold no traffic or half of it. The docs
  say to hash an end-user ID there, or to pick customers with `match`.
- [The experiment's pods fail] → Its users get production until a pod is ready.
  Availability comes before pinning.
- [Raising the percentage, or an expired cookie, moves users once, possibly in the
  middle of a session] → Documented. The cookie's default lifetime is longer than a
  typical experiment.
- [Browsers that do not send `Sec-Fetch-Mode`] → They get production unless they
  send an ID.

## Migration Plan

Additive: new optional fields, a route annotation, and a separate chart. Install
the chart, annotate the routes, then set `splitBy: user`. To roll back, remove the
fields from the experiments, then the annotations, then the chart. A running
experiment that changes `splitBy` moves its users once.
