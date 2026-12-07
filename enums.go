package couriers

// TrackingStatus is where a parcel is, in our words. Every carrier adapter maps its own codes
// onto these through an explicit table ([Provider.StatusMap]), so an app only ever reasons about
// these.
//
//	happy path:   created ─▶ picked_up ─▶ in_transit ─▶ out_for_delivery ─▶ delivered
//	on the way:   delivery_failed · on_hold          (still with the courier)
//	for a person: returning · returned · damaged · cancelled · lost · unknown
//
// Suggested use: apply updates forward only. Once a parcel is at a terminal state nothing changes
// it, and a happy-path update older than where the parcel already is (a replay) is ignored.
type TrackingStatus string

// The 13 tracking statuses.
const (
	StatusCreated        TrackingStatus = "created"
	StatusPickedUp       TrackingStatus = "picked_up"
	StatusInTransit      TrackingStatus = "in_transit"
	StatusOutForDelivery TrackingStatus = "out_for_delivery"
	StatusDeliveryFailed TrackingStatus = "delivery_failed"
	StatusOnHold         TrackingStatus = "on_hold"
	StatusDelivered      TrackingStatus = "delivered"
	StatusReturning      TrackingStatus = "returning"
	StatusReturned       TrackingStatus = "returned"
	StatusDamaged        TrackingStatus = "damaged"
	StatusCancelled      TrackingStatus = "cancelled"
	StatusLost           TrackingStatus = "lost"
	// StatusUnknown is a code the mapping doesn't list: kept raw on the update, flagged, never guessed at.
	StatusUnknown TrackingStatus = "unknown"
)

// TrackingStatuses lists every status in declaration order.
func TrackingStatuses() []TrackingStatus {
	return []TrackingStatus{
		StatusCreated, StatusPickedUp, StatusInTransit, StatusOutForDelivery, StatusDeliveryFailed, StatusOnHold,
		StatusDelivered, StatusReturning, StatusReturned, StatusDamaged, StatusCancelled, StatusLost, StatusUnknown,
	}
}

// ParseTrackingStatus reads a status by its value ("delivered"); ok is false for anything else.
func ParseTrackingStatus(value string) (TrackingStatus, bool) {
	for _, s := range TrackingStatuses() {
		if string(s) == value {
			return s, true
		}
	}
	return "", false
}

// Label is the status in words ("Out for delivery", "خرجت للتسليم").
func (s TrackingStatus) Label(locale Locale) string {
	return Translate(locale, "tracking."+string(s))
}

// NeedsAttention reports whether an admin should look: a failed attempt, a hold, the parcel going
// back, broken, called off, gone, or a code we don't map.
func (s TrackingStatus) NeedsAttention() bool {
	switch s {
	case StatusCreated, StatusPickedUp, StatusInTransit, StatusOutForDelivery, StatusDelivered:
		return false
	}
	return true
}

// IsShownToShopper reports what the shopper may see under "Shipped": the courier's own progress
// only. A parcel coming back, broken, lost or on an unmapped code is for support to explain.
func (s TrackingStatus) IsShownToShopper() bool {
	switch s {
	case StatusPickedUp, StatusInTransit, StatusOutForDelivery, StatusDeliveryFailed, StatusOnHold:
		return true
	}
	return false
}

// IsTerminal reports whether nothing after this status changes the shipment.
func (s TrackingStatus) IsTerminal() bool {
	switch s {
	case StatusDelivered, StatusReturned, StatusCancelled, StatusLost:
		return true
	}
	return false
}

// Rank is the status's position on the happy path (created 0 … delivered 4); ok is false off it.
// Only happy-path updates are compared for staleness.
func (s TrackingStatus) Rank() (rank int, ok bool) {
	switch s {
	case StatusCreated:
		return 0, true
	case StatusPickedUp:
		return 1, true
	case StatusInTransit:
		return 2, true
	case StatusOutForDelivery:
		return 3, true
	case StatusDelivered:
		return 4, true
	}
	return 0, false
}

// PickupStatus is where a courier's visit to your location stands ([PickupScheduler]).
type PickupStatus string

// The pickup statuses.
const (
	// PickupRequested: asked for, the courier hasn't come yet (the carrier may have routed it).
	PickupRequested PickupStatus = "requested"
	// PickupPickedUp: the courier came and took the parcels.
	PickupPickedUp PickupStatus = "picked_up"
	// PickupCancelled: called off, at the carrier or by us.
	PickupCancelled PickupStatus = "cancelled"
	// PickupMissed: its day passed and the courier never came.
	PickupMissed PickupStatus = "missed"
)

// Label is the pickup status in words.
func (s PickupStatus) Label(locale Locale) string {
	return Translate(locale, "pickup_status."+string(s))
}

// IsOpen reports whether the visit is still to happen: parcels booked for its day ride on it.
func (s PickupStatus) IsOpen() bool { return s == PickupRequested }

// ParcelSize is a parcel's size class as carriers price it (Bosta's contract: small and medium
// free, then large, XL, white bag and bulky with a fee each). An order's parcel takes its largest
// product's class ([LargestSize]).
type ParcelSize string

// The parcel sizes, smallest first.
const (
	SizeSmall    ParcelSize = "small"
	SizeMedium   ParcelSize = "medium"
	SizeLarge    ParcelSize = "large"
	SizeXL       ParcelSize = "xl"
	SizeWhiteBag ParcelSize = "white_bag"
	SizeBulky    ParcelSize = "bulky"
)

// ParcelSizes lists every size, smallest first.
func ParcelSizes() []ParcelSize {
	return []ParcelSize{SizeSmall, SizeMedium, SizeLarge, SizeXL, SizeWhiteBag, SizeBulky}
}

// Label is the size in words.
func (s ParcelSize) Label(locale Locale) string { return Translate(locale, "sizes."+string(s)) }

// Rank is the size's position in [ParcelSizes]: bigger is later; -1 for an unknown size.
func (s ParcelSize) Rank() int {
	for i, size := range ParcelSizes() {
		if size == s {
			return i
		}
	}
	return -1
}

// LargestSize is the biggest of the given sizes (empty ones skipped); ok is false when none is set.
func LargestSize(sizes ...ParcelSize) (largest ParcelSize, ok bool) {
	for _, size := range sizes {
		if size == "" || size.Rank() < 0 {
			continue
		}
		if !ok || size.Rank() > largest.Rank() {
			largest, ok = size, true
		}
	}
	return largest, ok
}

// ShipmentKind is what a carrier is being paid to do, because each contract prices them
// differently: a delivery, a parcel coming back undelivered (RTO), an exchange, or collecting a
// return from the customer. The zero value means [KindForward].
type ShipmentKind string

// The shipment kinds.
const (
	KindForward      ShipmentKind = "forward"
	KindRto          ShipmentKind = "rto"
	KindExchange     ShipmentKind = "exchange"
	KindReturnPickup ShipmentKind = "return_pickup"
)

// Label is the kind in words.
func (k ShipmentKind) Label(locale Locale) string {
	return Translate(locale, "kinds."+string(k.orForward()))
}

func (k ShipmentKind) orForward() ShipmentKind {
	if k == "" {
		return KindForward
	}
	return k
}
