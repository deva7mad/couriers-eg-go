package couriers

import (
	"encoding/json"
	"fmt"
	"strings"
)

// RedactedMask replaces every scrubbed value.
const RedactedMask = "[redacted]"

// Matched against the lower-cased key with separators removed, as a substring.
var secretWords = []string{"authorization", "apikey", "apiaccount", "password", "accountpin", "token", "secret", "digest", "privatekey", "clientinfo", "clientid", "username", "customercode"}

var personalWords = []string{
	"name", "phone", "mobile", "email", "address", "street", "line1", "line2", "line3", "firstline", "secondline",
	"building", "floor", "apartment", "flats", "latitude", "longitude", "geolocation", "contact", "receiver", "consignee", "customer",
}

// Keys kept even though they contain a word above (a carrier's own reference is not personal).
var keptKeys = map[string]bool{
	"businessreference": true, "merchantorderreference": true, "customerreferencenumber": true, "trackingnumber": true,
	"statusname": true, "statusenname": true, "phasename": true, "networkname": true, "lastcentername": true,
	"scannetworkname": true, "itemname": true,
}

const maxLoggedString = 1000

// Scrub returns a copy of decoded JSON-like data (maps, slices, scalars) with credentials (keys,
// passwords, tokens, signatures) and the receiver's personal details (name, phones, email,
// address, location) replaced by "[redacted]", and long strings (a base64 label) cut to a note of
// their size. What's left — references, tracking numbers, statuses, amounts, error messages — is
// what debugging a carrier actually needs. Any other value is first turned into its JSON form.
func Scrub(data any) any {
	switch v := data.(type) {
	case nil:
		return nil
	case string:
		return trimLogged(v)
	case bool, float64, float32, int, int64, int32, json.Number:
		return v
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, value := range v {
			if IsSensitiveKey(key) {
				out[key] = RedactedMask
			} else {
				out[key] = Scrub(value)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, value := range v {
			out[i] = Scrub(value)
		}
		return out
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprintf("%v", v)
		}
		var generic any
		if json.Unmarshal(raw, &generic) != nil {
			return nil
		}
		return Scrub(generic)
	}
}

// IsSensitiveKey reports whether a key names a secret or a personal detail.
func IsSensitiveKey(key string) bool {
	flat := strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
	if keptKeys[flat] {
		return false
	}
	for _, word := range secretWords {
		if strings.Contains(flat, word) {
			return true
		}
	}
	for _, word := range personalWords {
		if strings.Contains(flat, word) {
			return true
		}
	}
	return false
}

func trimLogged(value string) string {
	if len(value) > maxLoggedString {
		return fmt.Sprintf("[%d bytes omitted]", len(value))
	}
	return value
}
