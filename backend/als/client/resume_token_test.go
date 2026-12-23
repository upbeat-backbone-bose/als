package client

import (
	"encoding/hex"
	"testing"
)

// The resume token is the credential of a session: the session id alone
// must not be enough to take a session over.

// TestNewSessionHasDistinctResumeTokens pins that every session gets its
// own random secret.
func TestNewSessionHasDistinctResumeTokens(t *testing.T) {
	a := NewSession()
	b := NewSession()

	if a.ResumeToken() == "" {
		t.Fatal("the first session has no resume token")
	}
	if b.ResumeToken() == "" {
		t.Fatal("the second session has no resume token")
	}
	if a.ResumeToken() == b.ResumeToken() {
		t.Error("two sessions share the same resume token")
	}
}

// TestResumeTokenIsHexEncoded pins the wire format: 32 random bytes, hex
// encoded (64 lower-case hex characters).
func TestResumeTokenIsHexEncoded(t *testing.T) {
	token := NewSession().ResumeToken()

	if len(token) != 64 {
		t.Fatalf("the resume token is %d characters long; want 64", len(token))
	}
	raw, err := hex.DecodeString(token)
	if err != nil {
		t.Fatalf("the resume token is not hex: %v", err)
	}
	if len(raw) != 32 {
		t.Errorf("the resume token carries %d bytes; want 32", len(raw))
	}
}

// TestMatchesResumeToken pins the comparison: only the session's own token
// matches, and an empty token matches nothing.
func TestMatchesResumeToken(t *testing.T) {
	a := NewSession()
	b := NewSession()

	if !a.MatchesResumeToken(a.ResumeToken()) {
		t.Error("a session must match its own resume token")
	}
	if a.MatchesResumeToken(b.ResumeToken()) {
		t.Error("a session must not match another session's resume token")
	}
	if a.MatchesResumeToken("") {
		t.Error("an empty token must not match")
	}
	if a.MatchesResumeToken("wrong") {
		t.Error("a wrong token must not match")
	}
}

// TestMatchesResumeTokenOnBareStruct pins that a session without a secret
// (a bare struct literal) matches nothing -- not even the empty token.
func TestMatchesResumeTokenOnBareStruct(t *testing.T) {
	bare := &ClientSession{}

	if bare.ResumeToken() != "" {
		t.Errorf("a bare session reports the resume token %q; want an empty string", bare.ResumeToken())
	}
	if bare.MatchesResumeToken("") {
		t.Error("a bare session must not match the empty token")
	}
	if bare.MatchesResumeToken("anything") {
		t.Error("a bare session must not match any token")
	}
}
