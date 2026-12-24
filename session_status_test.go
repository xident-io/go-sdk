package xident

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The existing helper tests (session_result_test.go) compare SessionStatus
// CONSTANTS against each other, so they pass whatever string those constants
// hold. That is what let this SDK ship comparing against "completed" for the
// entire window after the API renamed the verdict to "success": every test was
// green and every verified user was reported unverified.
//
// The tests below pin the wire LITERALS instead.

func TestSessionStatusWireValues(t *testing.T) {
	// These strings are the API contract. Changing one here without changing
	// the API is how an SDK silently stops recognising a real verdict.
	for _, tt := range []struct {
		status SessionStatus
		want   string
	}{
		{SessionStatusPending, "pending"},
		{SessionStatusInProgress, "in_progress"},
		{SessionStatusSuccess, "success"},
		{SessionStatusFailed, "failed"},
		{SessionStatusCanceled, "canceled"},
		{SessionStatusClaimed, "claimed"},
		{SessionStatusExpired, "expired"},
		{SessionStatusPendingTenantReview, "pending_tenant_review"},
		{SessionStatusAwaitingRetake, "awaiting_retake"},
		{SessionStatusRetaken, "retaken"},
	} {
		if string(tt.status) != tt.want {
			t.Errorf("wire value = %q, want %q", string(tt.status), tt.want)
		}
	}
}

// The deprecated alias must resolve to the CURRENT value, not the historical
// one. Existing consumer code says `result.Status == SessionStatusCompleted`;
// if that constant still held "completed" the comparison would compile and
// quietly return false for every verified user.
func TestDeprecatedCompletedAliasResolvesToSuccess(t *testing.T) {
	if SessionStatusCompleted != SessionStatusSuccess {
		t.Fatalf("SessionStatusCompleted = %q, must equal SessionStatusSuccess (%q)",
			SessionStatusCompleted, SessionStatusSuccess)
	}

	// The end-to-end shape of the compatibility promise.
	r := &SessionResult{Status: SessionStatusSuccess}
	if r.Status != SessionStatusCompleted {
		t.Error("pre-rename consumer code comparing against SessionStatusCompleted no longer matches a verified session")
	}
}

func TestSessionStatusUnmarshalNormalisesLegacyValue(t *testing.T) {
	for _, tt := range []struct {
		name     string
		wire     string
		want     SessionStatus
		verified bool
		terminal bool
	}{
		{"current value", `"success"`, SessionStatusSuccess, true, true},
		{"legacy value from a pre-migration-120 deployment", `"completed"`, SessionStatusSuccess, true, true},
		{"failed", `"failed"`, SessionStatusFailed, false, true},
		{"canceled, American spelling is the only spelling", `"canceled"`, SessionStatusCanceled, false, true},
		{"pending", `"pending"`, SessionStatusPending, false, false},
		// Forgiving on purpose: a status added server-side later must not
		// break an already-released SDK, and an unrecognised value must not
		// be mistaken for a finished verification.
		{"unknown value passes through and is not terminal", `"quarantined"`, SessionStatus("quarantined"), false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got SessionStatus
			if err := json.Unmarshal([]byte(tt.wire), &got); err != nil {
				t.Fatalf("unmarshal %s: %v", tt.wire, err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			if gotT := got.IsTerminal(); gotT != tt.terminal {
				t.Errorf("IsTerminal() = %v, want %v", gotT, tt.terminal)
			}
			if gotV := (&SessionResult{Status: got}).IsVerified(); gotV != tt.verified {
				t.Errorf("IsVerified() = %v, want %v", gotV, tt.verified)
			}
		})
	}
}

// Every word that this package knows, and what the two helpers say to it. The API
// sends all of them but "claimed", which it reports as "success". The four words
// of a review had no constant, and IsPending and IsTerminal were both false
// for them: a site that waited for one of the two waited for ever, also on a
// session that was over.
func TestEveryWordOfTheAPIIsPendingOrTerminal(t *testing.T) {
	for _, tt := range []struct {
		wire     string
		want     SessionStatus
		terminal bool
	}{
		{"pending", SessionStatusPending, false},
		{"in_progress", SessionStatusInProgress, false},
		{"pending_tenant_review", SessionStatusPendingTenantReview, false},
		{"awaiting_retake", SessionStatusAwaitingRetake, false},
		{"success", SessionStatusSuccess, true},
		{"failed", SessionStatusFailed, true},
		{"canceled", SessionStatusCanceled, true},
		{"claimed", SessionStatusClaimed, true},
		{"expired", SessionStatusExpired, true},
		{"retaken", SessionStatusRetaken, true},
	} {
		t.Run(tt.wire, func(t *testing.T) {
			var r SessionResult
			if err := json.Unmarshal([]byte(`{"token":"xtk_a","status":"`+tt.wire+`"}`), &r); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if r.Status != tt.want {
				t.Errorf("Status = %q, want %q", r.Status, tt.want)
			}
			if got := r.IsTerminal(); got != tt.terminal {
				t.Errorf("IsTerminal() = %v, want %v", got, tt.terminal)
			}
			if got := r.IsPending(); got == tt.terminal {
				t.Errorf("IsPending() = %v, want %v", got, !tt.terminal)
			}
			// None of the new words is a pass or a refusal.
			if got := r.IsVerified(); got != (tt.wire == "success") {
				t.Errorf("IsVerified() = %v", got)
			}
			if got := r.IsFailed(); got != (tt.wire == "failed") {
				t.Errorf("IsFailed() = %v", got)
			}
		})
	}
}

// The README promises it: a word of a later API is passed on as it is, and it is
// neither pending nor over. A guess in one direction would let a site wait for
// ever, a guess in the other would end a check that still runs.
func TestAnUnknownWordIsPassedOnAndBothHelpersAreFalse(t *testing.T) {
	const word = "a_word_of_next_year"
	var r SessionResult
	if err := json.Unmarshal([]byte(`{"token":"xtk_a","status":"`+word+`"}`), &r); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if r.Status != word {
		t.Errorf("Status = %q, want %q", r.Status, word)
	}
	if r.IsPending() || r.IsTerminal() || r.IsVerified() || r.IsFailed() {
		t.Errorf("IsPending %v, IsTerminal %v, IsVerified %v, IsFailed %v: want all false",
			r.IsPending(), r.IsTerminal(), r.IsVerified(), r.IsFailed())
	}
}

// The result says that a review is open, or that the reviewer wants new photos,
// not the address: anyone can edit an address. So the examples ask the result,
// after they read it. Each value is set once and reaches the answer as it is: a
// review is no pass, and new photos are no refusal.
func TestExamplesAnswerAReviewAndNewPhotos(t *testing.T) {
	answer := regexp.MustCompile(`"verified":\s+verified,\s+"under_review":\s+underReview,\s+"verify_again":\s+verifyAgain[,}]`)
	for _, name := range []string{"basic", "echo", "fiber", "gin"} {
		code, err := os.ReadFile(filepath.Join("examples", name, "main.go"))
		if err != nil {
			t.Fatal(err)
		}
		_, callback, found := strings.Cut(string(code), ".GetResult(")
		if !found {
			t.Fatalf("examples/%s does not read the result", name)
		}
		for variable, line := range map[string]string{
			"verified":    "verified := provesAge && session.ExternalUserID == userID\n",
			"underReview": "underReview := session.Status == xident.SessionStatusPendingTenantReview\n",
			"verifyAgain": "verifyAgain := session.Status == xident.SessionStatusAwaitingRetake\n",
		} {
			if !strings.Contains(callback, line) {
				t.Errorf("examples/%s has no line %q", name, line)
			}
			if n := len(regexp.MustCompile(`\b`+variable+`\s*:?=[^=]`).FindAllString(callback, -1)); n != 1 {
				t.Errorf("examples/%s sets %s %d times, want once", name, variable, n)
			}
		}
		if !answer.MatchString(callback) {
			t.Errorf("examples/%s does not send the three values as they are", name)
		}
	}
}

func TestReadmeAnswersAReviewAndNewPhotos(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	callbacks := strings.Split(string(readme), `http.Error(w, "Not verified", http.StatusForbidden)`)
	if len(callbacks) != 3 {
		t.Fatalf("found %d callbacks in the README, want 2", len(callbacks)-1)
	}
	for i, callback := range callbacks[:2] {
		// The token can belong to somebody else, and a pass can be one at a lower age.
		condition := `if session.ProvesAge(requiredMinAge) && session.ExternalUserID == signedInUserID(r) && forThisWebsite {`
		if n := strings.Count(callback, condition); n != 1 {
			t.Errorf("callback %d of the README asks for the person, the age and the website %d times, want once", i+1, n)
		}
		for status, text := range map[string]string{
			"PendingTenantReview": "A person still checks your document",
			"AwaitingRetake":      "New photos are needed, please start again",
		} {
			want := regexp.MustCompile(`if session\.Status == xident\.SessionStatus` + status + ` \{\s+fmt\.Fprintln\(w, "` + text + `"\)\s+return\s+\}`)
			if !want.MatchString(callback) {
				t.Errorf("callback %d of the README does not answer %s with %q", i+1, status, text)
			}
		}
	}
}

// A reviewer's decision sends review.approved or review.rejected, and never also
// session.success. A site that knows only session.success never lets the person
// in whom a reviewer passed.
func TestWebhookExamplesKnowADecision(t *testing.T) {
	pass := regexp.MustCompile(`case "session\.success", "session\.completed", "review\.approved":`)
	refused := regexp.MustCompile(`case "review\.rejected":\s+if event\.Data\["status"\] == "awaiting_retake" \{\n(\s+//.*\n)?.*([Nn]ew photos needed).*\n\s+\} else \{\n.*([Rr]efused by a reviewer)`)
	files := []string{"example_test.go"}
	for _, name := range []string{"basic", "echo", "fiber", "gin"} {
		files = append(files, filepath.Join("examples", name, "main.go"))
	}
	for _, file := range files {
		code, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !pass.Match(code) {
			t.Errorf("%s: review.approved does not share the branch of session.success", file)
		}
		if !refused.Match(code) {
			t.Errorf("%s: review.rejected is missing, its status is not read, or an answer stands in the wrong branch", file)
		}
	}
	// The two texts with an if instead of a switch.
	// The whole condition: with "||" a pass that proves no age would open the door.
	for file, condition := range map[string]string{
		"README.md":   "\n    if result.ProvesAge(requiredMinAge) && startedFor(result.ExternalUserID) && forThisWebsite {\n        // grant access",
		"webhooks.go": "\n//\t    if result.ProvesAge(requiredMinAge) && startedFor(result.ExternalUserID) {\n//\t        // grant access",
	} {
		code, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(code), `if event.Type == "session.success" || event.Type == "review.approved" {`) {
			t.Errorf("%s: review.approved does not share the branch of session.success", file)
		}
		if n := strings.Count(string(code), "// grant access to result.ExternalUserID"); n != 1 || !strings.Contains(string(code), condition) {
			t.Errorf("%s: access is granted %d times, want once and only after %q", file, n, condition)
		}
	}
}

// The old session of a person who starts again still sends session.expired. And
// a loop on IsPending runs through the review and the wait for new photos.
func TestReadmeSaysHowLongAndWhichEventsToIgnore(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(readme)), " ")
	for _, want := range []string{
		"- `session.expired` comes when nobody decides in time, and also when the new photos never came.",
		"Keep the token of the newest one, and ignore events of the older ones. Otherwise a late `session.expired` of the old session can take away the access that the new one gave.",
		"**A loop on `session.IsPending()` now runs through a whole review and the wait for new photos, and that can take up to about two days.**",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the README does not say %q", want)
		}
	}
}

// Normalisation must survive being nested in the real DTO -- a custom
// UnmarshalJSON on a field type is easy to bypass by accident (for example by
// decoding into map[string]any and casting).
func TestSessionResultNormalisesLegacyStatusAndCarriesReason(t *testing.T) {
	var r SessionResult
	body := `{"id":"sess_1","status":"completed","created_at":"2026-07-30T00:00:00Z"}`
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !r.IsVerified() {
		t.Errorf("legacy %q status did not normalise inside SessionResult: got %q", "completed", r.Status)
	}

	var failed SessionResult
	body = `{"id":"sess_2","status":"failed","reason":"age_below_threshold","created_at":"2026-07-30T00:00:00Z"}`
	if err := json.Unmarshal([]byte(body), &failed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if failed.IsVerified() {
		t.Error("a session that missed the age threshold must not report verified")
	}
	if failed.Reason != "age_below_threshold" {
		t.Errorf("Reason = %q, want %q", failed.Reason, "age_below_threshold")
	}
}

func TestSessionStatusUnmarshalRejectsNonString(t *testing.T) {
	var s SessionStatus
	if err := json.Unmarshal([]byte(`{"not":"a string"}`), &s); err == nil {
		t.Error("expected an error decoding an object into SessionStatus")
	}
}

// TestNoStaleStatusLiteralsInSource is this repo's own copy of the guard that
// exists in the api repo.
//
// It is duplicated rather than shared BECAUSE the api guard walks only the api
// module's AST -- it is structurally incapable of seeing a sibling repo, and
// that blind spot is precisely how all seven SDKs kept shipping the old
// vocabulary after the rename. There is no CI spanning the eight repos, so
// each one needs its own.
func TestNoStaleStatusLiteralsInSource(t *testing.T) {
	// Walk subdirectories too. examples/ is shipped documentation -- an
	// integrator copies it verbatim, so a stale literal there is as harmful
	// as one in the library, and the first version of this guard scanned only
	// the root and missed five example files.
	var files []string
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if filepath.Ext(path) == ".go" && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	scanned := 0
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		scanned++

		// The British spelling is gone from every surface, including the
		// browser callback, so it is stale in prose as well as in code --
		// scan the raw text, comments included.
		for i, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, "cancelled") {
				t.Errorf(`%s:%d uses the British "cancelled"; the API uses "canceled" on every surface: %s`,
					name, i+1, strings.TrimSpace(line))
			}
		}

		// "completed" is different: a comment may legitimately explain the
		// rename, so a text scan flags its own documentation. Walk the AST
		// and look at real string literals only.
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, raw, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			// Two legitimate occurrences:
			//   - legacyStatusSuccess: the constant naming the pre-rename
			//     SESSION wire value so UnmarshalJSON can normalise it.
			//   - Face2FAStatusCompleted: face 2FA challenges are a different
			//     resource with a different vocabulary, and "completed" is
			//     their CURRENT wire value -- the July 2026 rename applied to
			//     session verdicts only.
			if spec, ok := n.(*ast.ValueSpec); ok {
				for _, id := range spec.Names {
					if id.Name == "legacyStatusSuccess" || id.Name == "Face2FAStatusCompleted" {
						return false
					}
				}
			}
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || lit.Value != `"completed"` {
				return true
			}
			t.Errorf(`%s:%d hardcodes the literal "completed"; the session pass verdict is "success" (use legacyStatusSuccess for the legacy wire value, or Face2FAStatusCompleted for the 2FA challenge status)`,
				name, fset.Position(lit.Pos()).Line)
			return true
		})
	}

	if scanned == 0 {
		t.Fatal("scanned no source files -- the guard would pass vacuously")
	}
}
