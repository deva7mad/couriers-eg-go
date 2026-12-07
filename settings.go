package couriers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Environment is where a carrier's calls really go.
type Environment string

// The two environments every carrier has a set of keys for.
const (
	Sandbox    Environment = "sandbox"
	Production Environment = "production"
)

// Settings are everything an adapter reads for one carrier: the carrier's shared keys, the keys of
// the environment in use, "sender" (where the courier collects) and "rate_card" (absent when the
// carrier isn't priced from a contract). Keys are the PHP package's ("api_key", "base_url"…).
type Settings map[string]any

// String is a setting as text ("" when missing); numbers and booleans are formatted.
func (s Settings) String(key string) string {
	switch v := s[key].(type) {
	case nil:
		return ""
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	case int, int64, float64, json.Number, bool:
		if b, ok := v.(bool); ok {
			return strconv.FormatBool(b)
		}
		return str(v)
	default:
		return fmt.Sprint(v)
	}
}

// Decode reads a structured setting ("endpoints", "webhook", "rate_card"…) into out through its
// JSON form, so a map from a database and a typed Go value both work. False when it is missing
// or doesn't fit.
func (s Settings) Decode(key string, out any) bool {
	v, ok := s[key]
	if !ok || v == nil {
		return false
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return json.Unmarshal(raw, out) == nil
}

// generic is the setting as decoded JSON (maps, slices, json.Number), for template lookups.
func (s Settings) generic(key string) any {
	v, ok := s[key]
	if !ok || v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	decoded, _ := decodeJSON(raw)
	return decoded
}

// SettingsSource is where carriers' credentials and options come from. The default is the
// [Config] given to [New]; implement your own to keep them in a database (edited from an admin
// page, encrypted…).
type SettingsSource interface {
	// For is everything the adapter reads (see [Settings]).
	For(carrier CarrierID) Settings
	// Environment is where calls really go.
	Environment(carrier CarrierID) Environment
	// BooksByHand: the carrier has no API access, so [Client.Carrier] builds a manual adapter
	// that still quotes from the rate card.
	BooksByHand(carrier CarrierID) bool
}

// Sender is where the courier collects your parcels (J&T sends it with every booking).
type Sender struct {
	Name        string `json:"name,omitempty"`
	Phone       string `json:"phone,omitempty"`
	Address     string `json:"address,omitempty"`
	Area        string `json:"area,omitempty"`
	City        string `json:"city,omitempty"`
	Governorate string `json:"governorate,omitempty"`
}

// CarrierConfig is one carrier's configuration, in the PHP package's shape: a sandbox and a
// production set of keys, the mode choosing between them, and shared keys. In JSON the shared
// keys sit at the top level next to "mode", "sandbox" and "production", exactly as in
// config/couriers-eg.php.
type CarrierConfig struct {
	// Driver is "config" for a carrier described in configuration alone (see the README).
	Driver string
	// Mode is the environment you want; production is used only when the app is in production.
	Mode       Environment
	Sandbox    Settings
	Production Settings
	// Shared are the keys of both environments (webhook_secret, pay_type, auth, endpoints…).
	Shared Settings
	// ByHand books the carrier by hand: no API calls, quotes still come from its rate card.
	ByHand bool
}

// UnmarshalJSON reads the PHP shape: known keys, and everything else as a shared key.
func (c *CarrierConfig) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*c = CarrierConfig{Shared: Settings{}}
	for key, value := range raw {
		var err error
		switch key {
		case "driver":
			err = json.Unmarshal(value, &c.Driver)
		case "mode":
			err = json.Unmarshal(value, &c.Mode)
		case "sandbox":
			err = json.Unmarshal(value, &c.Sandbox)
		case "production":
			err = json.Unmarshal(value, &c.Production)
		case "by_hand":
			err = json.Unmarshal(value, &c.ByHand)
		default:
			decoded, ok := decodeJSON(value)
			if !ok {
				err = fmt.Errorf("couriers: carrier setting %q is not JSON", key)
			}
			c.Shared[key] = decoded
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// MarshalJSON writes the PHP shape.
func (c CarrierConfig) MarshalJSON() ([]byte, error) {
	out := map[string]any{}
	for k, v := range c.Shared {
		out[k] = v
	}
	if c.Driver != "" {
		out["driver"] = c.Driver
	}
	if c.Mode != "" {
		out["mode"] = c.Mode
	}
	if c.Sandbox != nil {
		out["sandbox"] = c.Sandbox
	}
	if c.Production != nil {
		out["production"] = c.Production
	}
	if c.ByHand {
		out["by_hand"] = true
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(out)
	return bytes.TrimRight(buf.Bytes(), "\n"), err
}

// EnvCarrier reads a carrier's keys from environment variables the way the PHP config does:
// PREFIX_MODE picks the environment (default sandbox), PREFIX_SANDBOX_<KEY> and
// PREFIX_PRODUCTION_<KEY> hold each environment's keys, PREFIX_BY_HAND books it by hand.
//
//	couriers.EnvCarrier("BOSTA", "api_key", "business_location_id")   // BOSTA_PRODUCTION_API_KEY…
func EnvCarrier(prefix string, keys ...string) CarrierConfig {
	prefix = strings.ToUpper(prefix)
	cfg := CarrierConfig{Mode: Sandbox, Sandbox: Settings{}, Production: Settings{}, Shared: Settings{}}
	if mode := os.Getenv(prefix + "_MODE"); mode != "" {
		cfg.Mode = Environment(mode)
	}
	for _, key := range keys {
		if v, ok := os.LookupEnv(prefix + "_SANDBOX_" + strings.ToUpper(key)); ok {
			cfg.Sandbox[key] = v
		}
		if v, ok := os.LookupEnv(prefix + "_PRODUCTION_" + strings.ToUpper(key)); ok {
			cfg.Production[key] = v
		}
	}
	cfg.ByHand, _ = strconv.ParseBool(os.Getenv(prefix + "_BY_HAND"))
	return cfg
}

// builtInDefaults are the documented hosts and defaults of the built-in carriers, used under
// whatever the configuration sets (see config/couriers-eg.php).
var builtInDefaults = map[CarrierID]struct {
	shared     Settings
	sandbox    Settings
	production Settings
}{
	Bosta: {
		sandbox:    Settings{"base_url": "https://stg-app.bosta.co/api/v2"},
		production: Settings{"base_url": "https://app.bosta.co/api/v2"},
	},
	Jnt: {
		shared:     Settings{"pay_type": "PP_PM"},
		sandbox:    Settings{"base_url": "https://demoopenapi.jtjms-eg.com/webopenplatformapi/api"},
		production: Settings{"base_url": "https://openapi.jtjms-eg.com/webopenplatformapi/api"},
	},
	SideUp: {
		production: Settings{"base_url": "https://portal.eg.sideup.co/api/merchants"},
	},
	Fincart: {
		shared:     Settings{"service_type": "standard"},
		sandbox:    Settings{"base_url": "https://api.dev.fincart.io"},
		production: Settings{"base_url": "https://api.fincart.io"},
	},
}

// configSettings is the default SettingsSource: the Config given to New.
type configSettings struct{ cfg *Config }

func (s configSettings) For(carrier CarrierID) Settings {
	carrierCfg := s.cfg.Carriers[carrier]
	env := s.Environment(carrier)
	defaults := builtInDefaults[carrier]
	out := Settings{}
	sender := map[string]any{}
	_ = Settings{"s": s.cfg.Sender}.Decode("s", &sender)
	out["sender"] = sender
	if card, ok := s.cfg.RateCards[carrier]; ok {
		out["rate_card"] = card
	}
	envDefaults, envSettings := defaults.sandbox, carrierCfg.Sandbox
	if env == Production {
		envDefaults, envSettings = defaults.production, carrierCfg.Production
	}
	for _, layer := range []Settings{defaults.shared, envDefaults, carrierCfg.Shared, envSettings} {
		for k, v := range layer {
			if v != nil {
				out[k] = v
			}
		}
	}
	if carrierCfg.Driver != "" {
		out["driver"] = carrierCfg.Driver
	}
	return out
}

func (s configSettings) Environment(carrier CarrierID) Environment {
	wantsProduction := s.cfg.Carriers[carrier].Mode == Production
	allowed := s.cfg.Production || s.cfg.AllowLiveOutsideProduction
	if wantsProduction && allowed {
		return Production
	}
	return Sandbox
}

func (s configSettings) BooksByHand(carrier CarrierID) bool {
	return s.cfg.Carriers[carrier].ByHand
}
