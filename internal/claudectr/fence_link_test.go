package claudectr

import (
	"encoding/binary"
	"testing"
)

// nlmsg is one route netlink message: the header, an ifinfomsg, then the
// attributes given, padded to four bytes.
func nlmsg(typ uint16, attrs ...[]byte) []byte {
	body := make([]byte, ifinfomsgSize)
	for _, a := range attrs {
		body = append(body, a...)
	}
	b := make([]byte, nlmsgHeader, nlmsgHeader+len(body))
	binary.NativeEndian.PutUint32(b[0:4], uint32(nlmsgHeader+len(body)))
	binary.NativeEndian.PutUint16(b[4:6], typ)
	return append(b, body...)
}

// nlattr is one route attribute, its payload padded to four bytes.
func nlattr(typ uint16, payload []byte) []byte {
	b := make([]byte, 4, 4+len(payload)+4)
	binary.NativeEndian.PutUint16(b[0:2], uint16(4+len(payload)))
	binary.NativeEndian.PutUint16(b[2:4], typ)
	b = append(b, payload...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// linkMsg is RTM_NEWLINK's answer for link name of kind ("" when it has
// no IFLA_LINKINFO, as lo and eth0 report none).
func linkMsg(name, kind string) []byte {
	attrs := [][]byte{nlattr(iflaIfname, append([]byte(name), 0))}
	if kind != "" {
		attrs = append(attrs, nlattr(iflaLinkinfo, nlattr(iflaInfoKind, append([]byte(kind), 0))))
	}
	return nlmsg(rtmNewLink, attrs...)
}

func TestCtrLinkBridgeReadsNetlink(t *testing.T) {
	br := "br-f476e55ddb24"
	errMsg := make([]byte, nlmsgHeader+4) // NLMSG_ERROR: an int error, no ifinfomsg
	binary.NativeEndian.PutUint32(errMsg[0:4], uint32(len(errMsg)))
	binary.NativeEndian.PutUint16(errMsg[4:6], nlmsgError)
	binary.NativeEndian.PutUint32(errMsg[nlmsgHeader:], 0xfffffffe) // -2
	cases := []struct {
		what   string
		reply  []byte
		found  bool
		bridge bool
		done   bool
	}{
		{"a bridge", linkMsg(br, "bridge"), true, true, false},
		{"another kind", linkMsg(br, "veth"), true, false, false},
		{"no kind at all", linkMsg(br, ""), true, false, false},
		{"another link first", append(linkMsg("eth0", ""), linkMsg(br, "bridge")...), true, true, false},
		{"not among the links", linkMsg("eth0", ""), false, false, false},
		{"the dump ended", nlmsg(nlmsgDone), false, false, true},
		{"an error", errMsg, false, false, true},
		{"empty", nil, false, false, false},
	}
	for _, c := range cases {
		found, bridge, done := linkBridge(c.reply, br)
		if found != c.found || bridge != c.bridge || done != c.done {
			t.Errorf("%s: found=%v bridge=%v done=%v, want %v %v %v", c.what, found, bridge, done, c.found, c.bridge, c.done)
		}
	}
	// a message whose length is longer than what came is no answer
	short := linkMsg(br, "bridge")
	binary.NativeEndian.PutUint32(short[0:4], uint32(len(short)+64))
	if found, _, done := linkBridge(short, br); found || !done {
		t.Errorf("a message cut short: found=%v done=%v", found, done)
	}
	// an attribute whose length runs past the message ends the walk
	b := append(nlmsg(rtmNewLink)[:nlmsgHeader+ifinfomsgSize], 0xff, 0xff, 0x03, 0x00)
	binary.NativeEndian.PutUint32(b[0:4], uint32(len(b)))
	binary.NativeEndian.PutUint16(b[4:6], rtmNewLink)
	found, bridge, done := linkBridge(b, br)
	if found || bridge || done {
		t.Errorf("a bad attribute read as %v %v %v", found, bridge, done)
	}
	// the request asks for the dump of every link
	req := linkDumpRequest()
	if len(req) != nlmsgHeader+ifinfomsgSize ||
		binary.NativeEndian.Uint32(req[0:4]) != uint32(len(req)) ||
		binary.NativeEndian.Uint16(req[4:6]) != rtmGetLink ||
		binary.NativeEndian.Uint16(req[6:8]) != nlmFRequest|nlmFDump {
		t.Fatalf("request % x", req)
	}
}
