package xident

import (
	"encoding/json"
	"os"
	"testing"
)

// website_public_key is OPTIONAL on the wire (added to the API in api #186).
// Two fixtures pin both states: the base golden has no key and must parse to
// "", the website golden has it and must parse to its value.

func TestWebsitePublicKey_AbsentOnTheBaseGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/tenant_result_v1.golden.json")
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var result SessionResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.WebsitePublicKey != "" {
		t.Fatalf("website_public_key must be empty when the API omits it, got %q", result.WebsitePublicKey)
	}
}

func TestWebsitePublicKey_ParsedFromItsGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/tenant_result_v1_website.golden.json")
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var result SessionResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.WebsitePublicKey != "pk_live_golden0001" {
		t.Fatalf("WebsitePublicKey = %q, want pk_live_golden0001", result.WebsitePublicKey)
	}
}
