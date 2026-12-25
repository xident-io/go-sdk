package xident

import "encoding/json"

// SessionStatus represents the lifecycle state of a verification session.
//
// The result endpoint and the webhooks use these words. The ?status= of the
// browser callback has only three of them: "success", "failed" and "canceled".
// It can say "canceled" while the result says "pending_tenant_review": the
// visitor left while a person still checks the document.
type SessionStatus string

const (
	// SessionStatusPending means the session was created but verification
	// has not started yet.
	SessionStatusPending SessionStatus = "pending"

	// SessionStatusInProgress means the user is actively going through
	// the verification flow.
	SessionStatusInProgress SessionStatus = "in_progress"

	// SessionStatusSuccess is the PASS verdict: the user met the age
	// threshold and every required check passed.
	//
	// It is a verdict, not a lifecycle marker. A session that ran to the end
	// of the flow but did not meet the threshold is SessionStatusFailed, not
	// this. Do not read it as "the flow finished".
	SessionStatusSuccess SessionStatus = "success"

	// SessionStatusCompleted is a deprecated alias for SessionStatusSuccess.
	//
	// Deprecated: the API renamed this verdict from "completed" to "success"
	// in July 2026, because "completed" described a lifecycle and was read by
	// at least one integrator as "the flow finished" regardless of the age
	// result. Use SessionStatusSuccess.
	//
	// This alias deliberately carries the NEW value, so an existing
	// `result.Status == SessionStatusCompleted` comparison keeps returning
	// true for a verified user. Had it kept the old literal it would still
	// compile and silently report every verified user as unverified -- on an
	// age gate, a silent wrong answer is worse than a compile error.
	SessionStatusCompleted = SessionStatusSuccess

	// SessionStatusFailed means the session failed -- the user did not
	// pass verification. Inspect SessionResult.Reason for why.
	SessionStatusFailed SessionStatus = "failed"

	// SessionStatusCanceled means the session was canceled by the user
	// or the system before completion.
	SessionStatusCanceled SessionStatus = "canceled"

	// SessionStatusClaimed is a word that the API never sends: it reports such
	// a session as SessionStatusSuccess. It stays here so that older code still
	// compiles.
	SessionStatusClaimed SessionStatus = "claimed"

	// SessionStatusExpired means that the time ran out: the visitor did not
	// finish, or nobody decided the review. Terminal.
	SessionStatusExpired SessionStatus = "expired"

	// SessionStatusPendingTenantReview means a document waits for a person's
	// review. Not terminal. Show the visitor "under review", and do not start
	// a new verification: the decision comes as the webhook "review.approved"
	// or "review.rejected".
	SessionStatusPendingTenantReview SessionStatus = "pending_tenant_review"

	// SessionStatusAwaitingRetake means the reviewer asked for new photos. Not
	// terminal, and not a refusal. Xident starts nothing by itself: a person
	// who still has the page open can take the photos there. If the person has
	// left the page, start a new verification.
	SessionStatusAwaitingRetake SessionStatus = "awaiting_retake"

	// SessionStatusRetaken means the person tried again on the page, and a new
	// session replaced this one. Terminal, and not a refusal. The new token
	// comes with the next callback or webhook: match it by the external user id.
	SessionStatusRetaken SessionStatus = "retaken"
)

// legacyStatusSuccess is the value this verdict carried before July 2026.
//
// Kept only so that an SDK pointed at a deployment older than that rename
// still behaves. An SDK outlives a rollout window -- it gets aimed at
// self-hosted and lagging installs long after our own migration finished.
const legacyStatusSuccess = "completed"

// UnmarshalJSON normalises a legacy wire value to the current vocabulary, so
// that a caller comparing against SessionStatusSuccess gets the right answer
// whichever deployment it is talking to.
//
// Unrecognised values pass through UNCHANGED rather than erroring. That is
// deliberate on two counts: rejecting an unknown status would mean any status
// added server-side in future breaks every already-released SDK, and an
// unknown value falls through IsTerminal to false -- so a caller polling for a
// terminal state keeps polling instead of treating something it does not
// understand as a finished verification.
func (s *SessionStatus) UnmarshalJSON(data []byte) error {
	// Decode into a plain string, NOT a SessionStatus: unmarshalling into the
	// named type would re-enter this method and recurse until the stack dies.
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	if raw == legacyStatusSuccess {
		raw = string(SessionStatusSuccess)
	}

	*s = SessionStatus(raw)
	return nil
}

// IsTerminal returns true when the session has ended. A failed one can still
// change, for example to retaken when the person tries again on the page.
func (s SessionStatus) IsTerminal() bool {
	switch s {
	case SessionStatusSuccess, SessionStatusFailed, SessionStatusCanceled, SessionStatusClaimed,
		SessionStatusExpired, SessionStatusRetaken:
		return true
	default:
		return false
	}
}
