package renewal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// T-363: a renewal the user records is a state magpie knows and a time
// from 2000 on and at most ten years ahead; either may stand alone, and a
// time is kept in UTC to the second.
func TestCheckRenewal(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		r    Renewal
		want bool
	}{
		{Renewal{}, true},
		{Renewal{State: Renewed}, true},
		{Renewal{State: Unrenewed}, true},
		{Renewal{State: Expired}, true},
		{Renewal{At: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}, true},
		{Renewal{State: Renewed, At: time.Date(1999, 12, 31, 23, 59, 59, 0, time.UTC)}, false},
		{Renewal{State: Renewed, At: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)}, true},
		{Renewal{State: Renewed, At: now.AddDate(10, 0, 0)}, true},
		{Renewal{State: Renewed, At: now.AddDate(10, 0, 1)}, false},
		{Renewal{State: "paid"}, false},
		{Renewal{State: "RENEWED"}, false},
	} {
		if err := CheckRenewal(c.r, now); (err == nil) != c.want {
			t.Errorf("%+v: %v, want kept %v", c.r, err, c.want)
		}
	}
	// a time in a zone of its own is kept in UTC, to the second
	sh := time.FixedZone("UTC+8", 8*3600)
	got := NormalRenewal(Renewal{State: Renewed, At: time.Date(2026, 12, 1, 8, 30, 0, 500, sh)})
	if !got.At.Equal(time.Date(2026, 12, 1, 0, 30, 0, 0, time.UTC)) || got.At.Location() != time.UTC || got.At.Nanosecond() != 0 {
		t.Errorf("normalised to %v", got.At)
	}
	if !NormalRenewal(Renewal{}).IsZero() || NormalRenewal(Renewal{State: Expired}).IsZero() {
		t.Error("what is nothing and what is a state are the same")
	}
}

// An IP's renewal as kept is not checked again: a clock set back since
// that puts it out of bounds holds up no other edit, and one changed to a
// time out of bounds is refused (T-363).
func TestIPRenewalKeptPastTheBound(t *testing.T) {
	path := ipsHome(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"ips": [{"ip": "203.0.113.7", "renew": {"state": "renewed", "at": "2100-01-01T00:00:00Z"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	ips, rev, err := IPs()
	if err != nil || len(ips) != 1 {
		t.Fatal(ips, rev, err)
	}
	// its name changed, its renewal as it was: kept
	ips[0].Name = "Tokyo"
	if err := SetIPs(ips, rev, now); err != nil {
		t.Fatalf("an edit that left its renewal alone: %v", err)
	}
	ips, rev, err = IPs()
	if err != nil || ips[0].Name != "Tokyo" {
		t.Fatalf("kept %+v %v", ips, err)
	}
	// changed to another time out of bounds: refused
	ips[0].Renew = Renewal{State: Renewed, At: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}
	if err := SetIPs(ips, rev, now); err == nil {
		t.Fatal("a renewal out of bounds was taken")
	}
	if got, _, _ := IPs(); got[0].Name != "Tokyo" {
		t.Fatalf("a refusal wrote over the list: %+v", got)
	}
}

// An IP's renewal is kept in ips.json with the rest of the record, and a
// state or time it refuses is refused before anything is written.
func TestIPRenewalKept(t *testing.T) {
	path := ipsHome(t)
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	at := now.Add(-3 * 24 * time.Hour)
	in := []IP{{IP: "203.0.113.7", Renew: Renewal{State: Renewed, At: at}}}
	if err := SetIPs(in, "", now); err != nil {
		t.Fatal(err)
	}
	ips, rev, err := IPs()
	if err != nil || len(ips) != 1 || ips[0].Renew.State != Renewed || !ips[0].Renew.At.Equal(at) {
		t.Fatalf("kept %+v %v", ips, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"renew"`) || !strings.Contains(string(raw), `"state": "renewed"`) {
		t.Errorf("ips.json: %s", raw)
	}
	// nothing recorded leaves the record out
	if err := SetIPs([]IP{{IP: "203.0.113.7"}}, rev, now); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), `"renew"`) {
		t.Errorf("an IP with none is written with one: %s", raw)
	}
	for _, r := range []Renewal{{State: "paid"}, {State: Renewed, At: time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)}, {State: Renewed, At: now.AddDate(11, 0, 0)}} {
		if err := SetIPs([]IP{{IP: "203.0.113.7", Renew: r}}, "", now); err == nil {
			t.Errorf("%+v was taken", r)
		}
	}
	if ips, _, _ := IPs(); len(ips) != 1 || !ips[0].Renew.IsZero() {
		t.Fatalf("refused, yet kept %+v", ips)
	}
}
