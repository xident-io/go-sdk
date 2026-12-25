package xident

// SessionResult represents the outcome of a verification session, exactly as
// returned by GET /result/{token} (the secret-key, tenant-facing view).
//
// This mirrors the API's TenantResult contract byte-for-byte: once shipped,
// that contract is FROZEN and additive-only -- fields are never renamed or
// removed, only added. See CHANGELOG.md / README.md "v2 breaking changes" for
// what moved when this SDK adopted it.
//
// Use the helper methods (IsVerified, IsFailed, IsPending, IsTerminal) to
// check the session outcome. Use AgeBracket and Method to inspect the
// verification details.
type SessionResult struct {
	// Token is the result token (xtk_ prefixed) identifying this session.
	//
	// Earlier versions of this SDK bound this field to `json:"id"`, but the
	// wire has always sent `token` -- the old fixtures in this SDK's own test
	// suite happened to send "id" too, so the mismatch never surfaced here.
	// It could still leave a caller's Token empty against the real API.
	Token string `json:"token"`

	// Status is the current state of the session. For a terminal session it
	// is the VERDICT -- SessionStatusSuccess only when the user passed.
	Status SessionStatus `json:"status"`

	// Verified mirrors the verdict as a plain bool. IsVerified() is still the
	// method to call -- it is defined on Status and does not read this field
	// -- but Verified is part of the frozen wire contract, so it is exposed
	// here too for callers who want it directly (e.g. logging, serialization).
	Verified bool `json:"verified"`

	// Reason explains a non-success terminal status. Empty when Status is
	// SessionStatusSuccess.
	//
	// Known values: "age_below_threshold", "dob_unreadable", "face_mismatch",
	// "face_not_detected", "docverify_reject", "blacklist_match". Treat the
	// set as open -- new reasons may be added, so switch with a default.
	Reason string `json:"reason,omitempty"`

	// VerificationType reports WHICH PATH produced this verdict:
	//
	//	"full"       document path -- OCR and/or document-to-selfie face match
	//	"age_check"  browser-only path -- liveness and/or age bracket, no document
	//	"xident_id"  returning user reused a bracket already on their Xident account
	//	"eu_wallet"  EU Digital Identity Wallet presentation
	//
	// This is NOT the same value space as InitParams.VerificationMode
	// ("auto"/"document"/"facial"), which selects a METHOD at session creation
	// time -- this field reports what actually happened. Method() returns it.
	//
	// Treat the set as open: new paths may be added, so always handle a
	// default. Checks remains the source of truth for which methods ran.
	VerificationType string `json:"verification_type,omitempty"`

	// IPCountry is the ISO 3166-1 alpha-2 country the end user connected
	// from, IP-derived. Optional: absent on sessions created before
	// 2026-08-04 and on any session where IP geolocation failed. Distinct
	// from Checks.Document.Country, which is the document's issuing
	// country -- the two can legitimately differ (a passport issued in one
	// country, presented from another).
	IPCountry string `json:"ip_country,omitempty"`

	// ExternalUserID is the consumer-provided user ID from the init call.
	ExternalUserID string `json:"external_user_id,omitempty"`

	// WebsitePublicKey is the public key of the website (project) that
	// started the session: pk_live_... or pk_test_..., or the akp_... key of
	// the grant for a session started with an agent OAuth token. When it is
	// not empty, check that it equals your own public key.
	//
	// "" means the key was absent. The API sends it on every result read and
	// on every webhook first queued since the API added it. It is
	// absent on a webhook delivery first queued before that, and on that
	// delivery's retries and resends. Absent never means another website:
	// then rely on the key or webhook secret you used.
	WebsitePublicKey string `json:"website_public_key,omitempty"`

	// Checks is the per-method breakdown of what ran and whether it passed.
	Checks Checks `json:"checks"`

	// Risk is the session's risk assessment, or nil when the session produced
	// no risk signals.
	//
	// Sent by the API since 2026-08-06 and silently discarded by this SDK
	// until 3.1.0 -- see the note on Checks.EUWallet. Declared here in wire
	// position (after Checks, before CreatedAt) so a re-serialized result
	// matches the API's field order.
	Risk *Risk `json:"risk,omitempty"`

	// CreatedAt is when the session was created (RFC 3339).
	CreatedAt string `json:"created_at"`

	// CompletedAt is when the session reached a terminal state (RFC 3339),
	// or empty if still in progress.
	CompletedAt string `json:"completed_at,omitempty"`

	// ExpiresAt is when the session expires (RFC 3339), or empty if no
	// expiration is set.
	ExpiresAt string `json:"expires_at,omitempty"`

	// Test is true when the verdict came from a test-mode session (a
	// sk_test_ or ak_test_ key). A test session settles at once, without any
	// real check of the person, so it grants nothing. The API omits the key
	// on live sessions. ProvesAge refuses a test result; ProvesAgeAllowingTest
	// accepts it, for local development with a test key only.
	Test bool `json:"test,omitempty"`
}

// Checks is the per-check breakdown of a verification session's outcome.
//
// A check that was never attempted has Performed == false; its Passed field
// is then the zero value (false) too, but that is NOT a meaningful "did not
// pass" -- it means the check never ran. Always test Performed before making
// a decision based on Passed. For the age, use AgeBracket() or ProvesAge():
// a passed session can carry its age gate with the age check itself not
// performed (a Xident ID reuse, an EU wallet presentation).
type Checks struct {
	// Liveness reports whether a liveness check ran and its outcome.
	Liveness LivenessCheck `json:"liveness"`

	// Age reports whether an age check ran, its outcome, and the threshold
	// (Gate) that was tested.
	Age AgeCheck `json:"age"`

	// Document reports whether document (OCR) verification ran.
	Document DocumentCheck `json:"document"`

	// FaceMatch reports whether a face comparison (selfie vs. document photo)
	// ran. False on a blacklist-match short-circuit, even if an earlier
	// comparison inside the same pipeline run produced a result -- a
	// blacklist hit is reported as skipped, not as a face-match failure.
	FaceMatch FaceMatchCheck `json:"face_match"`

	// EUWallet reports an EU Digital Identity Wallet presentation.
	//
	// The API has sent this since 2026-08-06 and this SDK silently discarded
	// it until 3.1.0: encoding/json ignores unknown fields, and this SDK's
	// golden fixture was a stale copy that did not contain it either, so the
	// two agreed with each other and no test could notice. Before this field
	// existed here, a wallet-verified session showed all four other checks as
	// performed:false and looked like nothing had run at all.
	EUWallet EUWalletCheck `json:"eu_wallet"`

	// AML reports sanctions/PEP screening of the extracted identity. Document
	// path only, and performed:false until screening is enabled for the
	// tenant. Also sent since 2026-08-06 and also silently discarded until
	// 3.1.0 -- see the note on EUWallet.
	AML AMLCheck `json:"aml"`

	// DataMatch reports whether the identity data you supplied at init
	// (`expected`) agrees with the presented document, field by field. Sent
	// since 2026-09-05 and OPTIONAL on the wire: nil means the check was not
	// performed (no `expected` supplied, no document read, or the reference
	// never reached the session). Gate on `DataMatch != nil && DataMatch.Passed`,
	// which fails closed. The values themselves are never returned.
	DataMatch *DataMatchCheck `json:"data_match,omitempty"`
}

// DataMatchOutcome is one field's verdict in a DataMatchCheck.
type DataMatchOutcome string

const (
	// DataMatchOutcomeMatch: the document agrees with what you supplied.
	DataMatchOutcomeMatch DataMatchOutcome = "match"
	// DataMatchOutcomeMismatch: the document disagrees.
	DataMatchOutcomeMismatch DataMatchOutcome = "mismatch"
	// DataMatchOutcomeNotOnDocument: the document does not carry the field
	// (for example nationality on a US driver's licence), so it could
	// neither confirm nor contradict it. Blocks Passed.
	DataMatchOutcomeNotOnDocument DataMatchOutcome = "not_on_document"
)

// DataMatchFields holds one outcome per field you asked about; fields you
// did not supply are empty.
type DataMatchFields struct {
	FirstName      DataMatchOutcome `json:"first_name,omitempty"`
	LastName       DataMatchOutcome `json:"last_name,omitempty"`
	DateOfBirth    DataMatchOutcome `json:"date_of_birth,omitempty"`
	DocumentNumber DataMatchOutcome `json:"document_number,omitempty"`
	Nationality    DataMatchOutcome `json:"nationality,omitempty"`
}

// DataMatchCheck is the data-match verdict. Passed is true only when every
// requested field matched.
type DataMatchCheck struct {
	Performed bool            `json:"performed"`
	Passed    bool            `json:"passed"`
	Fields    DataMatchFields `json:"fields"`
}

// LivenessCheck is a liveness detection outcome.
type LivenessCheck struct {
	Performed bool `json:"performed"`
	Passed    bool `json:"passed"`
}

// AgeCheck is an age verification outcome.
type AgeCheck struct {
	Performed bool `json:"performed"`
	Passed    bool `json:"passed"`

	// Gate is the session's min_age as stored (12 to 25), whatever completed
	// the session. A session started at 19 reports 19, also when the camera
	// checked it with the 21 model, so a backend that requires 21 refuses it.
	// In Auto Mode the gate differs per country (the highest of the local
	// rule for the visitor's country, the content category's default where
	// there is none, the website's saved minimum age and the init min_age).
	//
	// Use AgeBracket() or ProvesAge() rather than reading Gate directly: they
	// also require a passed, non-test session. Gate is set even when
	// Performed is false, for a Xident ID reuse or an EU wallet presentation.
	//
	// Gate is 0 when the session tested no age threshold. An ID verification
	// (Purpose "id_verification") has none, so its result carries no gate,
	// even when Passed is true because the document's date of birth was read.
	Gate int `json:"gate,omitempty"`
}

// DocumentCheck is a document (OCR) verification outcome.
type DocumentCheck struct {
	Performed bool `json:"performed"`
	Passed    bool `json:"passed"`

	// DocumentType is the kind of document read (e.g. "passport",
	// "drivers_license"), set when document verification was performed.
	DocumentType string `json:"document_type,omitempty"`

	// Country is the ISO 3166-1 alpha-2 ISSUING country extracted from the
	// presented document. Absent when no document was processed. (Servers
	// before 2026-08-04 wrongly sent the IP-derived country here; the
	// user's connection country is now the top-level IPCountry field.)
	Country string `json:"country,omitempty"`
}

// FaceMatchCheck is a face-comparison outcome (selfie against document photo).
type FaceMatchCheck struct {
	Performed bool `json:"performed"`
	Passed    bool `json:"passed"`
}

// EUWalletCheck reports an EU Digital Identity Wallet presentation.
type EUWalletCheck struct {
	Performed bool `json:"performed"`
	Passed    bool `json:"passed"`
}

// AMLCheck reports sanctions/PEP screening of the extracted identity.
type AMLCheck struct {
	Performed bool `json:"performed"`
	Passed    bool `json:"passed"`
}

// Risk is the session's risk assessment.
//
// A struct rather than a bare string, matching the wire, so future signals get
// a home without another breaking change -- the same reason the API models it
// as an object. Nil when the session produced no risk signals (the field is
// omitempty on the wire), so always nil-check before reading Band.
type Risk struct {
	// Band is the coarse risk bucket: "low", "medium" or "high". Treat the set
	// as open and handle a default.
	Band string `json:"band"`
}

// IsVerified returns true if the user PASSED verification.
//
// This is the check to gate on. It is false for a session that ran all the
// way through the flow but did not meet the age threshold -- that session is
// SessionStatusFailed with Reason "age_below_threshold".
func (s *SessionResult) IsVerified() bool {
	return s.Status == SessionStatusSuccess
}

// IsFailed returns true if the session failed verification.
func (s *SessionResult) IsFailed() bool {
	return s.Status == SessionStatusFailed
}

// IsPending returns true while there is no outcome: the visitor is not done
// (pending, in_progress), a person reviews the document
// (pending_tenant_review), or the visitor was asked to try again
// (awaiting_retake).
func (s *SessionResult) IsPending() bool {
	switch s.Status {
	case SessionStatusPending, SessionStatusInProgress,
		SessionStatusPendingTenantReview, SessionStatusAwaitingRetake:
		return true
	default:
		return false
	}
}

// IsTerminal returns true when the session has ended (success, failed,
// canceled, claimed, expired or retaken). A failed one can still change, for
// example to retaken when the person tries again on the page.
func (s *SessionResult) IsTerminal() bool {
	return s.Status.IsTerminal()
}

// AgeBracket returns the minimum age this result proves: Checks.Age.Gate of
// a passed session, or nil when it proved none. For the current result shape
// this is the session's min_age as stored, for example 19, so it is not
// always one of 12, 15, 18, 21 or 25. The name is historical. It follows the
// same rule as
// ProvesAge, so the two never disagree: the session passed (IsVerified), it
// is not a test-key result, and Checks.Age.Gate is present. ProvesAge(n) is
// true exactly when AgeBracket() is not nil and is at least n.
//
// Like ProvesAge, it does not look at Checks.Age.Performed or Passed: a
// Xident ID reuse and an EU wallet presentation pass with both false,
// because that session ran no age check of its own, and their gate is the
// age the API stands behind.
//
// Nil, never 0, when there is no gate: an ID verification passes with no
// gate, and returning 0 would claim a proven age of 0. A failed session
// proves no age either, whatever its gate. A test-key result (Test) is nil here;
// use AgeBracketAllowingTest in local development with a test key.
func (s *SessionResult) AgeBracket() *int {
	if s.Test {
		return nil
	}
	return s.ageBracketIgnoringTest()
}

// AgeBracketAllowingTest is AgeBracket that also reports the gate of a
// test-key result. The same rule as ProvesAgeAllowingTest: only for local
// development, never in production code.
func (s *SessionResult) AgeBracketAllowingTest() *int {
	return s.ageBracketIgnoringTest()
}

func (s *SessionResult) ageBracketIgnoringTest() *int {
	if !s.passedWithVerdict() || s.Checks.Age.Gate <= 0 {
		return nil
	}
	gate := s.Checks.Age.Gate
	return &gate
}

// ProvesAge reports whether this result proves that the person is at least
// minAge years old: the session passed (IsVerified, and the Verified field
// is exactly true; a result with Verified false or missing proves nothing) and the age threshold it
// was decided at (Checks.Age.Gate) is present and is minAge or higher.
//
// It does not look at Checks.Age.Performed or Checks.Age.Passed, on purpose.
// A returning user who reuses the age already proven on their Xident ID
// (VerificationType "xident_id") gets a passed session with the gate, but
// this session captured no new age evidence, so both of those are false. The
// verdict and the gate are what the API stands behind.
//
// Pass the age YOUR site requires, from your own server config, never a
// value from the request. The gate is the MinAge you sent to Init, stored
// exactly (19 stays 19), so a session started with your required age has a
// gate of that age and passes. A session started at 19 does not prove 21.
//
// In Auto Mode, pass the lowest age your backend itself accepts, or compare
// Checks.Age.Gate with your own rule for the visitor's country. A higher
// value only refuses visitors the session passed; it never lets one
// through. Never pass 0.
//
// It returns false for:
//   - a result that did not pass;
//   - an ID verification: its result carries no gate, because it tested no
//     age threshold, even when the document's date of birth was read;
//   - a result whose gate is lower than minAge, for example an 18+ result
//     shown to a 21+ check;
//   - minAge below 1: a required age that is not set never counts as proven.
//
// It does not check WHO the result is for. Also compare ExternalUserID with
// the user your server started the verification for, or a person can hand in
// a result token that someone else earned.
//
// It also returns false for a test-key verdict (Test is true): a test
// session settles at once without checking anyone, yet it carries a gate.
// Use ProvesAgeAllowingTest only in local development with a test key.
func (s *SessionResult) ProvesAge(minAge int) bool {
	return !s.Test && s.provesAgeIgnoringTest(minAge)
}

// ProvesAgeAllowingTest is ProvesAge that also accepts a test-key verdict.
//
// Only for local development, where every session comes from a sk_test_ or
// ak_test_ key and settles without a real check. Never call it in production
// code: there a test result must grant nothing. An ID verification still
// proves no age, test or not.
func (s *SessionResult) ProvesAgeAllowingTest(minAge int) bool {
	return s.provesAgeIgnoringTest(minAge)
}

func (s *SessionResult) provesAgeIgnoringTest(minAge int) bool {
	if minAge < 1 || !s.passedWithVerdict() {
		return false
	}
	gate := s.Checks.Age.Gate
	return gate > 0 && gate >= minAge
}

// passedWithVerdict is the verdict test every age-proof helper uses: the
// status is success AND the decoded Verified field is true. IsVerified()
// alone reads only the status, so a payload with status success and
// "verified": false (or no verified key at all, which decodes to false)
// must not prove an age. IsVerified() itself is unchanged for other callers.
func (s *SessionResult) passedWithVerdict() bool {
	return s.IsVerified() && s.Verified
}

// Method returns the verification TYPE for this session -- which path
// produced the verdict ("full" for a
// document + face match, "age_check" browser-only, "xident_id" reuse,
// "eu_wallet" a wallet presentation).
// Returns an empty string if the server did not send one.
func (s *SessionResult) Method() string {
	return s.VerificationType
}
