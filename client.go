package couriers

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Config is everything [New] needs. The zero value is a working sandbox client with no carriers
// configured.
type Config struct {
	// Production says the app runs in production. Carriers' production APIs are called only
	// then, whatever a carrier's Mode says, so a developer's machine or a staging server can't
	// book a real parcel by accident.
	Production bool
	// AllowLiveOutsideProduction lets a carrier's Mode pick production outside production too
	// (the PHP package's sandbox_outside_production = false).
	AllowLiveOutsideProduction bool

	// Carriers holds each carrier's keys, by name.
	Carriers map[CarrierID]CarrierConfig
	// RateCards holds your contracts' prices, by carrier (see [RateCard]).
	RateCards map[CarrierID]RateCard
	// Sender is where couriers collect your parcels.
	Sender Sender

	// Routing configures [Client.Router].
	Routing RoutingConfig

	// StatusOverrides are your corrections, checked before any adapter's own table:
	// carrier => their code => our status.
	StatusOverrides map[CarrierID]map[string]TrackingStatus
	// DisableStatusLearning stops remembering status codes no table maps.
	DisableStatusLearning bool
	// OnUnknownStatus is called the first time a carrier sends a code no table maps.
	OnUnknownStatus func(ctx context.Context, status UnknownStatus)

	// Settings replaces this Config as the source of carriers' settings (keep them in a
	// database). Routing, rate-card listing and config-only detection still read this Config.
	Settings SettingsSource
	// HTTPClient makes the calls (default http.DefaultClient).
	HTTPClient *http.Client
	// Timeout is how long a carrier call may take before it is a transient failure (default 20s).
	Timeout time.Duration
	// Logger records every carrier call, scrubbed (default: nothing).
	Logger CallLogger
	// Cache keeps lookups, cooldowns and learned statuses (default: in memory).
	Cache Cache
	// Location is how carriers' dates are read (default Africa/Cairo).
	Location *time.Location
}

// RoutingConfig configures [Client.Router].
type RoutingConfig struct {
	// Carriers are the default candidates, in your order of preference. None named: every
	// carrier with a rate card, by name.
	Carriers []CarrierID
	// Strategy ranks the candidates (default Cheapest).
	Strategy Strategy
	// Cooldown is how long a carrier that failed transiently sits out (default 300s; negative: never).
	Cooldown time.Duration
}

// Client builds carriers' adapters with the settings of the environment they should run in. A
// carrier switched to ByHand gets a manual adapter (no API calls, quotes from its rate card) —
// a built-in one, or any other courier you have a contract with but no API for (Turbo, SMSA…);
// a carrier configured with Driver "config" gets the config-only adapter; register code-built
// carriers with [Client.Extend]. Safe for concurrent use.
type Client struct {
	cfg      Config
	settings SettingsSource
	http     *CarrierHTTP
	statuses *StatusLearner
	cache    Cache
	location *time.Location

	mu     sync.RWMutex
	custom map[CarrierID]CarrierFactory
}

// New builds a client from the configuration.
func New(cfg Config) *Client {
	c := &Client{cfg: cfg, custom: map[CarrierID]CarrierFactory{}}
	c.settings = cfg.Settings
	if c.settings == nil {
		c.settings = configSettings{cfg: &c.cfg}
	}
	c.cache = cfg.Cache
	if c.cache == nil {
		c.cache = NewMemoryCache()
	}
	c.location = cfg.Location
	if c.location == nil {
		c.location = cairo()
	}
	c.http = NewCarrierHTTP(cfg.HTTPClient, cfg.Logger, cfg.Timeout)
	c.statuses = NewStatusLearner(c.cache, cfg.StatusOverrides, !cfg.DisableStatusLearning, cfg.OnUnknownStatus)
	return c
}

// Carrier is the adapter of a built-in carrier ("bosta"), a carrier registered with Extend, or a
// config-only one. An unknown name fails with an error wrapping [ErrUnknownCarrier].
func (c *Client) Carrier(name CarrierID) (Provider, error) {
	deps := c.deps(name)
	c.mu.RLock()
	factory, custom := c.custom[name]
	c.mu.RUnlock()
	if custom {
		return factory(deps)
	}
	if !name.IsBuiltIn() && deps.Settings.String("driver") == "config" {
		return newConfigurableProvider(NewBaseProvider(deps)), nil
	}
	base := NewBaseProvider(deps)
	if c.settings.BooksByHand(name) {
		return &manualProvider{base}, nil
	}
	if !name.IsBuiltIn() {
		return nil, fmt.Errorf("%w [%s]", ErrUnknownCarrier, name)
	}
	switch name {
	case Bosta:
		return &bostaProvider{base}, nil
	case Jnt:
		return &jntProvider{base}, nil
	case SideUp:
		return &sideUpProvider{base}, nil
	default:
		return &fincartProvider{base}, nil
	}
}

func (c *Client) deps(name CarrierID) CarrierDeps {
	return CarrierDeps{Name: name, Settings: c.settings.For(name), HTTP: c.http, Statuses: c.statuses, Cache: c.cache, Location: c.location}
}

// Extend registers a carrier (or replaces a built-in one). The factory receives the carrier's
// settings and the shared HTTP layer, learner and cache; embed [BaseProvider] to reuse them.
func (c *Client) Extend(name CarrierID, factory CarrierFactory) *Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.custom[name] = factory
	return c
}

// Supports reports whether the client can build that carrier.
func (c *Client) Supports(name CarrierID) bool {
	c.mu.RLock()
	_, custom := c.custom[name]
	c.mu.RUnlock()
	return custom || name.IsBuiltIn() || c.settings.BooksByHand(name) || c.settings.For(name).String("driver") == "config"
}

// Names lists every carrier the client can build: the built-in ones, then registered and
// config-only ones by name.
func (c *Client) Names() []CarrierID {
	names := BuiltInCarriers()
	seen := map[CarrierID]bool{}
	for _, n := range names {
		seen[n] = true
	}
	var extra []CarrierID
	c.mu.RLock()
	for n := range c.custom {
		if !seen[n] {
			seen[n] = true
			extra = append(extra, n)
		}
	}
	c.mu.RUnlock()
	for n, carrier := range c.cfg.Carriers {
		if (carrier.Driver == "config" || carrier.ByHand) && !seen[n] {
			seen[n] = true
			extra = append(extra, n)
		}
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i] < extra[j] })
	return append(names, extra...)
}

// Environment is where a carrier's calls go: sandbox or production.
func (c *Client) Environment(carrier CarrierID) Environment { return c.settings.Environment(carrier) }

// Statuses is the learner that maps carriers' codes and remembers the unknown ones.
func (c *Client) Statuses() *StatusLearner { return c.statuses }

// HTTP is the logging HTTP layer every adapter uses.
func (c *Client) HTTP() *CarrierHTTP { return c.http }

// MapStatus is our status for a carrier's code: your override, else the adapter's table, else
// unknown (and learned).
func (c *Client) MapStatus(ctx context.Context, carrier CarrierID, code, note string) (TrackingStatus, error) {
	provider, err := c.Carrier(carrier)
	if err != nil {
		return StatusUnknown, err
	}
	if configurable, ok := provider.(*configurableProvider); ok {
		return configurable.mapStatus(ctx, code, note), nil
	}
	return c.statuses.Map(ctx, carrier, code, provider.StatusMap(), note), nil
}

// rateCardCarriers are the carriers you have a rate card for, by name.
func (c *Client) rateCardCarriers() []CarrierID {
	var names []CarrierID
	for name, card := range c.cfg.RateCards {
		if !card.IsEmpty() {
			names = append(names, name)
		}
	}
	sort.Slice(names, func(i, j int) bool { return names[i] < names[j] })
	return names
}
