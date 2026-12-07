package couriers

import (
	"bytes"
	"encoding/json"
	"time"
)

// ShipmentRequest is everything an adapter needs to book one parcel, carrier-neutral. Your app
// builds it from its order; each adapter translates it into its own fields and leaves out what
// its API has no place for. An empty optional string means "not given".
//
// WaybillNote is printed on the waybill by every carrier (a "FRAGILE" warning, say), Fragile sets
// the carrier's own flag where it has one, and DeclaredValue is what the parcel is worth so
// carriers that insure by value can.
type ShipmentRequest struct {
	// Reference is your order number: the carrier's "business reference".
	Reference           string
	ReceiverName        string
	ReceiverPhone       string
	ReceiverSecondPhone string
	ReceiverEmail       string
	AddressLine         string
	Building            string
	Floor               string
	Apartment           string
	Area                string
	City                string
	// Governorate is the governorate's value ("cairo"): adapters map it to the carrier's city.
	Governorate string
	Latitude    *float64
	Longitude   *float64
	Description string
	Pieces      int
	// CashOnDelivery is zero when the order was paid online.
	CashOnDelivery Money
	DeclaredValue  Money
	Fragile        bool
	Insure         bool
	WaybillNote    string
	// Locality is the town or district as the shopper typed it ("العبور"); City is the governorate.
	Locality string
	// WeightGrams is the packed parcel's weight, for carriers that price or book by weight (0 = unknown).
	WeightGrams int
	// AllowOpen lets the shopper open the parcel before accepting it (Bosta's allow-open-on-delivery).
	AllowOpen bool
	// Courier picks the courier behind an aggregator (SideUp: "pdc", "jnt"…).
	Courier string
	// PhotoURLs are public links to the products' photos, for carriers that show the courier what
	// is inside (Bosta's allow-open needs 1–10).
	PhotoURLs []string
}

// WithCourier is a copy of the request booked with that courier behind an aggregator.
func (r ShipmentRequest) WithCourier(courier string) ShipmentRequest {
	r.Courier = courier
	return r
}

// Parcel is everything a price depends on, carrier-neutral. WeightKnown and SizeKnown are false
// when some product had none and a default stood in: the quote is then an estimate, and says so.
type Parcel struct {
	// Governorate is empty when the address names none.
	Governorate Governorate
	// Localities are the town and area as the shopper typed them, for carriers that price some towns apart.
	Localities     []string
	WeightGrams    int
	WeightKnown    bool
	Size           ParcelSize
	SizeKnown      bool
	DeclaredValue  Money
	CashOnDelivery Money
	Insure         bool
	AllowOpen      bool
	// Kind defaults to KindForward.
	Kind ShipmentKind
}

// Line is one priced line of a quote, in minor units ("shipping", "size", "postal", "weight",
// "cod", "insurance", "open", "vat").
type Line struct {
	Name  string
	Minor int64
}

// Lines are a quote's lines in the order the contract states them. They marshal to JSON as an
// object ({"shipping": 6000, "vat": 840}).
type Lines []Line

// Get is a line's amount, zero when the quote has no such line.
func (l Lines) Get(name string) int64 {
	for _, line := range l {
		if line.Name == name {
			return line.Minor
		}
	}
	return 0
}

// Has reports whether the quote has that line.
func (l Lines) Has(name string) bool {
	for _, line := range l {
		if line.Name == name {
			return true
		}
	}
	return false
}

// Sum is every line added up.
func (l Lines) Sum() int64 {
	var sum int64
	for _, line := range l {
		sum += line.Minor
	}
	return sum
}

// MarshalJSON writes the lines as one object, in order.
func (l Lines) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, line := range l {
		if i > 0 {
			b.WriteByte(',')
		}
		name, _ := json.Marshal(line.Name)
		b.Write(name)
		b.WriteByte(':')
		b.WriteString(jsonInt(line.Minor))
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// UnmarshalJSON reads the object MarshalJSON writes, keeping its order.
func (l *Lines) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		return err
	}
	var lines Lines
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		var minor int64
		if err := dec.Decode(&minor); err != nil {
			return err
		}
		lines = append(lines, Line{Name: key.(string), Minor: minor})
	}
	*l = lines
	return nil
}

// Quote is what one carrier (and, behind an aggregator, one courier) would charge for one
// parcel, VAT included, line by line. An unavailable quote carries why (Reason: "not_served",
// "over_weight", "no_price", "cod_over_limit") instead of a total.
type Quote struct {
	Carrier   CarrierID `json:"carrier"`
	Courier   string    `json:"courier,omitempty"`
	Available bool      `json:"available"`
	Lines     Lines     `json:"lines"`
	Currency  string    `json:"currency"`
	Zone      string    `json:"zone,omitempty"`
	Estimated bool      `json:"estimated"`
	// Source is "rate_card" (our contract prices) or "live" (the carrier's pricing API).
	Source string `json:"source"`
	Reason string `json:"reason,omitempty"`
}

// PricedQuote is an available quote. Zero lines are dropped, as the PHP package's array_filter does.
func PricedQuote(carrier CarrierID, lines Lines, currency, zone string, estimated bool, courier string) Quote {
	kept := Lines{}
	for _, line := range lines {
		if line.Minor != 0 {
			kept = append(kept, line)
		}
	}
	if currency == "" {
		currency = DefaultCurrency
	}
	return Quote{Carrier: carrier, Courier: courier, Available: true, Lines: kept, Currency: currency, Zone: zone, Estimated: estimated, Source: "rate_card"}
}

// UnavailableQuote is a quote that can't be priced, with its reason.
func UnavailableQuote(carrier CarrierID, reason, courier, zone string) Quote {
	return Quote{Carrier: carrier, Courier: courier, Available: false, Lines: Lines{}, Currency: DefaultCurrency, Zone: zone, Source: "rate_card", Reason: reason}
}

// Total is the sum of the lines; ok is false for an unavailable quote.
func (q Quote) Total() (total Money, ok bool) {
	if !q.Available {
		return Money{}, false
	}
	return Money{Minor: q.Lines.Sum(), Currency: q.Currency}, true
}

// Key is carrier and courier as one key ("bosta", "sideup:pdc"), for pickers.
func (q Quote) Key() string { return candidateKey(q.Carrier, q.Courier) }

// BookedShipment is what a carrier answered when it accepted a parcel.
type BookedShipment struct {
	// ExternalID is the carrier's own id for the shipment, when it has one apart from the tracking number.
	ExternalID     string `json:"external_id,omitempty"`
	TrackingNumber string `json:"tracking_number"`
	// LabelURL is a link to the label the carrier hosts, if it gave one; it may expire, so keep a copy.
	LabelURL string `json:"label_url,omitempty"`
}

// ShippingLabel is a printable label: the file itself, or only a link when that is all the carrier gives.
type ShippingLabel struct {
	Contents []byte
	MimeType string
	URL      string
}

// TrackingUpdate is one status a carrier reported, from a webhook or a tracking call.
// CarrierStatus is the raw code as the carrier sent it (kept for the record and the admin);
// Status is our mapping of it.
type TrackingUpdate struct {
	TrackingNumber string         `json:"tracking_number"`
	CarrierStatus  string         `json:"carrier_status"`
	Status         TrackingStatus `json:"status"`
	// OccurredAt is the zero time when the carrier didn't say.
	OccurredAt time.Time `json:"occurred_at"`
	// EventKey makes this update unique at the carrier, for idempotency: the carrier's event id
	// when it sends one, else what the adapter documents as the next best thing (tracking +
	// status + time). Carriers retry pushes: apply each key once.
	EventKey string `json:"event_key,omitempty"`
	Note     string `json:"note,omitempty"`
}

// PickupRequest asks a carrier's courier to come to your business location on a day, for the
// parcels booked with it.
type PickupRequest struct {
	Date         time.Time
	ContactName  string
	ContactPhone string
	Parcels      int
	// TrackingNumbers are the parcels known to be waiting so far (more may join before it comes).
	TrackingNumbers []string
	Note            string
	// Fragile: the parcels need careful handling (Bosta's hasFragileItems).
	Fragile bool
}

// PickupState is a courier's visit to your location as the carrier reads it: its id, where it
// stands, and the day (and hours) it is on.
type PickupState struct {
	ID     string
	Status PickupStatus
	// CarrierState is the carrier's own word ("Route Assigned"), kept as is.
	CarrierState string
	// Date is the zero time when the carrier gave none.
	Date     time.Time
	TimeSlot string
}
