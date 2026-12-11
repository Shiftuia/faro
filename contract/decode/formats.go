package decode

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func isDigit(c byte) bool      { return c >= '0' && c <= '9' }
func isLowerHex(c byte) bool   { return isDigit(c) || (c >= 'a' && c <= 'f') }
func isASCIIHex(c byte) bool   { return isLowerHex(c) || (c >= 'A' && c <= 'F') }
func isASCIIAlpha(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

func isAllDigits(s string) bool {
	for i := range len(s) {
		if !isDigit(s[i]) {
			return false
		}
	}
	return true
}

// isUUID checks canonical lowercase 8-4-4-4-12 UUID format without regex.
func isUUID(s string) bool {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	for i := range len(s) {
		if i != 8 && i != 13 && i != 18 && i != 23 && !isLowerHex(s[i]) {
			return false
		}
	}
	return true
}

// isUUIDv7 checks canonical lowercase UUIDv7 (byte 14 == '7', byte 19 in 8/9/a/b) without regex.
func isUUIDv7(s string) bool {
	return isUUID(s) && s[14] == '7' && strings.IndexByte("89ab", s[19]) >= 0
}

// isDateTime checks RFC 3339 UTC timestamps with uppercase 'T', up to 9 fractional digits,
// and trailing uppercase 'Z' without regex.
func isDateTime(s string) bool {
	if len(s) < 20 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[len(s)-1] != 'Z' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
		if !isDigit(s[i]) {
			return false
		}
	}
	if s[0] == '0' && s[1] == '0' && s[2] == '0' && s[3] == '0' {
		return false
	}
	fracEnd := len(s) - 1
	if fracEnd > 19 {
		fracLen := fracEnd - 20
		if s[19] != '.' || fracLen < 1 || fracLen > 9 {
			return false
		}
		for i := 20; i < fracEnd; i++ {
			if !isDigit(s[i]) {
				return false
			}
		}
	}
	_, err := time.Parse(time.RFC3339, s[:19]+"Z")
	return err == nil
}

// isHostname checks a lowercase RFC 1123 DNS hostname (1..253 bytes) without regex.
func isHostname(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			c := label[i]
			if (c < 'a' || c > 'z') && !isDigit(c) && c != '-' {
				return false
			}
		}
	}
	return true
}

func isIPLiteral(inner string) bool {
	if len(inner) == 0 || strings.ContainsAny(inner, "[]") {
		return false
	}
	if inner[0] == 'v' || inner[0] == 'V' {
		dot := strings.IndexByte(inner, '.')
		if dot < 2 || dot == len(inner)-1 {
			return false
		}
		for i := 1; i < dot; i++ {
			if !isASCIIHex(inner[i]) {
				return false
			}
		}
		for i := dot + 1; i < len(inner); i++ {
			c := inner[i]
			if !isASCIIAlpha(c) && !isDigit(c) && strings.IndexByte("-._~!$&'()*+,;=:", c) < 0 {
				return false
			}
		}
		return true
	}
	if strings.IndexByte(inner, '%') >= 0 {
		return false
	}
	addr, err := netip.ParseAddr(inner)
	return err == nil && addr.Is6() && addr.Zone() == ""
}

// isURI checks RFC 3986 URI syntax structurally (scheme, //authority with digits-only port
// and bracketed IP-literal, path, query, fragment, %XX escapes) without regex.
func isURI(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isASCIIAlpha(c) && !isDigit(c) && strings.IndexByte("-._~:/?#[]@!$&'()*+,;=%", c) < 0 {
			return false
		}
		if c == '%' {
			if i+2 >= len(s) || !isASCIIHex(s[i+1]) || !isASCIIHex(s[i+2]) {
				return false
			}
			i += 2
		}
	}
	colon := strings.IndexByte(s, ':')
	if colon <= 0 || !isASCIIAlpha(s[0]) {
		return false
	}
	for i := 1; i < colon; i++ {
		if c := s[i]; !isASCIIAlpha(c) && !isDigit(c) && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	rest := s[colon+1:]
	if before, frag, hasFrag := strings.Cut(rest, "#"); hasFrag {
		if strings.ContainsAny(frag, "#[]") {
			return false
		}
		rest = before
	}
	hier, query, hasQuery := strings.Cut(rest, "?")
	if hasQuery && strings.ContainsAny(query, "[]") {
		return false
	}
	if strings.HasPrefix(hier, "//") {
		after := hier[2:]
		authority, path := after, ""
		if slash := strings.IndexByte(after, '/'); slash >= 0 {
			authority, path = after[:slash], after[slash:]
		}
		if authority == "" && path == "" {
			return false
		}
		if strings.ContainsAny(path, "[]") {
			return false
		}
		hostport := authority
		if userinfo, hp, hasAt := strings.Cut(authority, "@"); hasAt {
			if strings.ContainsAny(userinfo, "[]") {
				return false
			}
			hostport = hp
		}
		if strings.IndexByte(hostport, '@') >= 0 {
			return false
		}
		if strings.HasPrefix(hostport, "[") {
			closeIdx := strings.IndexByte(hostport, ']')
			if closeIdx <= 1 || !isIPLiteral(hostport[1:closeIdx]) {
				return false
			}
			if afterClose := hostport[closeIdx+1:]; afterClose != "" {
				if afterClose[0] != ':' || !isAllDigits(afterClose[1:]) {
					return false
				}
			}
		} else {
			if strings.ContainsAny(hostport, "[]") {
				return false
			}
			if _, port, hasColon := strings.Cut(hostport, ":"); hasColon {
				if !isAllDigits(port) {
					return false
				}
			}
		}
		return true
	}
	return len(hier) > 0 && !strings.ContainsAny(hier, "[]")
}

func isValidPort(port string) bool {
	if len(port) == 0 || len(port) > 5 || !isAllDigits(port) {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func isValidHostPort(hp string) bool {
	if strings.HasPrefix(hp, "[") {
		closeIdx := strings.IndexByte(hp, ']')
		if closeIdx <= 1 || !isIPLiteral(hp[1:closeIdx]) {
			return false
		}
		rest := hp[closeIdx+1:]
		return len(rest) > 1 && rest[0] == ':' && isValidPort(rest[1:])
	}
	host, port, ok := strings.Cut(hp, ":")
	if !ok || host == "" || strings.Contains(port, ":") || !isValidPort(port) {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Is4() {
		return true
	}
	return isHostname(host)
}

// isFaroEndpoint checks faro's config.hostres.endpoint forms: `unix:///abs/path`
// or `http://host:port`, without regex (common.v1#/$defs/endpoint).
func isFaroEndpoint(s string) bool {
	if !isURI(s) || strings.ContainsAny(s, "?#") {
		return false
	}
	if after, ok := strings.CutPrefix(s, "unix:///"); ok {
		return len(after) > 0
	}
	if after, ok := strings.CutPrefix(s, "http://"); ok {
		if len(after) == 0 || strings.ContainsAny(after, "/@") {
			return false
		}
		return isValidHostPort(after)
	}
	return false
}

// isQuotaName checks a usage pool or window name: 1 to 64 lowercase ASCII letters, digits and `_`, so it can
// hold no free text, email address or credential (common.v1#/$defs/quota_name).
func isQuotaName(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := range len(s) {
		if c := s[i]; (c < 'a' || c > 'z') && !isDigit(c) && c != '_' {
			return false
		}
	}
	return true
}

func registerProjectFormats(c *jsonschema.Compiler) {
	for name, check := range map[string]func(string) bool{
		"actor-name":    contract.ValidActorName,
		"uuid":          isUUID,
		"uuidv7":        isUUIDv7,
		"date-time":     isDateTime,
		"hostname":      isHostname,
		"uri":           isURI,
		"faro-endpoint": isFaroEndpoint,
		"quota-name":    isQuotaName,
	} {
		fn := check
		errInvalid := errors.New("invalid " + name)
		c.RegisterFormat(&jsonschema.Format{
			Name: name,
			Validate: func(v any) error {
				if s, ok := v.(string); ok && !fn(s) {
					return errInvalid
				}
				return nil
			},
		})
	}
}
