package couriers

// CarrierID names a carrier: one of the built-in ones below, a carrier registered with
// [Client.Extend], or a config-only carrier. It is the key under [Config.Carriers] and the
// {carrier} in the webhook URL.
type CarrierID string

// The carriers this package ships an adapter for.
//
// SideUp and Fincart are aggregators: one adapter books several couriers, so with them the
// courier is a parameter ([ShipmentRequest.Courier], [CarrierID.Couriers]) rather than another
// adapter.
const (
	Bosta   CarrierID = "bosta"
	Jnt     CarrierID = "jnt"
	SideUp  CarrierID = "sideup"
	Fincart CarrierID = "fincart"
)

// BuiltInCarriers lists the carriers with an adapter in this package, in a stable order.
func BuiltInCarriers() []CarrierID {
	return []CarrierID{Bosta, Jnt, SideUp, Fincart}
}

// IsBuiltIn reports whether the package ships an adapter for this carrier.
func (c CarrierID) IsBuiltIn() bool {
	switch c {
	case Bosta, Jnt, SideUp, Fincart:
		return true
	}
	return false
}

// Label is the carrier's display name ("J&T Express", "بوسطة"); a carrier the package doesn't
// know reads as its id.
func (c CarrierID) Label(locale Locale) string {
	key := "carriers." + string(c)
	if text := Translate(locale, key); text != key {
		return text
	}
	return string(c)
}

// Couriers lists the couriers behind an aggregator (labels under "couriers.*"); it is empty for a
// direct carrier. Only SideUp names a fixed list: Fincart picks its courier itself.
func (c CarrierID) Couriers() []string {
	if c == SideUp {
		return []string{"pdc", "jnt", "fedex", "aramex", "mylerz", "smsa"}
	}
	return nil
}

// LabelWith is "SideUp · PDC" for a courier behind an aggregator, or just the carrier's label.
func (c CarrierID) LabelWith(courier string, locale Locale) string {
	for _, known := range c.Couriers() {
		if known == courier && courier != "" {
			return c.Label(locale) + " · " + Translate(locale, "couriers."+courier)
		}
	}
	return c.Label(locale)
}
