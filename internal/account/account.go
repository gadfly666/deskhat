// Package account names accounts and the hosts they live on.
//
// An account is one login on one service host, named
// <service>:<host>:<username>. A host is the lowercase hostname, plus :port
// only when it isn't the scheme's default, with no scheme.
package account

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Name identifies one account.
type Name struct {
	Service  string // e.g. "gitlab"
	Host     string // e.g. "gitlab.com" or "127.0.0.1:8080"
	Username string
}

func (n Name) String() string {
	return n.Service + ":" + n.Host + ":" + n.Username
}

// ParseName parses <service>:<host>:<username>. The host may hold a :port,
// so the service ends at the first colon and the username starts after the
// last one.
func ParseName(s string) (Name, error) {
	first, last := strings.Index(s, ":"), strings.LastIndex(s, ":")
	if first <= 0 || last <= first+1 || last == len(s)-1 {
		return Name{}, fmt.Errorf("account %q is not <service>:<host>:<username>", s)
	}
	return Name{Service: s[:first], Host: s[first+1 : last], Username: s[last+1:]}, nil
}

// Base is the base URL of a service host: a scheme and a host, no path.
type Base struct {
	Scheme string // "https", or "http" for loopback hosts only
	Host   string // normalised host, as in Name.Host
}

// URL is the full base URL, e.g. https://gitlab.com or http://127.0.0.1:8080.
func (b Base) URL() string {
	return b.Scheme + "://" + b.Host
}

// SSHHost is the host as SSH-style URLs name it: the hostname without the
// HTTPS port, since the SSH port is a different one. IPv6 addresses keep
// their brackets.
func (b Base) SSHHost() string {
	h := b.Host
	if strings.HasPrefix(h, "[") {
		end := strings.Index(h, "]")
		return h[:end+1]
	}
	if i := strings.LastIndex(h, ":"); i >= 0 {
		return h[:i]
	}
	return h
}

// ParseBase reads a -H value: a host (gitlab.example.com, host:8443) or a
// full base URL with scheme and port. Plain http:// is accepted only for
// loopback hosts.
func ParseBase(s string) (Base, error) {
	in := strings.TrimSpace(s)
	if in == "" {
		return Base{}, fmt.Errorf("empty host")
	}
	if !strings.Contains(in, "://") {
		in = "https://" + in
	}
	u, err := url.Parse(in)
	if err != nil || u.Host == "" {
		return Base{}, fmt.Errorf("%q is not a host or a base URL", s)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return Base{}, fmt.Errorf("%q: give only a scheme, host and port, with no path", s)
	}

	scheme := strings.ToLower(u.Scheme)
	hostname := strings.ToLower(u.Hostname())
	port := u.Port()
	switch scheme {
	case "https":
		if port == "443" {
			port = ""
		}
	case "http":
		if !isLoopback(hostname) {
			return Base{}, fmt.Errorf("%q: use https://; plain http:// is allowed only for 127.0.0.1, ::1 and localhost", s)
		}
		if port == "80" {
			port = ""
		}
	default:
		return Base{}, fmt.Errorf("%q: the scheme must be https://", s)
	}

	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	return Base{Scheme: scheme, Host: host}, nil
}

func isLoopback(hostname string) bool {
	return hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1"
}
