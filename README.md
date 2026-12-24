# Xident Go SDK

Server-side Go SDK for [Xident](https://xident.io) age and identity verification. Zero external dependencies beyond the standard library. Works with any Go HTTP framework (net/http, Gin, Echo, Fiber, Chi).

## v2 breaking changes

**2.0.0 migrates `SessionResult` to Xident's frozen v1 result contract.** If
you're upgrading from 1.x, read this before anything else:

- **`SessionResult.ID` is gone; use `.Token`.** The old field was bound to
  `json:"id"`, but the wire has always sent `token` -- this was a real bug (the
  field silently came back empty against the live API). `Token` is the correct
  binding.
- **The blob fields are gone**: `LivenessResult`, `AgeResult`, `OCRResult`,
  `FaceMatchResult` (all `json.RawMessage`), plus `OCRTaskID`, `CountryCode`,
  `Regime`, `MinAge`, `Purpose`, `RequiredMethods`, `RemainingAttempts`,
  `StartedAt`. In their place: a typed **`Checks`** struct with one field per
  check (`Liveness`, `Age`, `Document`, `FaceMatch`), each carrying `Performed`
  and `Passed`; `Age` additionally carries `Gate` (the threshold tested), and
  `Document` carries `DocumentType` and `Country`.
- **`AgeBracket()` now reads `Checks.Age`** instead of parsing an `age_result`
  JSON blob by hand: it returns `&Checks.Age.Gate` when `Checks.Age.Passed` is
  true, `nil` otherwise. Same signature (`*int`), new source.
- **`Method()` now returns `VerificationMode`** -- which PATH produced the
  verdict: `"full"` (document + face match), `"age_check"` (browser liveness
  and/or age bracket, no document), `"xident_id"` (returning user reused a
  bracket on their Xident account), or `"eu_wallet"`. It is **not** the client-side
  ML method name (`"ml_fast"`, `"ocr"`) that 1.x returned -- that concept isn't
  part of the v1 contract. If your code branches on `Method()`'s value,
  re-check those branches.
- **`CompletedAt` / `ExpiresAt` are now plain `string`**, not `*string`. An
  absent value is `""`, not `nil`.
- **New fields**: `Verified bool` (mirrors the `Status` verdict as a plain
  bool -- `IsVerified()` still reads `Status`, not this field) and
  `VerificationMode` / `ExternalUserID` are unchanged in name and meaning.

`IsVerified()`, `IsFailed()`, `IsPending()`, `IsTerminal()` are unchanged.
`InitResult`, `InitParams`, webhooks, Face 2FA, and Blacklist are unaffected.

This is the tenant/secret-key result shape returned by `GetResult` and (once
you use webhooks) the webhook payload's `data` field. Per Xident's contract
promise, it is now **frozen and additive-only** going forward -- fields will
never again be renamed or removed underneath you.

## Requirements

- Go 1.21+

## Installation

```bash
go get github.com/xident-io/go-sdk/v3
```

This README needs version 3.5.0 or later of this package: the constants
`SessionStatusPendingTenantReview` and `SessionStatusAwaitingRetake` are new there.

## Quick Start

Verification is a two-step, two-request flow. **Step 1** (`Init`) runs on the
route that starts verification and returns a `verify_url` you redirect the
browser to. **Step 2** (`GetResult`) runs on your `callback_url` route, which
the widget redirects the browser back to with a `token` query param — the
**result** token (`xtk_…`), which is different from the init token (`xit_…`).

```go
package main

import (
    "fmt"
    "log"
    "net/http"

    xident "github.com/xident-io/go-sdk/v3"
)

// requiredMinAge is the age YOUR site needs, set on the server. Never read
// it from a request.
const requiredMinAge = 18

// ourPublicKey is YOUR website's public key (pk_live_... or pk_test_...).
const ourPublicKey = "pk_live_xxx"

func main() {
    client := xident.NewClient("sk_live_xxx") // or an agent key, ak_live_xxx

    // Step 1: start verification and redirect the browser to the widget.
    http.HandleFunc("/verify", func(w http.ResponseWriter, r *http.Request) {
        userID := signedInUserID(r) // your own session lookup, on the server
        result, _, err := client.Verification.Init(r.Context(), &xident.InitParams{
            CallbackURL: "https://yoursite.com/callback", // browser returns here
            UserID:      userID,         // required: your own id for the person
            MinAge:      requiredMinAge, // 12 to 25, checked exactly on a document (19 stays 19)
        })
        if err != nil {
            http.Error(w, err.Error(), http.StatusInternalServerError)
            return
        }
        // result.Token is the init token (xit_) — do NOT pass it to GetResult.
        http.Redirect(w, r, result.VerifyURL, http.StatusFound)
    })

    // Step 2: the widget redirects the browser back here with query params:
    //   ?status=success|failed|canceled&token=xtk_...&user_id=...
    // and xident_review=pending when the visitor left during a review.
    // Decide server-side from the result (NEVER from the URL params).
    http.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
        userID := signedInUserID(r)
        if userID == "" {
            http.Error(w, "Sign in first", http.StatusUnauthorized)
            return
        }
        token := r.URL.Query().Get("token") // the RESULT token (xtk_...)
        if token == "" {
            http.Error(w, "Missing token", 400)
            return
        }

        session, _, err := client.Verification.GetResult(r.Context(), token)
        if err != nil {
            // Nobody knows yet how it ended, so say neither "failed" nor "under review".
            log.Printf("Could not read the Xident result: %v", err)
            http.Error(w, "We cannot read your result right now. Please open this page again in a few minutes.", http.StatusServiceUnavailable)
            return
        }
        // Ask first whose result it is: a review is not for a stranger either.
        if session.ExternalUserID != userID {
            http.Error(w, "This result belongs to somebody else", http.StatusForbidden)
            return
        }
        // Grant access only when the result proves the age THIS site needs AND,
        // when it names a website, names yours. Empty is an old webhook delivery,
        // never another website.
        forThisWebsite := session.WebsitePublicKey == "" || session.WebsitePublicKey == ourPublicKey
        if session.ProvesAge(requiredMinAge) && forThisWebsite {
            fmt.Fprintln(w, "Verified!")
            return
        }
        // A person still checks the document. Do not start a new verification: the
        // decision comes as the webhook review.approved or review.rejected.
        if session.Status == xident.SessionStatusPendingTenantReview {
            fmt.Fprintln(w, "A person still checks your document")
            return
        }
        // The reviewer asked for new photos. That is not a refusal: let the person
        // start a new verification.
        if session.Status == xident.SessionStatusAwaitingRetake {
            fmt.Fprintln(w, "New photos are needed, please start again")
            return
        }
        http.Error(w, "Not verified", http.StatusForbidden)
    })

    log.Fatal(http.ListenAndServe(":8080", nil))
}

// signedInUserID returns the signed-in user's id from your own session
// (examples/basic has a small one). Never read it from the request.
func signedInUserID(r *http.Request) string {
    return mySessions.UserID(r)
}
```

## How It Works

1. Your backend calls `POST /verify/v1/init` with a server key (`sk_…` or
   `ak_…`). Every setting of the session (minimum age, purpose, mode, user
   id) comes from this call; nothing the browser sends can change it.
2. The SDK returns an **init** token (`xit_…`, one-time use, 10-minute TTL) plus
   a `verify_url`. You redirect the browser to that URL.
3. The user completes verification on `verify.xident.io` (liveness + age check).
4. The widget redirects the browser back to your `callback_url` with query
   params: `?status=success|failed|canceled`, `token=xtk_…` (the **result**
   token, different from the init token), and `user_id`. When the visitor left
   while a person still checks the document, `status` is `canceled` and there is
   also `xident_review=pending`. Ignore a parameter that you do not know: a later
   release can add one. This is a plain browser GET redirect, **not** a signed
   webhook.
5. Your backend reads `token` from the query string and calls
   `GET /verify/v1/result/{token}` (via `GetResult`) to fetch the outcome.
6. You decide on the server, from the result: it must pass, prove the age
   your site needs (`ProvesAge(requiredMinAge)`: `checks.age.gate` at or
   above your own required age; an ID verification has no gate and proves no
   age), and belong to the user you started it for (`ExternalUserID`).
   When `WebsitePublicKey` is not empty, it must also equal your own public
   key (`pk_live_...` or `pk_test_...`). It is empty on a webhook delivery
   first queued before the API added the field, and on that delivery's
   retries and resends. Empty never means another website: then rely on the
   key or webhook secret you used.
   For a session started with an agent OAuth access token (`xat_...`), the
   value is the `akp_...` public key of the key that the token's grant
   created. It never equals a website's `pk_` key, nor the key of another
   grant (a new consent creates a new grant with a new `akp_` key). A result
   read with an `xat_` token finds only sessions of the token's own grant
   (any other session answers 404), so such a result always carries that
   grant's key. To compare it, the agent can read the same key in the
   `api_key` field of `GET /verify/v1/init/{token}` for the init token it
   received, until that token expires 10 minutes after the init.
   `checks.age.gate` is the session's `min_age` as stored, whatever completed
   the session. A session started at 19 reports 19, also when the camera
   checked it with the 21 model, so a backend that requires 21 refuses it. In
   Auto Mode the gate differs per country (the highest of the local rule for
   the visitor's country, the content category's default where there is
   none, the website's saved minimum age and the init `min_age`): pass the
   lowest age your backend itself accepts, or compare `checks.age.gate` with
   your own rule for the visitor's country. Never pass 0.

> Signed server-to-server webhooks are a **separate, optional** feature — see
> [Webhooks (optional server-to-server)](#webhooks-optional-server-to-server)
> below. The primary flow above needs only the browser callback redirect.

## API Reference

### Client

```go
// A secret key (sk_live_, sk_test_) or an agent key (ak_live_, ak_test_).
// A public key (pk_) panics: it is not a server key.
client := xident.NewClient("sk_live_xxx",
    xident.WithBaseURL("https://api.xident.io"),  // Optional (default)
    xident.WithTimeout(30 * time.Second),          // Optional (default: 30s)
    xident.WithMaxRetries(3),                      // Optional (default: 3, retries on 5xx)
    xident.WithHTTPClient(customHTTPClient),        // Optional (full control)
    xident.WithUserAgent("MyApp/1.0"),             // Optional
)
```

The client is safe for concurrent use across goroutines. Create one and reuse it.

### Verification.Init(ctx, params) -> (*InitResult, *Response, error)

`Init` needs a server key (`sk_live_`, `sk_test_`, `ak_live_` or `ak_test_`).
A public key (`pk_`) gets 403 `SECRET_KEY_REQUIRED`. Never put a server key in
a browser or a mobile app.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `CallbackURL` | string | Yes | Browser GET redirect target; widget returns here with `?status`, `token` (xtk_), `user_id`. HTTPS required (http OK for localhost) |
| `UserID` | string | Yes | Your own identifier for the person being verified. It comes back on the callback (`user_id`) and in the result (`ExternalUserID`). Sent exactly as given |
| `MinAge` | int | For `age_verification`, unless the website uses Auto Mode | A whole number from 12 to 25, unless the website uses Auto Mode (a content category). Xident stores it exactly: an ID document is checked at that age, and the camera check starts from the next of 12, 15, 18, 21 or 25 at or above it; the strictness setting and country rules can make it use an older model age. So 19 is checked at 19 on a document and from 21 on the camera. In Auto Mode you may leave it at 0: the session then uses the highest of three ages: the local rule for the visitor's country (the content category's default where there is none), the website's own saved minimum age, and a `MinAge` you send, so a `MinAge` you send can only raise it. Without Auto Mode the API refuses a missing `MinAge` with `INVALID_MIN_AGE`. An `id_verification` takes no `MinAge` (leave it at 0). Xident recommends Auto Mode without `MinAge` |
| `SuccessURL` | string | No | Redirect on success |
| `FailedURL` | string | No | Redirect on failure |
| `Theme` | string | No | `light`, `dark`, `system` |
| `Locale` | string | No | `en`, `de`, `es`, `fr`, `it`, `pt`, `nl`, `pl`, `tr`, `ar`, `ja` |
| `Purpose` | string | No | `age_verification` (default) or `id_verification`. An ID verification requires liveness, a document and a face match |
| `VerificationMode` | string | No | `auto` (default), `document` or `facial`. `facial` cannot be combined with `Purpose: "id_verification"`, which always needs a document |
| `Expected` | *ExpectedIdentity | No | Identity data you already hold about the user, checked against the document (data match). Any subset of `FirstName`, `LastName`, `DateOfBirth` (YYYY-MM-DD), `DocumentNumber`, `Nationality` (ISO alpha-2). Needs a document: pair with `Purpose: "id_verification"` or `VerificationMode: "document"`. The values never reach the browser. |
| `MismatchPolicy` | string | No | `MismatchPolicyReport` (default): mismatches are reported, the outcome is unchanged. `MismatchPolicyReview`: any mismatch sends the session to your review queue with reason `data_mismatch`. Only with `Expected`. |

Returns: `result.Token` (the init token, `xit_…`), `result.VerifyURL`. The
**result** token (`xtk_…`) you pass to `GetResult` comes from the callback
redirect's `token` query param, not from `Init`.

`Init` checks `UserID`, `Purpose`, `MinAge` and `VerificationMode` before it
sends anything, in the API's order. A broken rule returns a
`*ValidationError` with the code the API would give, a synthetic
`400 Bad Request` `Response` (empty body) and `Local()` true, and no request
is made:

| Code | When |
|------|------|
| `MISSING_USER_ID` | `UserID` is empty or only spaces |
| `INVALID_PURPOSE` | `Purpose` is set to anything but `age_verification` or `id_verification` |
| `INVALID_MIN_AGE` | an age verification with a `MinAge` other than 0 outside 12 to 25, or an ID verification with a `MinAge` other than 0. A `MinAge` of 0 on an age verification is sent: the API accepts it in Auto Mode and refuses it otherwise with `INVALID_MIN_AGE` (then `Local()` is false) |
| `INVALID_VERIFICATION_MODE` | `Purpose: "id_verification"` with `VerificationMode: "facial"` |

The API itself also answers these 400 codes: `INVALID_USER_ID` (the user id is
a Xident key or token), `INVALID_LIVENESS_DIFFICULTY` (not `easy`, `medium` or
`hard`), and the callback URL codes. Reusing an `Idempotency-Key` with a
different body gets 422 `IDEMPOTENCY_KEY_MISMATCH`.

To force a failed session while testing, use a test key and a `UserID` that
ends in `+fail`.

### Verification.GetResult(ctx, token) -> (*SessionResult, *Response, error)

`token` is the **result** token (`xtk_…`) read from the callback redirect's
`token` query param — not the init token (`xit_…`) returned by `Init`.

Helpers: `IsVerified()`, `IsFailed()`, `IsPending()`, `IsTerminal()`, `ProvesAge(minAge)`, `ProvesAgeAllowingTest(minAge)`, `AgeBracket()`, `AgeBracketAllowingTest()`, `Method()`

### Webhooks (optional server-to-server)

> The core flow (Init -> redirect -> callback -> GetResult) does **not** require
> webhooks. This is a separate, optional feature for backends that also want a
> signed server-to-server notification. If you use it, still call `GetResult`
> to fetch the authoritative outcome.

**`Webhooks.ConstructEvent(payload, signature, secret, tolerance...) -> (*WebhookEvent, error)`**

Verify HMAC-SHA256 webhook signature and parse event. Default tolerance is 5 minutes.

```go
// Without the secret every webhook gets a 400.
event, err := client.Webhooks.ConstructEvent(body, sig, os.Getenv("XIDENT_WEBHOOK_SECRET"))
if err != nil {
    http.Error(w, "Invalid signature", 400)
    return
}
// "review.approved" is a reviewer's pass: no session.success follows.
if event.Type == "session.success" || event.Type == "review.approved" {
    result, err := event.SessionResult() // data is the same result GetResult returns
    if err != nil {
        http.Error(w, "Invalid payload", 400)
        return
    }
    // The same decision as the callback: the age YOUR site requires, a user
    // your server started a verification for, and your website when the
    // result names one. A success alone is not enough: an ID verification
    // passes without proving any age.
    forThisWebsite := result.WebsitePublicKey == "" || result.WebsitePublicKey == ourPublicKey
    if result.ProvesAge(requiredMinAge) && startedFor(result.ExternalUserID) && forThisWebsite {
        // grant access to result.ExternalUserID
    }
}
```

**A reviewer's decision sends `review.approved` or `review.rejected`, and never
also `session.success` or `session.failed`.** Subscribe to both, or a person
whom a reviewer passed never gets in.

- `review.approved`: the data is the same result as for `session.success`. Do
  the same checks on it.
- `review.rejected` comes for a refusal and for new photos. Read
  `event.Data["status"]`: `failed` is a refusal, `awaiting_retake` is not. If the
  person has left the page, start a new verification.
- Find the person with `external_user_id`, or the session with `token`.
- `session.expired` comes when nobody decides in time, and also when the new
  photos never came.
- A person can have more than one session. A yes for any of them counts, also for
  an older one. An expired or canceled session never takes access away, and a
  fail does so only when it is about the newest session and came after the yes.

### Face 2FA

Enroll a face for one of your users, then verify later logins against it.
Register and Verify are **asynchronous**: they return a challenge you poll
with `GetStatus` until `Status.IsTerminal()`. The API returns pass/fail only —
never confidence scores or biometric data.

| Method | Endpoint | Description |
|--------|----------|-------------|
| `Face2FA.Register(ctx, params)` | `POST /2fa/register` | Store (or replace) the user's face enrollment. Free of charge |
| `Face2FA.Verify(ctx, params)` | `POST /2fa/verify` | 1:1 compare a face against the enrolled one |
| `Face2FA.GetStatus(ctx, challengeID)` | `GET /2fa/status/{id}` | Poll a challenge for the pass/fail outcome |
| `Face2FA.GetUser(ctx, userID)` | `GET /2fa/users/{user_id}` | Check whether a user has a face enrolled |
| `Face2FA.DeleteUser(ctx, userID)` | `DELETE /2fa/users/{user_id}` | Hard-delete the enrollment (GDPR, idempotent) |

`Face2FAParams` takes `UserID` (your opaque user id, max 255 chars) and
`Image` (base64, max ~10MB).

```go
challenge, _, err := client.Face2FA.Verify(ctx, &xident.Face2FAParams{
    UserID: "usr_123",
    Image:  base64Selfie,
})
if err != nil {
    log.Fatal(err)
}

status, _, err := client.Face2FA.GetStatus(ctx, challenge.ChallengeID)
if err != nil {
    log.Fatal(err)
}
if status.Status.IsTerminal() {
    if status.Passed != nil && *status.Passed {
        // Second factor passed
    } else if status.FailureReason != nil {
        // e.g. xident.Face2FAFailFaceMismatch, xident.Face2FAFailNotEnrolled
    }
}
```

Challenge statuses: `processing`, `completed`, `failed`, `expired`
(`Face2FAStatusProcessing` … — `IsTerminal()` covers the last three).
Failure reasons: `invalid_image`, `no_face_detected`, `not_enrolled`,
`face_mismatch`, `blacklist_match`, `expired`, `internal_error`
(`Face2FAFailInvalidImage` … — treat the set as open).

### Blacklist

Manage your face blacklist. Entries are added by **session** or **image** —
never by raw embedding. The embedding is derived server-side asynchronously,
so a new entry appears in `List` once processing finishes; embeddings are
never returned.

| Method | Endpoint | Description |
|--------|----------|-------------|
| `Blacklist.List(ctx, opts)` | `GET /blacklist` | Page through active entries (`Page`, `PerPage` max 100; nil opts = server defaults) |
| `Blacklist.AddBySession(ctx, params)` | `POST /blacklist/session` | Blacklist the person from one of your terminal document sessions. Works while your data retention setting keeps its face embedding (at most 12 months, a period fixed when the embedding is stored). Without a stored embedding (for example with 0 days), blacklisting works only while the session's selfie is still stored (deleted within 24 hours of upload; about 23 hours by default), and only if the session took a selfie. |
| `Blacklist.AddByImage(ctx, params)` | `POST /blacklist/image` | Blacklist the face in a base64 image |
| `Blacklist.Remove(ctx, id)` | `DELETE /blacklist/{id}` | Deactivate an entry (un-ban) |

```go
_, _, err := client.Blacklist.AddBySession(ctx, &xident.BlacklistAddSessionParams{
    SessionToken: "xst_...",       // a terminal session of yours
    Reason:       "fraud attempt", // max 500 chars
})

entries, resp, err := client.Blacklist.List(ctx, &xident.BlacklistListOptions{
    Page:    1,
    PerPage: 50,
})
if err != nil {
    log.Fatal(err)
}
if resp.Pagination != nil {
    fmt.Printf("%d of %d entries\n", len(entries), resp.Pagination.Total)
}
```

`AddBySession` on a still-running session returns HTTP 409 (as a
`*ValidationError`). List pagination metadata (`Page`, `PerPage`, `Total`,
`TotalPages`) is exposed on `resp.Pagination`.

## Error Handling

```go
import "errors"

var authErr *xident.AuthenticationError
var notFoundErr *xident.NotFoundError
var rateLimitErr *xident.RateLimitError
var validationErr *xident.ValidationError
var serverErr *xident.ServerError

session, _, err := client.Verification.GetResult(ctx, token)
if err != nil {
    switch {
    case errors.As(err, &authErr):
        // 401/403 - Invalid API key
    case errors.As(err, &notFoundErr):
        // 404 - Session not found
    case errors.As(err, &rateLimitErr):
        // 429 - Rate limited, retry after rateLimitErr.RetryAfter seconds
    case errors.As(err, &validationErr):
        // 400 and other 4xx, or a check Init made before sending
        fmt.Println(validationErr.Code)      // e.g. MISSING_USER_ID, INVALID_MIN_AGE
        fmt.Println(validationErr.RequestID) // For support tickets (empty if nothing was sent)
    case errors.As(err, &serverErr):
        // 5xx after the retries
    }
}
```

Every API error is one of these typed errors. They embed `ErrorResponse` by
value, so match the typed error (`*xident.ValidationError` and so on), not
`*xident.ErrorResponse`, with `errors.As`.

Error types: `AuthenticationError` (401/403), `ValidationError` (400/4xx, and the checks `Init` makes before sending), `NotFoundError` (404), `RateLimitError` (429), `ServerError` (5xx).

All error types embed `ErrorResponse` which provides `Code`, `Message`, and `RequestID` fields. Its `Response` is nil when the SDK refused the call before sending it.

## Session Result Helpers

```go
session, _, _ := client.Verification.GetResult(ctx, token)

session.IsVerified()  // true if status == "success" (the user PASSED)
session.IsFailed()    // true if status == "failed"
session.IsPending()   // true while there is no outcome yet (see the table of statuses)
session.IsTerminal()  // true when the session has ended (see the table of statuses)

session.ProvesAge(18) // true only if the session passed AND Checks.Age.Gate >= 18
                       // (false for an id_verification: it has no gate; true for
                       // a Xident ID reuse, which passes with the gate but no new
                       // age evidence; false for a test-key result)
session.ProvesAgeAllowingTest(18) // the same, but a test-key result counts:
                                  // local development with a test key only
session.Test          // true for a test-key verdict, which grants nothing
session.AgeBracket()  // *int: the minimum age proven (checks.age.gate, for example 19) -- the same rule as ProvesAge: a passed, non-test session with a gate, else nil
                      // (an id_verification has no gate, so it is nil there)
session.Method()      // string: "full" | "age_check" | "xident_id" | "eu_wallet"

// The full per-check breakdown is also available directly:
session.Checks.Liveness  // LivenessCheck{Performed, Passed}
session.Checks.Age       // AgeCheck{Performed, Passed, Gate}
session.Checks.Document  // DocumentCheck{Performed, Passed, DocumentType, Country}
session.Checks.FaceMatch // FaceMatchCheck{Performed, Passed}
session.Checks.DataMatch // *DataMatchCheck{Performed, Passed, Fields} -- nil unless you sent Expected
```

### Data match

Send what you already know about the user and let the document confirm it.
The values travel server to server and never reach the browser; the result
carries only verdicts, one per field you asked about.

```go
result, _, err := client.Verification.Init(ctx, &xident.InitParams{
    CallbackURL: "https://example.com/verify/callback",
    UserID:      "user_123",
    Purpose:     "id_verification", // takes no MinAge
    Expected: &xident.ExpectedIdentity{
        FirstName:   "Jane",
        LastName:    "Smith",
        DateOfBirth: "1990-05-14",
        Nationality: "GB",
    },
    MismatchPolicy: xident.MismatchPolicyReview, // or MismatchPolicyReport (default)
})

// Later, on the result:
dm := session.Checks.DataMatch
if dm != nil && dm.Passed {
    // every field you sent matched the document
}
// dm.Fields.DateOfBirth is "match", "mismatch" or "not_on_document"
```

`Checks.DataMatch` is nil when the check was not performed (no `Expected`,
no document read). Gate on `dm != nil && dm.Passed`; that fails closed.

## Session Statuses

`session.Status` is a `SessionStatus` with one of these values:

| Constant | Value | `IsPending()` | `IsTerminal()` |
|----------|-------|---------------|----------------|
| `SessionStatusPending`, `SessionStatusInProgress` | `pending`, `in_progress` | true | false |
| `SessionStatusPendingTenantReview` | `pending_tenant_review`: a person checks the document | true | false |
| `SessionStatusAwaitingRetake` | `awaiting_retake`: the reviewer asked for new photos. Not a refusal: if the person has left the page, start a new verification | true | false |
| `SessionStatusSuccess`, `SessionStatusFailed`, `SessionStatusCanceled` | `success`, `failed`, `canceled` | false | true |
| `SessionStatusClaimed` | `claimed`: the API never sends it, it reports `success` | false | true |
| `SessionStatusExpired` | `expired`: the time ran out | false | true |
| `SessionStatusRetaken` | `retaken`: the person tried again, and a new session replaced this one. Not a refusal: the new token comes with the next callback or webhook, matched by `external_user_id` | false | true |

The constants for `pending_tenant_review`, `awaiting_retake`, `expired` and
`retaken` are new in 3.5.0. Up to 3.4.0 the SDK passed these four words on too,
but `IsPending()` and `IsTerminal()` were both false for them.

**A loop on `session.IsPending()` now runs through a whole review and the wait
for new photos, and that can take up to about two days.** Up to 3.4.0 such a loop
stopped when the review began.
Stop on `SessionStatusPendingTenantReview` yourself, show "under review", and let
the webhook bring the decision.

`IsTerminal()` says that this session has ended. A `failed` one can still change,
for example to `retaken` when the person tries again on the page.

A value that this SDK does not know is passed on as it is, and both helpers are
false for it: so give a `switch` on `session.Status` a `default`. (The Node.js,
PHP and Python packages differ: they read such a value as `pending`.)

## Retry Behavior

Automatic retry with exponential backoff + jitter (1s, 2s, 4s) on 5xx server errors and network failures only. Never retries 4xx. Configurable via `WithMaxRetries(n)` (set to 0 to disable).

## net/http Example

```go
func main() {
    client := xident.NewClient(os.Getenv("XIDENT_SECRET_KEY"),
        xident.WithTimeout(15 * time.Second),
    )

    mux := http.NewServeMux()

    mux.HandleFunc("/verify", func(w http.ResponseWriter, r *http.Request) {
        result, _, err := client.Verification.Init(r.Context(), &xident.InitParams{
            CallbackURL: "https://example.com/callback",
            MinAge:      requiredMinAge,      // your own constant, never from the request
            UserID:      signedInUserID(r),   // your own session, never from the request
        })
        if err != nil {
            http.Error(w, fmt.Sprintf("Failed: %v", err), 500)
            return
        }
        http.Redirect(w, r, result.VerifyURL, http.StatusFound)
    })

    // callback_url: the widget redirects the browser back here with
    //   ?status=success|failed|canceled&token=xtk_...&user_id=...
    // and xident_review=pending when the visitor left during a review.
    mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
        userID := signedInUserID(r)
        if userID == "" {
            http.Error(w, "Sign in first", http.StatusUnauthorized)
            return
        }
        token := r.URL.Query().Get("token") // the xtk_ result token
        if token == "" {
            http.Error(w, "Missing token", 400)
            return
        }

        // Decide server-side; status and user_id in the URL are only hints.
        session, _, err := client.Verification.GetResult(r.Context(), token)
        if err != nil {
            // Nobody knows yet how it ended, so say neither "failed" nor "under review".
            log.Printf("Could not read the Xident result: %v", err)
            http.Error(w, "We cannot read your result right now. Please open this page again in a few minutes.", http.StatusServiceUnavailable)
            return
        }
        // Ask first whose result it is: a review is not for a stranger either.
        if session.ExternalUserID != userID {
            http.Error(w, "This result belongs to somebody else", http.StatusForbidden)
            return
        }
        // ourPublicKey is your own constant too: empty is an old webhook
        // delivery, never another website.
        forThisWebsite := session.WebsitePublicKey == "" || session.WebsitePublicKey == ourPublicKey
        if session.ProvesAge(requiredMinAge) && forThisWebsite {
            fmt.Fprintln(w, "Age verified!")
            return
        }
        // A person still checks the document. Do not start a new verification: the
        // decision comes as the webhook review.approved or review.rejected.
        if session.Status == xident.SessionStatusPendingTenantReview {
            fmt.Fprintln(w, "A person still checks your document")
            return
        }
        // The reviewer asked for new photos. That is not a refusal: let the person
        // start a new verification.
        if session.Status == xident.SessionStatusAwaitingRetake {
            fmt.Fprintln(w, "New photos are needed, please start again")
            return
        }
        http.Error(w, "Not verified", http.StatusForbidden)
    })

    log.Fatal(http.ListenAndServe(":8080", mux))
}
```

`signedInUserID` stands for your own session lookup. `examples/basic` shows a
small server-side session store you can run as is.

See `examples/` for Gin, Echo, and Fiber examples. Each is its own Go module
(so the SDK stays dependency-free); `cd examples/gin && go run .` to try one.
With a test key every result is a test verdict, which `ProvesAge` refuses, so
the examples never show a pass. For a local run only, set
`XIDENT_ALLOW_TEST_RESULTS=1` with a `sk_test_` or `ak_test_` key: the
examples then use `ProvesAgeAllowingTest`. They refuse to start with that
setting and a live key.

## Security

- **Server key**: `Init` needs a server key (`sk_*` or `ak_*`); a public key (`pk_*`) gets 403 `SECRET_KEY_REQUIRED`. Never expose a server key in a browser or a mobile app
- **TLS 1.2+**: Enforced on all API calls
- **Webhooks**: Always verify signatures (constant-time HMAC comparison)
- **Verification tokens**: Always re-verify server-side. Never trust URL params alone. Check that the result proves the age you need (`ProvesAge`) and that `ExternalUserID` is the user you started it for; take both from your server, never from the request. When `WebsitePublicKey` is not empty, check that it is your own public key.
- **Context**: Pass `context.Context` for cancellation and deadlines

## Testing

```bash
go test ./...              # run the test suite
go test -race ./...        # With race detector
go test -cover ./...       # With coverage report
```

## Links

- [Try it live](https://demo.xident.io)
- [Documentation](https://docs.xident.io/sdks/go)
- [API Reference](https://docs.xident.io/api-reference)
- [JavaScript SDK](https://docs.xident.io/sdks/javascript) (client-side counterpart)
- [Dashboard](https://dashboard.xident.io) (get your API key)

## License

MIT
