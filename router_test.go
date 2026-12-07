package couriers

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// fakeCarrier is a carrier whose quote and booking outcome the test decides; it records what it
// was asked to book.
type fakeCarrier struct {
	BaseProvider
	quotes       []Quote
	quoteFails   error
	bookingFails error
	mu           sync.Mutex
	booked       []ShipmentRequest
}

func pricedFake(name CarrierID, totalMinor int64, courier string) Quote {
	return PricedQuote(name, Lines{{"shipping", totalMinor}}, "EGP", "1", false, courier)
}

func (f *fakeCarrier) Quote(context.Context, Parcel) ([]Quote, error) {
	if f.quoteFails != nil {
		return nil, f.quoteFails
	}
	return f.quotes, nil
}

func (f *fakeCarrier) CreateShipment(_ context.Context, r ShipmentRequest) (BookedShipment, error) {
	f.mu.Lock()
	f.booked = append(f.booked, r)
	f.mu.Unlock()
	if f.bookingFails != nil {
		return BookedShipment{}, f.bookingFails
	}
	return BookedShipment{TrackingNumber: strings.ToUpper(string(f.Name)) + "-1"}, nil
}

func (f *fakeCarrier) Label(context.Context, string, string) (ShippingLabel, error) {
	return ShippingLabel{Contents: []byte("%PDF")}, nil
}

func (f *fakeCarrier) Track(_ context.Context, tracking, _ string) (TrackingUpdate, error) {
	return TrackingUpdate{TrackingNumber: tracking, CarrierStatus: "x", Status: StatusInTransit}, nil
}

func (f *fakeCarrier) Cancel(context.Context, string, string) error                  { return nil }
func (f *fakeCarrier) VerifyWebhook(WebhookRequest) bool                             { return false }
func (f *fakeCarrier) ParseWebhook(context.Context, WebhookRequest) []TrackingUpdate { return nil }
func (f *fakeCarrier) StatusMap() map[string]TrackingStatus                          { return nil }

type routerFixture struct {
	client *Client
	cache  *MemoryCache
	fakes  map[CarrierID]*fakeCarrier
}

func newRouterFixture(cfg Config) *routerFixture {
	cache := NewMemoryCache()
	cfg.Cache = cache
	return &routerFixture{client: New(cfg), cache: cache, fakes: map[CarrierID]*fakeCarrier{}}
}

func (f *routerFixture) fake(name CarrierID, quotes []Quote, quoteFails, bookingFails error) {
	fake := &fakeCarrier{quotes: quotes, quoteFails: quoteFails, bookingFails: bookingFails}
	f.fakes[name] = fake
	f.client.Extend(name, func(deps CarrierDeps) (Provider, error) {
		fake.BaseProvider = NewBaseProvider(deps)
		return fake, nil
	})
}

func routerParcel() Parcel {
	return Parcel{Governorate: Cairo, WeightGrams: 1000, WeightKnown: true, Size: SizeMedium, SizeKnown: true, DeclaredValue: EGP(0), CashOnDelivery: EGP(0)}
}

func routerRequest() ShipmentRequest {
	return ShipmentRequest{Reference: "ORD-1", ReceiverName: "Layla", ReceiverPhone: "01000000000", AddressLine: "12 Nile St", City: "Cairo", Governorate: "cairo", Description: "Vase", Pieces: 1, CashOnDelivery: EGP(0), DeclaredValue: EGP(0)}
}

func keys(candidates []Candidate) []string {
	var out []string
	for _, c := range candidates {
		out = append(out, c.Key())
	}
	return out
}

func TestTheCheapestPricedCarrierWinsAndUnpricedOnesComeAfter(t *testing.T) {
	f := newRouterFixture(Config{})
	f.fake("alpha", []Quote{pricedFake("alpha", 9000, "")}, nil, nil)
	f.fake("beta", []Quote{pricedFake("beta", 7000, "")}, nil, nil)
	f.fake("gamma", nil, NewNotImplemented("gamma", "quote"), nil)

	candidates, err := f.client.Router("gamma", "alpha", "beta").Candidates(context.Background(), routerParcel())
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(candidates); !reflect.DeepEqual(got, []string{"beta", "alpha", "gamma"}) {
		t.Errorf("order: %v", got)
	}
}

func TestACarrierThatDoesNotServeTheParcelIsRuledOutWithItsReason(t *testing.T) {
	f := newRouterFixture(Config{})
	f.fake("alpha", []Quote{UnavailableQuote("alpha", "not_served", "", "")}, nil, nil)
	f.fake("beta", []Quote{pricedFake("beta", 7000, "")}, nil, nil)

	candidates, _ := f.client.Router("alpha", "beta").Candidates(context.Background(), routerParcel())

	equal(t, candidates[0].Carrier, "beta", "first")
	equal(t, candidates[1].Skipped, "not_served", "skipped")
}

func TestPriorityKeepsYourOrder(t *testing.T) {
	f := newRouterFixture(Config{})
	f.fake("alpha", []Quote{pricedFake("alpha", 9000, "")}, nil, nil)
	f.fake("beta", []Quote{pricedFake("beta", 7000, "")}, nil, nil)

	best, ok, _ := f.client.Router("alpha", "beta").Strategy(Priority).Choose(context.Background(), routerParcel())

	equal(t, ok, true, "chosen")
	equal(t, best.Carrier, "alpha", "carrier")
}

func TestYourOwnScoreAndFilterDecide(t *testing.T) {
	f := newRouterFixture(Config{})
	f.fake("alpha", []Quote{pricedFake("alpha", 9000, "")}, nil, nil)
	f.fake("beta", []Quote{pricedFake("beta", 7000, "")}, nil, nil)
	f.fake("gamma", []Quote{pricedFake("gamma", 5000, "")}, nil, nil)

	router := f.client.Router("alpha", "beta", "gamma").
		Only(func(c Candidate, _ Parcel) bool { return c.Carrier != "gamma" }).
		RankBy(func(c Candidate, _ Parcel) (float64, bool) {
			if c.Carrier == "alpha" {
				return 1, true
			}
			return 2, true
		})

	best, _, _ := router.Choose(context.Background(), routerParcel())
	equal(t, best.Carrier, "alpha", "chosen")
	candidates, _ := router.Candidates(context.Background(), routerParcel())
	for _, c := range candidates {
		if c.Carrier == "gamma" {
			equal(t, c.Skipped, "rejected", "gamma")
		}
	}
}

func TestAnAggregatorCompetesPerCourierAndBooksWithTheChosenOne(t *testing.T) {
	f := newRouterFixture(Config{})
	f.fake("alpha", []Quote{pricedFake("alpha", 9000, "")}, nil, nil)
	f.fake("agg", []Quote{pricedFake("agg", 9500, "pdc"), pricedFake("agg", 8000, "jnt")}, nil, nil)

	booking, err := f.client.Router("alpha", "agg").Book(context.Background(), routerParcel(), routerRequest())
	if err != nil {
		t.Fatal(err)
	}

	equal(t, booking.Carrier(), "agg", "carrier")
	equal(t, booking.Courier(), "jnt", "courier")
	equal(t, f.fakes["agg"].booked[0].Courier, "jnt", "booked with courier")
}

func TestAFailedBookingFallsBackToTheNextAndACarrierThatWasDownSitsOut(t *testing.T) {
	f := newRouterFixture(Config{})
	f.fake("alpha", []Quote{pricedFake("alpha", 7000, "")}, nil, NewUnavailable("alpha create: HTTP 503"))
	f.fake("beta", []Quote{pricedFake("beta", 9000, "")}, nil, nil)
	ctx := context.Background()

	booking, err := f.client.Router("alpha", "beta").Book(ctx, routerParcel(), routerRequest())
	if err != nil {
		t.Fatal(err)
	}
	next, _ := f.client.Router("alpha", "beta").Candidates(ctx, routerParcel())

	equal(t, booking.Carrier(), "beta", "fell back")
	equal(t, len(booking.Failures), 1, "failures")
	equal(t, booking.Failures[0].Key, "alpha", "failed key")
	equal(t, next[0].Carrier, "beta", "next first")
	equal(t, next[1].Skipped, "cooling_down", "alpha cools down")
}

func TestWhenEveryUsableCarrierIsCoolingDownTheyAreTriedAnyway(t *testing.T) {
	f := newRouterFixture(Config{})
	f.fake("alpha", []Quote{pricedFake("alpha", 7000, "")}, nil, nil)
	f.client.Router().CoolDown(context.Background(), "alpha")

	booking, err := f.client.Router("alpha").Book(context.Background(), routerParcel(), routerRequest())
	if err != nil {
		t.Fatal(err)
	}
	equal(t, booking.Booked.TrackingNumber, "ALPHA-1", "tracking")
}

func TestNobodyAbleToTakeItSaysWhyAndIsTransientWhenAnOutageWasInvolved(t *testing.T) {
	f := newRouterFixture(Config{})
	f.fake("alpha", []Quote{UnavailableQuote("alpha", "over_weight", "", "")}, nil, nil)
	f.fake("beta", []Quote{pricedFake("beta", 9000, "")}, nil, NewUnavailable("beta create: timeout"))

	_, err := f.client.Router("alpha", "beta").Book(context.Background(), routerParcel(), routerRequest())

	var none *NoCarrierAvailableError
	if !errors.As(err, &none) {
		t.Fatalf("expected NoCarrierAvailableError, got %v", err)
	}
	equal(t, none.Transient, true, "transient")
	equal(t, none.Code, CodeNoCarrierAvailable, "code")
	if !strings.Contains(none.Error(), "alpha: over_weight") || !strings.Contains(none.Error(), "beta: beta create: timeout") {
		t.Errorf("message: %s", none.Error())
	}
	ce := carrierErr(t, err)
	equal(t, ce.Transient, true, "found as a CarrierError")
}

func TestWithoutNamedCarriersItRoutesBetweenThoseWithARateCard(t *testing.T) {
	f := newRouterFixture(Config{RateCards: map[CarrierID]RateCard{"beta": {Type: "zone"}}})
	f.fake("beta", []Quote{pricedFake("beta", 9000, "")}, nil, nil)

	best, ok, err := f.client.Router().Choose(context.Background(), routerParcel())
	if err != nil || !ok {
		t.Fatalf("choose: %v %v", ok, err)
	}
	equal(t, best.Carrier, "beta", "carrier")

	_, err = newRouterFixture(Config{}).client.Router().Candidates(context.Background(), routerParcel())
	equal(t, errors.Is(err, ErrNoCarriersToRoute), true, "nothing to route between")
}
