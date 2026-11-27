package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A settings.json an older flyingfish magpie wrote (T-110) named its
// proxies with no id and the login in the address, and copied a picked
// one's address into Proxy. Read now, each is a saved proxy with an id of
// its own and its login apart, Proxy names it, and the next save of any
// other setting goes through (it failed on every save before).
func TestOldNamedProxiesRead(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := `{
  "theme": "light",
  "proxy": "http://me:s3cret@127.0.0.1:7890",
  "proxyCustom": "http://me:s3cret@127.0.0.1:7890",
  "proxies": [
    {"name": "Home", "url": "http://me:s3cret@127.0.0.1:7890"},
    {"name": "Office", "url": "socks5://10.0.0.2:1080"},
    {"name": "", "url": "direct"},
    {"name": "office", "url": "http://10.0.0.3:1"},
    {"name": "Bare", "url": "u:p@10.0.0.4:3128"}
  ]
}`
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Load()
	if len(s.Proxies) != 3 {
		t.Fatalf("read %+v", s.Proxies)
	}
	home, office, bare := s.Proxies[0], s.Proxies[1], s.Proxies[2]
	if home.ID == "" || home.Name != "Home" || home.URL != "http://127.0.0.1:7890" || home.User != "me" || home.Pass != "s3cret" {
		t.Fatalf("Home read as %+v", home)
	}
	if office.ID == "" || office.ID == home.ID || office.URL != "socks5://10.0.0.2:1080" || office.User != "" {
		t.Fatalf("Office read as %+v", office)
	}
	if bare.URL != "10.0.0.4:3128" || bare.User != "u" || bare.Pass != "p" {
		t.Fatalf("Bare read as %+v", bare)
	}
	if s.Proxy != ProxyRef(home.ID) {
		t.Fatalf("Proxy %q, want a reference to Home", s.Proxy)
	}
	if again := Load(); again.Proxies[0].ID != home.ID || again.Proxies[1].ID != office.ID {
		t.Fatalf("a second read gave other ids: %+v", again.Proxies)
	}
	if got, ok := ResolveProxy(s.Proxy); !ok || got != "http://me:s3cret@127.0.0.1:7890" {
		t.Fatalf("Proxy resolves to %q, %v", got, ok)
	}
	s.Theme = "dark"
	if err := Save(s); err != nil {
		t.Fatalf("a save after an old file was read: %v", err)
	}
	b, err := os.ReadFile(Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"url": "http://me:s3cret@`) {
		t.Fatalf("the login is still in a saved proxy's address:\n%s", b)
	}
	after := Load()
	if after.Theme != "dark" || len(after.Proxies) != 3 || after.Proxies[0].ID != home.ID || after.Proxy != ProxyRef(home.ID) {
		t.Fatalf("after the save: %+v", after)
	}
}

// A file whose proxies all have ids is read as it is.
func TestNamedProxiesWithIDsUntouched(t *testing.T) {
	in := Settings{Proxy: "http://127.0.0.1:7890", Proxies: []NamedProxy{{ID: "pxone", Name: "A", URL: "http://127.0.0.1:7890"}}}
	out := in.namedOldProxies()
	if out.Proxy != in.Proxy || len(out.Proxies) != 1 || out.Proxies[0] != in.Proxies[0] {
		t.Fatalf("changed: %+v", out)
	}
}
