// Package is provides pure syntax predicates for common string formats:
// network addresses, identifiers, encodings and coordinates. Each function
// reports whether s has the format; none performs I/O or network lookups, so
// Email does not check deliverability and Hostname does not resolve. The
// validator package's format rules delegate to them, and they are usable on
// their own. All functions are safe for concurrent use.
package is

import (
	"encoding/json"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// time.LoadLocation reads the zone database on every call, so results are
// memoised. Names come from input, so the cache is bounded.
const maxTimeZoneCache = 4096

var (
	timeZoneCache    sync.Map // name -> bool
	timeZoneCacheLen atomic.Int64
)

var (
	reUUID     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	reBase64   = regexp.MustCompile(`^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{4})$`)
	reHostname = regexp.MustCompile(`^(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)
	reE164     = regexp.MustCompile(`^\+[1-9]\d{1,14}$`)
	// reSemver is the official semver.org suggested pattern.
	reSemver   = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?(?:\+([0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*))?$`)
	reULID     = regexp.MustCompile(`(?i)^[0-9A-HJKMNP-TV-Z]{26}$`)
	reJWT      = regexp.MustCompile(`^[A-Za-z0-9-_]+\.[A-Za-z0-9-_]+\.[A-Za-z0-9-_]*$`)
	reHexColor = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	// reFQDN uses the same strict RFC 1123 label rule as reHostname (labels never
	// start or end with '-') plus a mandatory letter-led TLD.
	reFQDN  = regexp.MustCompile(`^(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	reLat   = regexp.MustCompile(`^[-+]?([1-8]?\d(\.\d+)?|90(\.0+)?)$`)
	reLong  = regexp.MustCompile(`^[-+]?(180(\.0+)?|((1[0-7]\d)|([1-9]?\d))(\.\d+)?)$`)
	reEmail = regexp.MustCompile("^(?:(?:(?:(?:[a-zA-Z]|\\d|[!#\\$%&'\\*\\+\\-\\/=\\?\\^_`{\\|}~]|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])+(?:\\.([a-zA-Z]|\\d|[!#\\$%&'\\*\\+\\-\\/=\\?\\^_`{\\|}~]|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])+)*)|(?:(?:\\x22)(?:(?:(?:(?:\\x20|\\x09)*(?:\\x0d\\x0a))?(?:\\x20|\\x09)+)?(?:(?:[\\x01-\\x08\\x0b\\x0c\\x0e-\\x1f\\x7f]|\\x21|[\\x23-\\x5b]|[\\x5d-\\x7e]|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])|(?:(?:[\\x01-\\x09\\x0b\\x0c\\x0d-\\x7f]|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}]))))*(?:(?:(?:\\x20|\\x09)*(?:\\x0d\\x0a))?(\\x20|\\x09)+)?(?:\\x22))))@(?:(?:(?:[a-zA-Z]|\\d|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])|(?:(?:[a-zA-Z]|\\d|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])(?:[a-zA-Z]|\\d|-|\\.|~|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])*(?:[a-zA-Z]|\\d|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])))\\.)+(?:(?:[a-zA-Z]|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])|(?:(?:[a-zA-Z]|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])(?:[a-zA-Z]|\\d|-|\\.|~|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])*(?:[a-zA-Z]|[\\x{00A0}-\\x{D7FF}\\x{F900}-\\x{FDCF}\\x{FDF0}-\\x{FFEF}])))\\.?$")
)

// Email reports an RFC 5322 style address with a dotted domain: the local
// part is at most 64 bytes, the domain at most 255, the whole address at
// most 254. Quoted local parts and non-ASCII letters are accepted. It is a
// syntax check only; no DNS or deliverability lookup is done.
func Email(s string) bool {
	if s == "" || len(s) > 254 {
		return false
	}
	if !reEmail.MatchString(s) {
		return false
	}
	at := strings.LastIndexByte(s, '@')
	return at <= 64 && len(s)-at-1 <= 255
}

// URL reports an absolute URL with both a scheme and a host, as parsed by
// url.ParseRequestURI ("https://example.com/x"); relative references and
// host-less URIs such as "mailto:a@b" fail. Use URI for the latter.
func URL(s string) bool {
	if s == "" {
		return false
	}
	u, err := url.ParseRequestURI(s)
	if err != nil {
		return false
	}
	return u.Scheme != "" && u.Host != ""
}

// URI reports an absolute URI: a scheme is required but, unlike URL, a host
// is not, so "mailto:a@b" and "urn:isbn:123" pass.
func URI(s string) bool {
	if s == "" {
		return false
	}
	u, err := url.ParseRequestURI(s)
	if err != nil {
		return false
	}
	return u.Scheme != ""
}

// UUID reports the 8-4-4-4-12 hexadecimal form in either case, of any
// version; braces, URN prefixes and the bare 32-digit form fail.
func UUID(s string) bool {
	return reUUID.MatchString(s)
}

// IP reports an IPv4 or IPv6 address literal as accepted by net.ParseIP;
// zone suffixes ("fe80::1%eth0") and CIDR prefixes fail.
func IP(s string) bool {
	return net.ParseIP(s) != nil
}

// IPv4 reports a dotted-quad IPv4 address; IPv4-mapped IPv6 forms such as
// "::ffff:1.2.3.4" fail.
func IPv4(s string) bool {
	return !strings.Contains(s, ":") && net.ParseIP(s) != nil
}

// IPv6 reports an IPv6 address literal, including IPv4-mapped forms such as
// "::ffff:1.2.3.4".
func IPv6(s string) bool {
	return strings.Contains(s, ":") && net.ParseIP(s) != nil
}

// JSON reports well-formed JSON of any kind (object, array or scalar);
// empty input fails.
func JSON(s string) bool {
	if s == "" {
		return false
	}
	return json.Valid([]byte(s))
}

// Base64 reports standard (RFC 4648 section 4) base64 with padding and no
// line breaks; empty input and the URL-safe alphabet fail.
func Base64(s string) bool {
	if s == "" {
		return false
	}
	return reBase64.MatchString(s)
}

// MAC reports a hardware address in any format net.ParseMAC accepts
// (colon, hyphen or dot separated; 48-bit, 64-bit or 20-byte InfiniBand).
func MAC(s string) bool {
	if s == "" {
		return false
	}
	_, err := net.ParseMAC(s)
	return err == nil
}

// Hostname reports an RFC 1123 host name of at most 253 bytes: dot-separated
// labels of letters, digits and hyphens, each 1 to 63 bytes and neither
// starting nor ending with a hyphen. A single label ("localhost") and a
// trailing root dot are accepted; FQDN additionally requires a top-level
// domain.
func Hostname(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	// Trailing dot (root label) is valid in DNS names.
	host := strings.TrimSuffix(s, ".")
	if host == "" {
		return false
	}
	return reHostname.MatchString(host)
}

// E164 reports an international phone number in E.164 form: a "+" followed
// by 2 to 15 digits with no leading zero (+14155552671). No separators are
// allowed.
func E164(s string) bool {
	return reE164.MatchString(s)
}

// Semver reports a semantic version per semver.org, including pre-release
// and build metadata; a leading "v" fails.
func Semver(s string) bool {
	return reSemver.MatchString(s)
}

// ULID reports a 26-character Crockford base32 ULID in either case; the
// timestamp overflow bound of the first character is not checked.
func ULID(s string) bool {
	return reULID.MatchString(s)
}

// JWT reports the shape of a compact JWS: three dot-separated base64url
// segments, the last possibly empty (unsecured token). The signature is not
// verified and the payload is not decoded.
func JWT(s string) bool {
	return reJWT.MatchString(s)
}

// HexColor reports a "#"-prefixed CSS hex color with 3, 4, 6 or 8 hex
// digits, in either case.
func HexColor(s string) bool {
	return reHexColor.MatchString(s)
}

// FQDN reports a fully qualified domain name: Hostname's label rules plus at
// least one dot and a top-level domain that starts with a letter, so
// "localhost" and numeric TLDs fail.
func FQDN(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	// Trailing dot (root label) is valid, as in Hostname.
	host := strings.TrimSuffix(s, ".")
	if host == "" {
		return false
	}
	return reFQDN.MatchString(host)
}

// Latitude reports a decimal latitude in [-90, 90] with an optional sign and
// fraction; exponents and whitespace fail.
func Latitude(s string) bool {
	return reLat.MatchString(s)
}

// Longitude reports a decimal longitude in [-180, 180] with an optional sign
// and fraction; exponents and whitespace fail.
func Longitude(s string) bool {
	return reLong.MatchString(s)
}

// TimeZone reports an IANA time zone name known to time.LoadLocation ("UTC",
// "Asia/Shanghai"), so the result depends on the host's zone database or the
// embedded tzdata. "Local" and the empty name are rejected as
// environment-dependent. Results are cached per name.
func TimeZone(s string) bool {
	if s == "" || strings.EqualFold(s, "local") {
		return false
	}
	if v, ok := timeZoneCache.Load(s); ok {
		return v.(bool)
	}
	_, err := time.LoadLocation(s)
	valid := err == nil
	if timeZoneCacheLen.Load() >= maxTimeZoneCache {
		timeZoneCache.Clear()
		timeZoneCacheLen.Store(0)
	}
	timeZoneCache.Store(s, valid)
	timeZoneCacheLen.Add(1)
	return valid
}

// Luhn reports a non-empty all-digit string whose Luhn checksum is valid;
// any non-digit, including separators, fails.
func Luhn(s string) bool {
	if s == "" {
		return false
	}
	var sum int
	var double bool
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c < '0' || c > '9' {
			return false
		}
		d := int(c - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

// CreditCard reports a 12 to 19 digit card number passing Luhn; spaces and
// dashes between digit groups are ignored. Issuer prefixes are not checked.
func CreditCard(s string) bool {
	if s == "" {
		return false
	}
	digits := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			digits = append(digits, c)
		case c == ' ' || c == '-':
			// group separator
		default:
			return false
		}
	}
	if len(digits) < 12 || len(digits) > 19 {
		return false
	}
	return Luhn(string(digits))
}

// CIDR reports IPv4 or IPv6 CIDR notation as accepted by net.ParseCIDR
// ("10.0.0.0/8", "2001:db8::/32"); host bits may be set.
func CIDR(s string) bool {
	_, _, err := net.ParseCIDR(s)
	return err == nil
}

// CIDRv4 reports IPv4 CIDR notation only.
func CIDRv4(s string) bool {
	return !strings.Contains(s, ":") && CIDR(s)
}

// CIDRv6 reports IPv6 CIDR notation only.
func CIDRv6(s string) bool {
	return strings.Contains(s, ":") && CIDR(s)
}
