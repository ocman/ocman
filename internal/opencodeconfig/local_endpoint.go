package opencodeconfig

import (
	"net"
	"net/url"
)

// Only known loopback aliases for this web listener qualify for migration.
func sameLocalEndpoint(entry, listener string) bool {
	a, err := url.Parse(entry)
	if err != nil || a.Scheme != "http" || a.User != nil || a.RequestURI() != "/mcp" || a.Fragment != "" {
		return false
	}
	b, err := url.Parse(listener)
	if err != nil || b.Port() == "" || a.Port() != b.Port() {
		return false
	}
	host := a.Hostname()
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}
