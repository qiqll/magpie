package provider

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// Antigravity keeps its built-in here (flyingfish, 2026-11-27): Google
// still bans accounts it sees on Code Assist through its own client, as
// upstream said when it retired the built-in, and the owner chose to keep
// it rather than move accounts to the plugin. A saved account is listed,
// its usage is read and Google is asked with it, as before the retirement;
// it is never moved onto its plugin by itself.
func TestAntigravityKeptWithItsBuiltIn(t *testing.T) {
	f := &fakeGoogle{quota: `{"buckets":[]}`, models: `{"models":{}}`}
	googleSandbox(t, f)
	exp := time.Now().Add(time.Hour).UnixMilli()
	if err := addGoogleLogin("antigravity", "ag@example.com", "", googleAuth{AccessToken: "at-ag", RefreshToken: "rt-ag", Project: "proj-ag", Expiry: exp}); err != nil {
		t.Fatal(err)
	}
	ForgetAccounts()

	if BuiltinRetired("antigravity") || PluginServes("antigravity") {
		t.Fatal("antigravity's built-in is retired")
	}
	if slices.Contains(retiring(), "antigravity") {
		t.Fatal("antigravity is moved onto its plugin by itself")
	}
	if ls := googleLogins("antigravity"); len(ls) != 1 || ls[0].User != "ag@example.com" {
		t.Fatalf("googleLogins(antigravity) = %+v, want the saved account", ls)
	}
	if _, ok := googleAccountOf("antigravity"); !ok {
		t.Fatal("googleAccountOf(antigravity) gave no account: the built-in doesn't serve it")
	}
}

// Antigravity's export as CLIProxyAPI's auth file is back with its built-in:
// an account with a refresh token becomes one.
func TestCLIProxyExportsAntigravity(t *testing.T) {
	googleSandbox(t, &fakeGoogle{})
	if err := addGoogleLogin("antigravity", "ag@example.com", "", googleAuth{RefreshToken: "rt-ag", Project: "proj-ag"}); err != nil {
		t.Fatal(err)
	}
	ForgetAccounts()
	name, data, err := CLIProxyAuthFile("antigravity", "ag@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if name != "antigravity-ag@example.com.json" || !strings.Contains(string(data), `"refresh_token": "rt-ag"`) {
		t.Fatalf("exported %s: %s", name, data)
	}
}

// A kept built-in is offered to no move: not the hourly one (MoveRetiring),
// not the Providers line's (MoveCandidates), not HandOver's list, while
// its saved accounts are there to move.
func TestAntigravityOfferedNoMove(t *testing.T) {
	googleSandbox(t, &fakeGoogle{})
	if err := addGoogleLogin("antigravity", "ag@example.com", "", googleAuth{RefreshToken: "rt-ag", Project: "proj-ag"}); err != nil {
		t.Fatal(err)
	}
	ForgetAccounts()
	if Deprecated("antigravity") || slices.Contains(DeprecatedIDs(), "antigravity") {
		t.Fatal("antigravity is deprecated")
	}
	if !Movable("antigravity") {
		t.Fatal("antigravity can't be moved by hand any more")
	}
	for _, c := range MoveCandidates() {
		if c.ID == "antigravity" {
			t.Fatalf("antigravity is a move candidate: %+v", c)
		}
	}
	if _, moved := MoveRetiring(context.Background())["antigravity"]; moved {
		t.Fatal("the hourly move tried antigravity")
	}
	if Moved("antigravity") {
		t.Fatal("antigravity was moved")
	}
}
