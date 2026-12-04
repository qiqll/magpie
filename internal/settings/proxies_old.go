package settings

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// namedOldProxies reads proxies an older flyingfish magpie named (T-110)
// as saved proxies: that magpie kept each as a name and an address with
// its login in it, and no id, which checkProxies refuses, so every save
// after an update failed. Each is given an id made from its name, so the
// same file reads the same on every read until a save writes it, its login
// is moved out of the address into User and Pass, and Proxy, which that
// magpie set by copying the address, names it when it holds that address.
// ProxyCustom keeps the address, as Custom's last one. One that can't be
// used even so (no name, no address, a name taken twice) is dropped:
// nothing names it, as a pick copied its address. A file already read so,
// or written by upstream's magpie, is left as it is.
func (s Settings) namedOldProxies() Settings {
	if !slices.ContainsFunc(s.Proxies, func(p NamedProxy) bool { return p.ID == "" }) {
		return s
	}
	ps := make([]NamedProxy, 0, len(s.Proxies))
	names := map[string]bool{}
	ids := map[string]bool{}
	for _, p := range s.Proxies {
		if p.ID != "" {
			names[strings.ToLower(strings.TrimSpace(p.Name))] = true
			ids[p.ID] = true
		}
	}
	moved := map[string]string{} // the address as that magpie copied it → the reference
	for _, p := range s.Proxies {
		if p.ID != "" {
			ps = append(ps, p)
			continue
		}
		was := strings.TrimSpace(p.URL)
		p.Name = strings.TrimSpace(p.Name)
		k := strings.ToLower(p.Name)
		if p.Name == "" || names[k] || was == "" || was == "direct" || IsProxyRef(was) {
			continue
		}
		if u, err := url.Parse(withScheme(was)); err == nil && u.User != nil {
			if p.User == "" && p.Pass == "" {
				p.User = u.User.Username()
				p.Pass, _ = u.User.Password()
			}
			u.User = nil
			p.URL = u.String()
			if !strings.Contains(was, "://") {
				p.URL = strings.TrimPrefix(p.URL, "http://")
			}
		} else {
			p.URL = was
		}
		if checkProxies([]NamedProxy{{ID: "px", Name: p.Name, URL: p.URL}}) != nil {
			continue
		}
		p.ID = oldProxyID(p.Name, ids)
		ids[p.ID], names[k] = true, true
		moved[was] = ProxyRef(p.ID)
		ps = append(ps, p)
	}
	if len(ps) == 0 {
		ps = nil
	}
	s.Proxies = ps
	if ref, ok := moved[strings.TrimSpace(s.Proxy)]; ok {
		s.Proxy = ref
	}
	return s
}

// oldProxyID is the id a proxy named name by an older magpie is given:
// the same for the same name, so a read before the save writes it names
// the proxy as the save does; one taken is followed by a digit.
func oldProxyID(name string, taken map[string]bool) string {
	sum := sha256.Sum256([]byte("t110\x00" + strings.ToLower(name)))
	id := "px" + hex.EncodeToString(sum[:5])
	for i := 2; taken[id]; i++ {
		id = "px" + hex.EncodeToString(sum[:5]) + "-" + strconv.Itoa(i)
	}
	return id
}
