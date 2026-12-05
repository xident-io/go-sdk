package xident

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The API stores min_age exactly since api 53764a0b (2026-11-16): 19 stays 19,
// and checks.age.gate reports the stored age. It no longer rounds the age up
// to a band. These checks keep the old rounding text out of what developers
// read: the README, the Go doc comments and the examples. Whitespace is
// collapsed first, so a phrase wrapped over two lines is still found.
// (projects plans/sdk-min-age-texts.md)

var staleMinAgeWording = []*regexp.Regexp{
	regexp.MustCompile(`(?i)enforced as`),
	regexp.MustCompile(`(?i)\bround(s|ed|ing)?\b(\s+\S+){0,2}\s+(up|to (the )?(next )?band|to 1[2-9]|to 2[0-5])\b`),
	regexp.MustCompile(`(?i)enforces that band`),
	regexp.MustCompile(`(?i)turns 19 into 21`),
	regexp.MustCompile(`(?i)enforce[sd]? (the )?band`),
	regexp.MustCompile(`(?i)\bband 21\b`),
	regexp.MustCompile(`(?i)checked as 21`),
	regexp.MustCompile(`(?i)age band`),
	regexp.MustCompile(`(?i)the band 12`),
	regexp.MustCompile(`(?i)session'?s band`),
	regexp.MustCompile(`(?i)\brounds? it\b`),
}

var (
	whitespace    = regexp.MustCompile(`\s+`)
	commentMarker = regexp.MustCompile(`(?m)^\s*//\s?`)
)

// flatten drops the // that starts each comment line and collapses
// whitespace, so a sentence wrapped over several comment lines reads as one.
func flatten(s string) string {
	return whitespace.ReplaceAllString(commentMarker.ReplaceAllString(s, ""), " ")
}

// wordingFiles lists the repository's .go and .md files. Only those two
// kinds are read: examples/ also holds built binaries. CHANGELOG files are
// history and keep the old wording; this file names the patterns itself.
func wordingFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(strings.ToUpper(name), "CHANGELOG") || name == "wording_test.go" {
			return nil
		}
		if strings.HasSuffix(name, ".go") || strings.HasSuffix(name, ".md") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(files) < 10 {
		t.Fatalf("found %d files, want the whole repository", len(files))
	}
	return files
}

func TestWording_NoMinAgeRounding(t *testing.T) {
	for _, path := range wordingFiles(t) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		text := flatten(string(raw))
		for _, re := range staleMinAgeWording {
			if loc := re.FindStringIndex(text); loc != nil {
				t.Errorf("%s: old min_age wording %q matches %s", path, text[loc[0]:loc[1]], re)
			}
		}
	}
}

// TestWording_PatternsCatchTheOldPhrases fails if a pattern is loosened so far
// that it misses a known stale phrase, or so wide that it flags the new one.
func TestWording_PatternsCatchTheOldPhrases(t *testing.T) {
	stale := []string{
		"Xident rounds it up to the next of 12, 15, 18, 21 or 25",
		"min_age is rounded up to 21",
		"and enforces that band, so 19 is enforced as 21",
		"the API enforces band 21",
		"Gate is the age band the session was held to",
		"the gate is the session's band",
		"19 is checked as 21",
		"The SDK sends the value as given; the API rounds it.",
		"Xident rounds it\n\t// up to the next band",
	}
	for _, phrase := range stale {
		hit := false
		for _, re := range staleMinAgeWording {
			if re.MatchString(flatten(phrase)) {
				hit = true
			}
		}
		if !hit {
			t.Errorf("no pattern catches %q", phrase)
		}
	}
	kept := []string{
		"the camera check starts from the next of 12, 15, 18, 21 or 25 at or above it",
		"So 19 is checked at 19 on a document and from 21 on the camera.",
		"browser-only path -- liveness and/or age bracket recognition, no document",
		"Band is the coarse risk bucket",
	}
	for _, phrase := range kept {
		for _, re := range staleMinAgeWording {
			if re.MatchString(phrase) {
				t.Errorf("pattern %s flags the current wording %q", re, phrase)
			}
		}
	}
}

// TestWording_MinAgeRowSaysAutoMode keeps the Auto Mode rule and the exact age
// in the README's MinAge row and in the InitParams.MinAge doc itself.
func TestWording_MinAgeRowSaysAutoMode(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var row string
	for _, line := range strings.Split(string(readme), "\n") {
		if strings.HasPrefix(line, "| `MinAge` |") {
			row = line
		}
	}
	if row == "" {
		t.Fatal("README.md has no `MinAge` row in the Init parameter table")
	}
	src, err := os.ReadFile("verification.go")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"README.md MinAge row": row, "verification.go": flatten(string(src))} {
		for _, want := range []string{
			"unless the website uses Auto Mode (a content category)",
			"So 19 is checked at 19 on a document and from 21 on the camera",
			"the highest of three ages: the local rule for the visitor's country",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q", name, want)
			}
		}
	}
}
