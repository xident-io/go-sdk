package xident

import (
	"encoding/json"
	"fmt"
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

// inOrder fails unless the text holds every piece once, one after the other. The
// examples are modules of their own, so nothing here can run them.
func inOrder(t *testing.T, name, text string, pieces ...string) {
	t.Helper()
	text = strings.Join(strings.Fields(text), " ")
	from := 0
	for _, piece := range pieces {
		piece = strings.Join(strings.Fields(piece), " ")
		at := strings.Index(text[from:], piece)
		if n := strings.Count(text, piece); n != 1 || at < 0 {
			t.Errorf("%s: %q stands there %d times or in the wrong place, want once after the piece before it", name, piece, n)
			continue
		}
		from += at + len(piece)
	}
}

const tryAgain = "We cannot read your result right now. Please open this page again in a few minutes."

// The visitor comes back with a token in the address. Four questions, in this
// order: is anybody signed in, can the result be read, whose is it, and what does
// it say. The address itself answers nothing: anyone can edit one. A review is no
// pass, new photos are no refusal, and an unread result is neither.
func TestExamplesAnswerTheVisitor(t *testing.T) {
	for name, words := range map[string]struct{ signIn, noToken, unread, stranger, answer string }{
		"basic": {
			`http.Error(w, "Sign in first", http.StatusUnauthorized) return }`,
			`http.Error(w, "Missing token", 400) return }`,
			`http.Error(w, "` + tryAgain + `", http.StatusServiceUnavailable) return }`,
			`http.Error(w, "This result belongs to somebody else", http.StatusForbidden) return }`,
			`json.NewEncoder(w).Encode(map[string]any{`,
		},
		"echo": {
			`return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Sign in first"}) }`,
			`return c.JSON(http.StatusBadRequest, map[string]string{"error": "Missing token"}) }`,
			`return c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "` + tryAgain + `"}) }`,
			`return c.JSON(http.StatusForbidden, map[string]string{"error": "This result belongs to somebody else"}) }`,
			`return c.JSON(http.StatusOK, map[string]any{`,
		},
		"fiber": {
			`return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Sign in first"}) }`,
			`return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Missing token"}) }`,
			`return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "` + tryAgain + `"}) }`,
			`return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "This result belongs to somebody else"}) }`,
			`return c.JSON(fiber.Map{`,
		},
		"gin": {
			`c.JSON(http.StatusUnauthorized, gin.H{"error": "Sign in first"}) return }`,
			`c.JSON(http.StatusBadRequest, gin.H{"error": "Missing token"}) return }`,
			`c.JSON(http.StatusServiceUnavailable, gin.H{"error": "` + tryAgain + `"}) return }`,
			`c.JSON(http.StatusForbidden, gin.H{"error": "This result belongs to somebody else"}) return }`,
			`c.JSON(http.StatusOK, gin.H{`,
		},
	} {
		code, err := os.ReadFile(filepath.Join("examples", name, "main.go"))
		if err != nil {
			t.Fatal(err)
		}
		_, callback, found := strings.Cut(string(code), `"/callback", func(`)
		if !found {
			t.Fatalf("examples/%s has no callback", name)
		}
		callback, _, _ = strings.Cut(callback, `"/webhook"`)
		inOrder(t, "examples/"+name, callback,
			"if !ok { "+words.signIn,
			`if token == "" { `+words.noToken,
			`Verification.GetResult(ctx, token) if err != nil {`,
			`log.Printf("Could not read the Xident result: %v", err) `+words.unread,
			"if session.ExternalUserID != userID { "+words.stranger,
			"verified := session.ProvesAge(requiredMinAge)",
			"if allowTestResults { verified = session.ProvesAgeAllowingTest(requiredMinAge) }",
			"underReview := session.Status == xident.SessionStatusPendingTenantReview",
			"verifyAgain := session.Status == xident.SessionStatusAwaitingRetake",
			words.answer,
			`"verified": verified, "under_review": underReview, "verify_again": verifyAgain`,
		)
		for _, variable := range []string{"underReview", "verifyAgain"} {
			if n := len(regexp.MustCompile(`\b`+variable+`\s*:?=[^=]`).FindAllString(callback, -1)); n != 1 {
				t.Errorf("examples/%s sets %s %d times, want once", name, variable, n)
			}
		}
		if n := len(regexp.MustCompile(`\bverified\s*:?=[^=]`).FindAllString(callback, -1)); n != 2 {
			t.Errorf("examples/%s sets verified %d times, want twice", name, n)
		}
	}
}

func TestReadmeAnswersTheVisitor(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	callbacks := strings.Split(string(readme), `HandleFunc("/callback", func(`)
	if len(callbacks) != 3 {
		t.Fatalf("found %d callbacks in the README, want 2", len(callbacks)-1)
	}
	for i, callback := range callbacks[1:] {
		callback, _, _ = strings.Cut(callback, "log.Fatal(http.ListenAndServe(")
		inOrder(t, fmt.Sprintf("callback %d of the README", i+1), callback,
			`userID := signedInUserID(r) if userID == "" { http.Error(w, "Sign in first", http.StatusUnauthorized) return }`,
			`if token == "" { http.Error(w, "Missing token", 400) return }`,
			`Verification.GetResult(r.Context(), token) if err != nil {`,
			`log.Printf("Could not read the Xident result: %v", err) http.Error(w, "`+tryAgain+`", http.StatusServiceUnavailable) return }`,
			`if session.ExternalUserID != userID { http.Error(w, "This result belongs to somebody else", http.StatusForbidden) return }`,
			`forThisWebsite := session.WebsitePublicKey == "" || session.WebsitePublicKey == ourPublicKey if session.ProvesAge(requiredMinAge) && forThisWebsite {`,
			`if session.Status == xident.SessionStatusPendingTenantReview { fmt.Fprintln(w, "A person still checks your document") return }`,
			`if session.Status == xident.SessionStatusAwaitingRetake { fmt.Fprintln(w, "New photos are needed, please start again") return }`,
			`http.Error(w, "Not verified", http.StatusForbidden)`,
		)
	}
}

// Up to 3.4.0 the two constants do not exist, so a copied file does not compile.
func TestExamplesSayWhichVersionTheyNeed(t *testing.T) {
	for file, want := range map[string]string{
		"README.md":              "This README needs version 3.5.0 or later of this package",
		"examples/basic/main.go": "This example needs version 3.5.0 or later of this package.",
		"examples/echo/main.go":  "This example needs version 3.5.0 or later of this package.",
		"examples/fiber/main.go": "This example needs version 3.5.0 or later of this package.",
		"examples/gin/main.go":   "This example needs version 3.5.0 or later of this package.",
	} {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(text), want); n != 1 {
			t.Errorf("%s says %q %d times, want once", file, want, n)
		}
	}
}

// Xident counts every 2xx as delivered, so a wrong signature needs a 400. The
// secret comes from the environment, and nothing stands in for a missing one.
func TestExamplesRefuseAnUnsignedWebhook(t *testing.T) {
	fromEnvironment := `webhookSecret := os.Getenv("XIDENT_WEBHOOK_SECRET")`
	for name, refusal := range map[string]string{
		"basic": `http.Error(w, "Invalid signature", 400) return }`,
		"echo":  `return c.JSON(http.StatusBadRequest, map[string]string{"error": "Invalid signature"}) }`,
		"fiber": `return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{ "error": "Invalid signature", }) }`,
		"gin":   `c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid signature"}) return }`,
	} {
		code, err := os.ReadFile(filepath.Join("examples", name, "main.go"))
		if err != nil {
			t.Fatal(err)
		}
		inOrder(t, "examples/"+name, string(code),
			fromEnvironment,
			`Webhooks.ConstructEvent(body, signature, webhookSecret) if err != nil {`,
			refusal,
		)
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	inOrder(t, "README.md", string(readme),
		`ConstructEvent(body, sig, os.Getenv("XIDENT_WEBHOOK_SECRET"))`,
		`if err != nil { http.Error(w, "Invalid signature", 400) return }`,
	)
}

// A program that somebody built here is no example.
func TestNoBuiltProgramsAmongTheExamples(t *testing.T) {
	err := filepath.WalkDir("examples", func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if ext := filepath.Ext(path); ext != ".go" && ext != ".mod" && ext != ".sum" {
			t.Errorf("%s is not a source file", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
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
	// In the README also the line that says what "this website" means.
	for file, condition := range map[string]string{
		"README.md": "\n    forThisWebsite := result.WebsitePublicKey == \"\" || result.WebsitePublicKey == ourPublicKey" +
			"\n    if result.ProvesAge(requiredMinAge) && startedFor(result.ExternalUserID) && forThisWebsite {\n        // grant access",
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
func TestReadmeSaysHowLongAndWhichSessionCounts(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(readme)), " ")
	for _, want := range []string{
		"- `session.expired` comes when nobody decides in time, and also when the new photos never came.",
		"A yes for any of them counts, also for an older one. An expired or canceled session never takes access away, and a fail does so only when it is about the newest session and came after the yes.",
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
