package msfp

import (
	"cmp"
	"net/url"

	"github.com/oshsp/msfp-go/wire"
)

// maxName caps a name, in code points (MSFP core section 9.1).
const maxName = 80

// cleanLibrary cleans a library's name (OMLP listing 2.2, base 2.1), a
// peer's or this server's own, cut to 80 code points; "?" when nothing
// is left of it.
func cleanLibrary(name string) string { return cmp.Or(wire.CleanName(name, maxName), "?") }

// cleanName cleans a peer's name, or a code's note, as MSFP core section
// 9.1 says, in its order: each run of white space one space, other
// control and format characters removed, both ends trimmed, cut to 80
// code points and trimmed again. An empty name becomes the host of
// address, with its port ("" when address is "").
func cleanName(name, address string) string {
	name = wire.CleanText(name, maxName)
	if name == "" && address != "" {
		if u, err := url.Parse(address); err == nil {
			name = u.Host
		}
	}
	return name
}
