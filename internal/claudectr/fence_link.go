package claudectr

import "encoding/binary"

// A link's kind, read from a route netlink link dump (RTM_GETLINK):
// whether the interface a fence is asked for is a Linux bridge. It is
// netlink's own, not sysfs: /sys/class/net shows the network namespace
// the sysfs mount belongs to, and in RootlessKit's namespace (rootless
// docker's helper runs there, under nsenter -m -n) /sys is the host's,
// where a rootless network's bridge isn't. The names are linux/rtnetlink.h's,
// kept here so that reading an answer runs on every system the tests do.

const (
	rtmGetLink    = 0x12 // RTM_GETLINK
	rtmNewLink    = 0x10 // RTM_NEWLINK
	nlmsgError    = 0x2  // NLMSG_ERROR
	nlmsgDone     = 0x3  // NLMSG_DONE
	nlmFRequest   = 0x1  // NLM_F_REQUEST
	nlmFDump      = 0x300
	iflaIfname    = 0x3  // IFLA_IFNAME
	iflaLinkinfo  = 0x12 // IFLA_LINKINFO
	iflaInfoKind  = 0x1  // IFLA_INFO_KIND
	nlmsgHeader   = 16   // sizeof(struct nlmsghdr)
	ifinfomsgSize = 16   // sizeof(struct ifinfomsg)
)

// linkDumpRequest is RTM_GETLINK with NLM_F_DUMP: every link of this
// network namespace, each with its kind (IFLA_LINKINFO).
func linkDumpRequest() []byte {
	b := make([]byte, nlmsgHeader+ifinfomsgSize)
	binary.NativeEndian.PutUint32(b[0:4], uint32(len(b)))
	binary.NativeEndian.PutUint16(b[4:6], rtmGetLink)
	binary.NativeEndian.PutUint16(b[6:8], nlmFRequest|nlmFDump)
	return b
}

// linkBridge reads one read's worth of answers to linkDumpRequest:
// found is whether link name is among them, bridge is whether its kind
// is "bridge", and done is whether the dump ended (NLMSG_DONE, or an
// error, or a message cut short).
func linkBridge(b []byte, name string) (found, bridge, done bool) {
	for len(b) >= nlmsgHeader {
		l := int(binary.NativeEndian.Uint32(b[0:4]))
		typ := binary.NativeEndian.Uint16(b[4:6])
		if l < nlmsgHeader || l > len(b) {
			return found, bridge, true
		}
		body := b[nlmsgHeader:l]
		switch typ {
		case nlmsgDone:
			return found, bridge, true
		case nlmsgError:
			if len(body) >= 4 && int32(binary.NativeEndian.Uint32(body[0:4])) != 0 {
				return found, bridge, true
			}
		case rtmNewLink:
			if len(body) >= ifinfomsgSize {
				if ifname, kind := linkNameKind(body[ifinfomsgSize:]); ifname == name {
					found, bridge = true, kind == "bridge"
				}
			}
		}
		next := (l + 3) &^ 3
		if next > len(b) {
			break
		}
		b = b[next:]
	}
	return found, bridge, done
}

// linkNameKind reads a link's attributes: its name, and the kind of its
// IFLA_LINKINFO ("" when it has none).
func linkNameKind(attrs []byte) (name, kind string) {
	rtattrs(attrs, func(typ uint16, payload []byte) bool {
		switch typ {
		case iflaIfname:
			name = cstring(payload)
		case iflaLinkinfo:
			rtattrs(payload, func(typ uint16, payload []byte) bool {
				if typ == iflaInfoKind {
					kind = cstring(payload)
				}
				return false
			})
		}
		return false
	})
	return name, kind
}

// rtattrs walks a netlink route attribute list (each length-padded to
// four bytes) to f, which says stop; a list that doesn't read ends it.
func rtattrs(b []byte, f func(typ uint16, payload []byte) bool) {
	for len(b) >= 4 {
		l := int(binary.NativeEndian.Uint16(b[0:2]))
		typ := binary.NativeEndian.Uint16(b[2:4])
		if l < 4 || l > len(b) {
			return
		}
		if f(typ, b[4:l]) {
			return
		}
		next := (l + 3) &^ 3
		if next > len(b) {
			return
		}
		b = b[next:]
	}
}

// cstring is a netlink string attribute's value: up to its NUL.
func cstring(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
