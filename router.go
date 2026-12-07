package couriers

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"
)

// Strategy is how the router ranks the carriers that can take a parcel.
type Strategy string

// The built-in strategies.
const (
	// Cheapest puts the lowest total first; carriers without a price (no rate card) come after
	// every priced one, in the order given. The default.
	Cheapest Strategy = "cheapest"
	// Priority keeps the order given (your preference), skipping carriers whose rate card says
	// they can't take the parcel.
	Priority Strategy = "priority"
)

// Candidate is one way to ship the parcel: a carrier (and, behind an aggregator, a courier), with
// its quote when its rate card priced it. Skipped says why it was ruled out: a quote reason
// (not_served, over_weight…), "cooling_down" after a recent outage, or "rejected" by your filter
// or score.
type Candidate struct {
	Carrier CarrierID
	Courier string
	// Quote is nil when the carrier couldn't be priced (no rate card, pricing API down): it is
	// still bookable, just unpriced.
	Quote   *Quote
	Skipped string
}

// IsPriced reports whether the candidate has an available quote.
func (c Candidate) IsPriced() bool { return c.Quote != nil && c.Quote.Available }

// Total is the quoted total; ok is false when the candidate isn't priced.
func (c Candidate) Total() (Money, bool) {
	if c.Quote == nil {
		return Money{}, false
	}
	return c.Quote.Total()
}

// Key is carrier and courier as one key ("bosta", "sideup:pdc").
func (c Candidate) Key() string { return candidateKey(c.Carrier, c.Courier) }

func candidateKey(carrier CarrierID, courier string) string {
	if courier == "" {
		return string(carrier)
	}
	return string(carrier) + ":" + courier
}

// RoutedBooking is what the router booked: with whom, at what quoted price, and every carrier
// that failed first.
type RoutedBooking struct {
	Chosen Candidate
	Booked BookedShipment
	// Failures are the carriers that failed before it, in the order tried.
	Failures []Failure
}

// Carrier is the carrier that took the parcel.
func (b RoutedBooking) Carrier() CarrierID { return b.Chosen.Carrier }

// Courier is the courier behind an aggregator, "" for a direct carrier.
func (b RoutedBooking) Courier() string { return b.Chosen.Courier }

// ScoreFunc is your own ranking: lowest first; ok false rules the candidate out ("rejected").
type ScoreFunc func(c Candidate, p Parcel) (score float64, ok bool)

// FilterFunc rules candidates out when it returns false ("rejected").
type FilterFunc func(c Candidate, p Parcel) bool

// ErrNoCarriersToRoute is returned when no carriers are named and none has a rate card.
var ErrNoCarriersToRoute = errors.New("couriers: name the carriers to route between: Router(...) or Config.Routing.Carriers")

// Router picks the carrier for a parcel and books it, falling back down the ranking when a
// carrier fails:
//
//  1. ask every candidate carrier for a quote (an aggregator answers one per courier);
//  2. rule out what can't take it: the rate card says not served / over weight / no price,
//     your Only filter says no, or the carrier failed transiently a moment ago (cooling down);
//  3. rank the rest by the strategy (cheapest by default; carriers without a rate card go last);
//  4. book with the first; on any [*CarrierError] try the next, and put a carrier that was down
//     on a short cooldown so the next parcels skip it. If every usable carrier is cooling down,
//     they are tried anyway.
//
// A Router is a value: Using, Strategy, RankBy and Only return a configured copy.
type Router struct {
	client   *Client
	carriers []CarrierID
	strategy Strategy
	score    ScoreFunc
	filter   FilterFunc
	cooldown time.Duration
}

// Router is a router between these carriers, in your order of preference; none named uses
// [RoutingConfig.Carriers], else every carrier with a rate card.
func (c *Client) Router(carriers ...CarrierID) Router {
	r := Router{client: c, carriers: c.cfg.Routing.Carriers, strategy: c.cfg.Routing.Strategy, cooldown: c.cfg.Routing.Cooldown}
	if r.strategy == "" {
		r.strategy = Cheapest
	}
	if r.cooldown == 0 {
		r.cooldown = 300 * time.Second
	}
	if len(carriers) > 0 {
		r.carriers = append([]CarrierID(nil), carriers...)
	}
	return r
}

// Using is a copy routing between these carriers, in your order of preference.
func (r Router) Using(carriers ...CarrierID) Router {
	r.carriers = append([]CarrierID(nil), carriers...)
	return r
}

// Strategy is a copy ranking by a built-in strategy.
func (r Router) Strategy(strategy Strategy) Router {
	r.strategy, r.score = strategy, nil
	return r
}

// RankBy is a copy ranking by your own score, lowest first.
func (r Router) RankBy(score ScoreFunc) Router {
	r.score = score
	return r
}

// Only is a copy that rules out the candidates the filter refuses (e.g. no FedEx for cash on delivery).
func (r Router) Only(filter FilterFunc) Router {
	r.filter = filter
	return r
}

// Candidates is every candidate: the usable ones ranked best first, then the ruled-out ones with
// Skipped set. It fails only when there are no carriers to route between.
func (r Router) Candidates(ctx context.Context, parcel Parcel) ([]Candidate, error) {
	collected, err := r.collect(ctx, parcel)
	if err != nil {
		return nil, err
	}
	var usable, skipped, cooling []indexed
	for order, candidate := range collected {
		switch {
		case candidate.Skipped != "":
			skipped = append(skipped, indexed{order, candidate})
		case r.filter != nil && !r.filter(candidate, parcel):
			candidate.Skipped = "rejected"
			skipped = append(skipped, indexed{order, candidate})
		case r.isCoolingDown(ctx, candidate.Carrier):
			cooling = append(cooling, indexed{order, candidate})
		default:
			usable = append(usable, indexed{order, candidate})
		}
	}

	ranked, rejected := r.rank(usable, parcel)
	out := []Candidate{}
	// every usable carrier was down a moment ago: try them anyway rather than give up
	if len(ranked) == 0 && len(cooling) > 0 {
		rankedCooling, rejectedCooling := r.rank(cooling, parcel)
		out = append(out, rankedCooling...)
		out = append(out, plain(skipped)...)
		out = append(out, rejected...)
		return append(out, rejectedCooling...), nil
	}
	out = append(out, ranked...)
	out = append(out, plain(skipped)...)
	out = append(out, rejected...)
	for _, c := range cooling {
		c.candidate.Skipped = "cooling_down"
		out = append(out, c.candidate)
	}
	return out, nil
}

// Choose is the best candidate; ok is false when nobody can take the parcel.
func (r Router) Choose(ctx context.Context, parcel Parcel) (best Candidate, ok bool, err error) {
	candidates, err := r.Candidates(ctx, parcel)
	if err != nil || len(candidates) == 0 || candidates[0].Skipped != "" {
		return Candidate{}, false, err
	}
	return candidates[0], true, nil
}

// Book books with the best candidate, falling back to the next on failure. When every candidate
// was ruled out or failed it returns a [*NoCarrierAvailableError]. An error that isn't a
// *CarrierError (the context ending) stops the routing at once.
func (r Router) Book(ctx context.Context, parcel Parcel, request ShipmentRequest) (RoutedBooking, error) {
	candidates, err := r.Candidates(ctx, parcel)
	if err != nil {
		return RoutedBooking{}, err
	}
	var failures []Failure
	for _, candidate := range candidates {
		if candidate.Skipped != "" {
			continue
		}
		booked, err := r.bookWith(ctx, candidate, request)
		if err == nil {
			return RoutedBooking{Chosen: candidate, Booked: booked, Failures: failures}, nil
		}
		ce, ok := AsCarrierError(err)
		if !ok {
			return RoutedBooking{}, err
		}
		failures = append(failures, Failure{Key: candidate.Key(), Err: ce})
		if ce.Transient {
			r.coolDown(ctx, candidate.Carrier)
		}
	}
	return RoutedBooking{}, newNoCarrierAvailable(candidates, failures)
}

func (r Router) bookWith(ctx context.Context, candidate Candidate, request ShipmentRequest) (BookedShipment, error) {
	provider, err := r.client.Carrier(candidate.Carrier)
	if err != nil {
		return BookedShipment{}, NewRefused(err.Error())
	}
	if candidate.Courier != "" {
		request = request.WithCourier(candidate.Courier)
	}
	return provider.CreateShipment(ctx, request)
}

type indexed struct {
	order     int
	candidate Candidate
}

func plain(items []indexed) []Candidate {
	out := make([]Candidate, 0, len(items))
	for _, item := range items {
		out = append(out, item.candidate)
	}
	return out
}

// collect is one candidate per carrier, or per courier behind an aggregator, in the given order.
func (r Router) collect(ctx context.Context, parcel Parcel) ([]Candidate, error) {
	names := r.carriers
	if len(names) == 0 {
		names = r.client.rateCardCarriers()
		if len(names) == 0 {
			return nil, ErrNoCarriersToRoute
		}
	}
	var candidates []Candidate
	for _, name := range names {
		provider, err := r.client.Carrier(name)
		if err != nil {
			return nil, err // a name the client can't build is a programming error, as in the PHP package
		}
		quotes, err := provider.Quote(ctx, parcel)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// no rate card / pricing API down: bookable, just unpriced
			candidates = append(candidates, Candidate{Carrier: name})
			continue
		}
		for i := range quotes {
			quote := quotes[i]
			skipped := ""
			if !quote.Available {
				skipped = quote.Reason
				if skipped == "" {
					skipped = "unavailable"
				}
			}
			candidates = append(candidates, Candidate{Carrier: name, Courier: quote.Courier, Quote: &quote, Skipped: skipped})
		}
	}
	return candidates, nil
}

// rank orders the usable candidates and returns those a custom score rules out.
func (r Router) rank(usable []indexed, parcel Parcel) (ranked, rejected []Candidate) {
	items := append([]indexed(nil), usable...)
	if r.score != nil {
		type scored struct {
			indexed
			score float64
		}
		var kept []scored
		for _, item := range items {
			score, ok := r.score(item.candidate, parcel)
			if !ok {
				item.candidate.Skipped = "rejected"
				rejected = append(rejected, item.candidate)
				continue
			}
			kept = append(kept, scored{item, score})
		}
		sort.SliceStable(kept, func(i, j int) bool {
			if kept[i].score != kept[j].score {
				return kept[i].score < kept[j].score
			}
			return kept[i].order < kept[j].order
		})
		for _, k := range kept {
			ranked = append(ranked, k.candidate)
		}
		return ranked, rejected
	}
	if r.strategy == Priority {
		sort.SliceStable(items, func(i, j int) bool { return items[i].order < items[j].order })
	} else {
		total := func(c Candidate) int64 {
			if t, ok := c.Total(); ok {
				return t.Minor
			}
			return math.MaxInt64
		}
		sort.SliceStable(items, func(i, j int) bool {
			a, b := items[i].candidate, items[j].candidate
			if a.IsPriced() != b.IsPriced() {
				return a.IsPriced()
			}
			if total(a) != total(b) {
				return total(a) < total(b)
			}
			return items[i].order < items[j].order
		})
	}
	return plain(items), nil
}

func cooldownKey(carrier CarrierID) string { return "couriers-eg:cooldown:" + string(carrier) }

func (r Router) isCoolingDown(ctx context.Context, carrier CarrierID) bool {
	_, ok := r.client.cache.Get(ctx, cooldownKey(carrier))
	return ok
}

func (r Router) coolDown(ctx context.Context, carrier CarrierID) {
	if r.cooldown > 0 {
		r.client.cache.Set(ctx, cooldownKey(carrier), []byte("1"), r.cooldown)
	}
}

// CoolDown puts a carrier on the cooldown as if it had just failed transiently.
func (r Router) CoolDown(ctx context.Context, carrier CarrierID) { r.coolDown(ctx, carrier) }
