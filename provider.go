package couriers

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Provider is one courier's API. Each carrier has exactly one adapter, built only from that
// carrier's official documentation: a field the docs don't name is left out, and an operation they
// don't cover fails with [CodeNotImplemented] and a TODO in the adapter.
//
// Every operation fails with a [*CarrierError] (transient or not) and nothing else — except the
// context's own error when the caller cancels — so your app can decide between retrying
// (Transient) and telling an admin.
type Provider interface {
	// Quote is what the parcel would cost, everything included (shipping, size or weight,
	// postal, COD, insurance, VAT). A carrier you have a contract with prices from its rate
	// card; an aggregator answers one quote per courier. A carrier with neither fails with
	// CodeNotImplemented.
	Quote(ctx context.Context, parcel Parcel) ([]Quote, error)
	// CreateShipment books the parcel.
	CreateShipment(ctx context.Context, request ShipmentRequest) (BookedShipment, error)
	// CreateReturnPickup books a pickup of a returned parcel from the customer, back to you.
	// Only carriers that document one implement it.
	CreateReturnPickup(ctx context.Context, request ShipmentRequest) (BookedShipment, error)
	// Label is the label / airway bill to print and stick on the parcel.
	Label(ctx context.Context, trackingNumber, externalID string) (ShippingLabel, error)
	// Track is the latest status, for polling and for carriers that don't push.
	Track(ctx context.Context, trackingNumber, externalID string) (TrackingUpdate, error)
	// Cancel calls the parcel off at the carrier.
	Cancel(ctx context.Context, trackingNumber, externalID string) error
	// VerifyWebhook reports whether an incoming webhook really comes from the carrier: its
	// signature when it signs, else the shared secret it lets us configure. False rejects the
	// call (401) before anything is parsed.
	VerifyWebhook(request WebhookRequest) bool
	// ParseWebhook is the updates one webhook call carries (usually one).
	ParseWebhook(ctx context.Context, request WebhookRequest) []TrackingUpdate
	// WebhookAcknowledgement is the exact body the carrier's push protocol expects back, when it
	// expects one (J&T does); nil answers with an empty JSON object.
	WebhookAcknowledgement() map[string]any
	// StatusMap is the explicit mapping from the carrier's status codes to ours: every code its
	// docs list, and nothing guessed. A code missing here maps to StatusUnknown and is learned.
	StatusMap() map[string]TrackingStatus
}

// PickupScheduler is a carrier whose courier comes to your business location only when asked
// (Bosta): one visit a day collects every parcel booked with it. Ask for one when a parcel is
// booked and follow it with Pickup. Type-assert a [Provider] to find out:
//
//	if pickups, ok := bosta.(couriers.PickupScheduler); ok { … }
type PickupScheduler interface {
	// PickupDates are the days the courier can come, earliest first: the carrier decides
	// whether today is still possible.
	PickupDates(ctx context.Context) ([]time.Time, error)
	// FindPickup is a visit already on the carrier's books for that day and still to happen,
	// whoever asked for it (the carrier's app too); nil when there is none.
	FindPickup(ctx context.Context, date time.Time) (*PickupState, error)
	// RequestPickup asks the courier to come.
	RequestPickup(ctx context.Context, request PickupRequest) (PickupState, error)
	// Pickup is where a visit stands.
	Pickup(ctx context.Context, id string) (PickupState, error)
	// CancelPickup calls a visit off.
	CancelPickup(ctx context.Context, id string) error
}

// ReturnPickupBooker is implemented by adapters whose CreateReturnPickup is more than the
// default refusal.
type ReturnPickupBooker interface {
	BooksReturnPickups() bool
}

// CarrierDeps is everything [Client] hands an adapter it builds: the carrier's name, the settings
// of the environment it runs in (already chosen by the [SettingsSource]), the logging HTTP layer,
// the status learner, the cache and the time zone carriers' dates are read in.
type CarrierDeps struct {
	Name     CarrierID
	Settings Settings
	HTTP     *CarrierHTTP
	Statuses *StatusLearner
	Cache    Cache
	Location *time.Location
}

// CarrierFactory builds a carrier registered with [Client.Extend].
type CarrierFactory func(deps CarrierDeps) (Provider, error)

// BaseProvider is what every adapter shares; embed it in your own adapter to get settings,
// logged HTTP calls, error helpers and the default operations (Quote from the rate card,
// CreateReturnPickup not implemented, no webhook acknowledgement) for free.
type BaseProvider struct {
	CarrierDeps
}

// NewBaseProvider wraps the dependencies a factory receives.
func NewBaseProvider(deps CarrierDeps) BaseProvider {
	if deps.Settings == nil {
		deps.Settings = Settings{}
	}
	if deps.HTTP == nil {
		deps.HTTP = NewCarrierHTTP(nil, nil, 0)
	}
	if deps.Statuses == nil {
		deps.Statuses = NewStatusLearner(deps.Cache, nil, true, nil)
	}
	if deps.Cache == nil {
		deps.Cache = NewMemoryCache()
	}
	if deps.Location == nil {
		deps.Location = cairo()
	}
	return BaseProvider{deps}
}

// Setting is a setting the call can't go without: missing means the carrier isn't set up for
// this environment (CodeNotConfigured).
func (b BaseProvider) Setting(key string) (string, error) {
	value := b.Settings.String(key)
	if value == "" {
		return "", NewNotConfigured(b.Name)
	}
	return value, nil
}

// Optional is a setting that may be missing ("").
func (b BaseProvider) Optional(key string) string { return b.Settings.String(key) }

// URL is the base_url setting joined with a path.
func (b BaseProvider) URL(path string) (string, error) {
	base, err := b.Setting("base_url")
	if err != nil {
		return "", err
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/"), nil
}

// Send makes a logged call for this carrier.
func (b BaseProvider) Send(ctx context.Context, req Request) (*Response, error) {
	return b.HTTP.Send(ctx, b.Name, req)
}

// Refused is a refusal (a 4xx): trying again won't help. Its message (never our payload) goes to
// the admin: message when given, else the answer's message / msg / detail / ErrorDescription,
// else the HTTP status.
func (b BaseProvider) Refused(resp *Response, operation, message string) *CarrierError {
	if message == "" {
		message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		for _, path := range []string{"message", "msg", "detail", "ErrorDescription"} {
			if v := resp.Path(path); v != nil {
				message = str(v)
				break
			}
		}
	}
	return NewRefused(fmt.Sprintf("%s %s: %s", b.Name, operation, cut(message, 300)))
}

// MapStatus maps a carrier code through the learner with the given table.
func (b BaseProvider) MapStatus(ctx context.Context, table map[string]TrackingStatus, code, note string) TrackingStatus {
	return b.Statuses.Map(ctx, b.Name, code, table, note)
}

// RateCard is the carrier's contract prices (the "rate_card" setting), if it has one.
func (b BaseProvider) RateCard() (RateCard, bool) {
	var card RateCard
	if !b.Settings.Decode("rate_card", &card) || card.IsEmpty() {
		return RateCard{}, false
	}
	return card, true
}

// Quote prices from the contract's rate card, the same whether the carrier is booked through its
// API or by hand. A carrier without one has no price here (CodeNotImplemented).
func (b BaseProvider) Quote(_ context.Context, parcel Parcel) ([]Quote, error) {
	if card, ok := b.RateCard(); ok {
		if pricer, ok := NewRateCardPricer(b.Name, card); ok {
			return []Quote{pricer.Quote(parcel)}, nil
		}
	}
	return nil, NewNotImplemented(b.Name, "quote")
}

// CreateReturnPickup is not implemented unless the adapter documents one.
func (b BaseProvider) CreateReturnPickup(context.Context, ShipmentRequest) (BookedShipment, error) {
	return BookedShipment{}, NewNotImplemented(b.Name, "createReturnPickup")
}

// WebhookAcknowledgement is nil: an empty JSON object answers the push.
func (b BaseProvider) WebhookAcknowledgement() map[string]any { return nil }

// manualProvider is a carrier you have a contract with but no API access to yet (ByHand): the
// parcel is booked at the carrier by hand, someone types its tracking number into your app, and
// the order is moved by hand as it travels. Prices come from the contract's rate card, so it
// still competes for "cheapest". Every API operation refuses with CodeByHand.
type manualProvider struct{ BaseProvider }

func (m *manualProvider) CreateShipment(context.Context, ShipmentRequest) (BookedShipment, error) {
	return BookedShipment{}, NewByHand(m.Name, "createShipment")
}

func (m *manualProvider) Label(context.Context, string, string) (ShippingLabel, error) {
	return ShippingLabel{}, NewByHand(m.Name, "getLabel")
}

func (m *manualProvider) Track(context.Context, string, string) (TrackingUpdate, error) {
	return TrackingUpdate{}, NewByHand(m.Name, "track")
}

func (m *manualProvider) Cancel(context.Context, string, string) error {
	return NewByHand(m.Name, "cancel")
}

// VerifyWebhook is false: nothing pushes without an API.
func (m *manualProvider) VerifyWebhook(WebhookRequest) bool { return false }

func (m *manualProvider) ParseWebhook(context.Context, WebhookRequest) []TrackingUpdate { return nil }

func (m *manualProvider) StatusMap() map[string]TrackingStatus { return map[string]TrackingStatus{} }

// IsManual reports whether a provider is the by-hand adapter [Client.Carrier] builds for a
// carrier with ByHand set.
func IsManual(p Provider) bool {
	_, ok := p.(*manualProvider)
	return ok
}

func cairo() *time.Location {
	if loc, err := time.LoadLocation("Africa/Cairo"); err == nil {
		return loc
	}
	return time.FixedZone("EET", 2*60*60)
}
