# edge-buckets Specification

## Purpose

Gives each user a stable bucket at the edge, before the gateway picks a route, for
browsers and for API clients.

## Requirements

### Requirement: The bucket comes from the first source that has one

The edge filter SHALL set `x-expo-bucket` from the first of these that applies: a
valid `expo-bucket` cookie; a hash of the configured user ID header; for a
browser's page load, a random bucket. Otherwise the request SHALL have no bucket.
The gateway SHALL pick the route with the bucket that the filter set.

#### Scenario: API client with an ID
- **WHEN** a client without cookies sends the same user ID header in many requests
- **THEN** all of them get the same bucket

#### Scenario: Browser that also sends an ID
- **WHEN** a request has a valid `expo-bucket` cookie and a user ID header whose
  hash gives another bucket
- **THEN** the bucket is the one in the cookie

#### Scenario: Client with neither
- **WHEN** a request has no cookie and no user ID, and is not a page load
- **THEN** it has no bucket, and production serves it

### Requirement: Any user ID format works

The filter SHALL hash the user ID after removing surrounding spaces and ignoring
letter case, and SHALL spread IDs evenly over the 100 buckets, whatever their
format.

#### Scenario: Email address in another case
- **WHEN** two requests carry the IDs `Bob@example.com` and `bob@example.com`
- **THEN** they get the same bucket

#### Scenario: Even spread
- **WHEN** 10,000 different email addresses that share one domain are hashed
- **THEN** buckets `00` to `09` get between 9% and 11% of them

### Requirement: A browser keeps its bucket in a cookie

On a page load (`Sec-Fetch-Mode: navigate`) without a valid `expo-bucket` cookie,
the filter SHALL set the cookie to the bucket it used for that request, in the
response. The cookie SHALL hold only the bucket, and SHALL be `Secure` and
`HttpOnly`. Its lifetime and domain SHALL be configurable.

#### Scenario: First visit
- **WHEN** a browser without the cookie opens a page
- **THEN** the page is served by the side of the assigned bucket
- **AND** the response sets the cookie to the same bucket

#### Scenario: Later requests, also after login
- **WHEN** the browser sends further requests with the cookie, and later with a
  user ID too
- **THEN** they have the same bucket as the first page

#### Scenario: Request that is not a page load
- **WHEN** an API client sends a request with a user ID
- **THEN** the response sets no `expo-bucket` cookie

### Requirement: A client cannot send the bucket header

The filter SHALL remove any `x-expo-bucket` header that arrives with a request
before it sets its own, and SHALL ignore a cookie whose value is not `00` to `99`.

#### Scenario: Forged header
- **WHEN** a client without cookie or ID sends `x-expo-bucket: 37`
- **THEN** the request has no bucket, and production serves it

### Requirement: The filter fails towards production

When the filter fails for a request, the request SHALL still be served, and
SHALL have no bucket.

#### Scenario: Error in the filter
- **WHEN** the filter raises an error while it handles a request
- **THEN** production serves the request

### Requirement: Any edge can set the bucket

The controller SHALL depend only on the header `x-expo-bucket`, and not on how the
edge computed it, so that a site with another gateway can set it by itself.

#### Scenario: Site without the filter
- **WHEN** the site's own edge sets `x-expo-bucket: 37` and removes the client's
- **THEN** a sticky Experiment that owns bucket 37 serves the request
