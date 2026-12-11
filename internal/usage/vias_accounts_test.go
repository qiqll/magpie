package usage

import (
	"reflect"
	"testing"
	"time"
)

// The Sessions page marks each session with the subscription account that
// answered it (sessionJSON.Accounts, managedJSON.Accounts): the index it
// already asks for a session's Vias names them too, the most calls first,
// counts only the calls after the since it was asked from, and names none
// for a session no account answered (a key).
func TestViasNameEachSessionsAccounts(t *testing.T) {
	pageHome(t)
	settleLogClock(t)
	now := Clock()
	at := func(ago time.Duration) time.Time { return now.Add(-ago) }
	Append(Record{Time: at(3 * time.Hour), Agent: "claude", Session: "s", Provider: "claude", ProviderAccount: "b@example.com", Model: "m", Input: 1, Status: 200})
	Append(Record{Time: at(2 * time.Hour), Agent: "claude", Session: "s", Provider: "claude", ProviderAccount: "a@example.com", Model: "m", Input: 1, Status: 200})
	Append(Record{Time: at(90 * time.Minute), Agent: "claude", Session: "s", Provider: "claude", ProviderAccount: "a@example.com", Model: "m", Input: 1, Status: 200})
	Append(Record{Time: at(80 * time.Minute), Agent: "claude", Session: "keyed", Provider: "claude", Model: "m", Input: 1, Status: 200})

	if got := Vias(time.Time{}).AccountsOf("claude|s"); !reflect.DeepEqual(got, []string{"a@example.com", "b@example.com"}) {
		t.Fatalf("accounts %q, want a then b (a answered the most calls)", got)
	}
	if got := Vias(time.Time{}).AccountsOf("claude|keyed"); got != nil {
		t.Fatalf("a key's session names %q", got)
	}
	// a session first seen before the since counts the accounts its calls
	// since it were answered by, as Of does
	if got := Vias(at(100 * time.Minute)).AccountsOf("claude|s"); !reflect.DeepEqual(got, []string{"a@example.com"}) {
		t.Fatalf("since 100 minutes ago %q, want a alone", got)
	}
}
