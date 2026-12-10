package ocapi

import (
	"net/url"
	"sync"
	"time"

	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
)

// serviceLookupTTL bounds how long a service registration read is reused.
var serviceLookupTTL = 2 * time.Second

// serviceCredentials resolves the registered background service's endpoint
// and password, cached briefly because both come from files.
type serviceCredentials struct {
	lookup func() (host, password string, ok bool)

	mu       sync.Mutex
	at       time.Time
	host     string
	password string
	ok       bool
}

// WithRegisteredService sends OpenCode's registered background service its
// own password and every other server a's password. The service can register
// after ocman chose its password, and keeps its own; its endpoint is re-read
// so a restarted service on another port is followed. Only use it for
// credentials ocman chose: an explicitly configured password must fail closed.
func (a Auth) WithRegisteredService() Auth {
	return a.withServiceLookup(registeredService)
}

func (a Auth) withServiceLookup(lookup func() (string, string, bool)) Auth {
	a.service = &serviceCredentials{lookup: lookup}
	return a
}

func registeredService() (string, string, bool) {
	svc, err := ocv2.RunningService()
	if err != nil {
		return "", "", false
	}
	password, err := ocv2.ServicePassword()
	if err != nil || password == "" {
		return "", "", false
	}
	u, err := url.Parse(svc.URL)
	if err != nil {
		return "", "", false
	}
	return u.Host, password, true
}

// passwordFor returns the service password when host is the service's.
func (s *serviceCredentials) passwordFor(host string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now := time.Now(); s.at.IsZero() || now.Sub(s.at) >= serviceLookupTTL {
		s.host, s.password, s.ok = s.lookup()
		s.at = now
	}
	return s.password, s.ok && host == s.host
}
