package forgehttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"

	"github.com/ocman/ocman/internal/forge"
)

// FailureFields describes a forge or git remote failure in log fields that are
// safe to write: its class, the upstream status and a known fixed error. An
// unclassified error adds only its Go type.
func FailureFields(err error) map[string]any {
	fields := map[string]any{}
	if err == nil {
		return fields
	}
	fields["cause"] = FailureCause(err)
	if fields["cause"] == "other" {
		inner := err
		for next := errors.Unwrap(inner); next != nil; next = errors.Unwrap(inner) {
			inner = next
		}
		fields["cause_type"] = fmt.Sprintf("%T", inner)
	}
	var response *ResponseError
	if errors.As(err, &response) {
		fields["upstream_status"] = response.Status
	}
	for _, known := range []error{forge.ErrRateLimited, forge.ErrUnauthenticated} {
		if errors.Is(err, known) {
			fields["error"] = known
		}
	}
	return fields
}

// FailureCause classifies a forge or git remote failure for logs.
// Only fixed labels leave this classifier. Error strings, URL fields, DNS
// names, certificate contents and upstream bodies are never safe diagnostics.
func FailureCause(err error) string {
	var response *ResponseError
	var network net.Error
	var dns *net.DNSError
	var record tls.RecordHeaderError
	var verification *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	switch {
	case errors.As(err, &response):
		return "http_status"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.As(err, &network) && network.Timeout():
		return "timeout"
	case errors.As(err, &dns):
		return "dns"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection_reset"
	case errors.As(err, &record), errors.As(err, &verification), errors.As(err, &unknownAuthority), errors.As(err, &hostname), errors.As(err, &invalid):
		return "tls"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	default:
		return "other"
	}
}
