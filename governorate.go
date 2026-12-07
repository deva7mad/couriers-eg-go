package couriers

import "strings"

// Governorate is one of Egypt's 27 governorates: what rate cards zone by.
type Governorate string

// Egypt's 27 governorates.
const (
	Cairo        Governorate = "cairo"
	Giza         Governorate = "giza"
	Alexandria   Governorate = "alexandria"
	Qalyubia     Governorate = "qalyubia"
	Sharqia      Governorate = "sharqia"
	Dakahlia     Governorate = "dakahlia"
	Gharbia      Governorate = "gharbia"
	Monufia      Governorate = "monufia"
	Beheira      Governorate = "beheira"
	KafrElSheikh Governorate = "kafr_el_sheikh"
	Damietta     Governorate = "damietta"
	PortSaid     Governorate = "port_said"
	Ismailia     Governorate = "ismailia"
	Suez         Governorate = "suez"
	NorthSinai   Governorate = "north_sinai"
	SouthSinai   Governorate = "south_sinai"
	RedSea       Governorate = "red_sea"
	Matrouh      Governorate = "matrouh"
	Faiyum       Governorate = "faiyum"
	BeniSuef     Governorate = "beni_suef"
	Minya        Governorate = "minya"
	Asyut        Governorate = "asyut"
	Sohag        Governorate = "sohag"
	Qena         Governorate = "qena"
	Luxor        Governorate = "luxor"
	Aswan        Governorate = "aswan"
	NewValley    Governorate = "new_valley"
)

// Governorates lists all 27, in the PHP package's order.
func Governorates() []Governorate {
	return []Governorate{
		Cairo, Giza, Alexandria, Qalyubia, Sharqia, Dakahlia, Gharbia, Monufia, Beheira, KafrElSheikh,
		Damietta, PortSaid, Ismailia, Suez, NorthSinai, SouthSinai, RedSea, Matrouh, Faiyum, BeniSuef,
		Minya, Asyut, Sohag, Qena, Luxor, Aswan, NewValley,
	}
}

// ParseGovernorate reads a governorate by its value ("kafr_el_sheikh").
func ParseGovernorate(value string) (Governorate, bool) {
	for _, g := range Governorates() {
		if string(g) == value {
			return g, true
		}
	}
	return "", false
}

// Label is the governorate's name ("Cairo", "القاهرة").
func (g Governorate) Label(locale Locale) string {
	return Translate(locale, "governorates."+string(g))
}

// GovernorateFromCity finds the governorate a free-text city names in either language
// ("Cairo", "القاهرة").
func GovernorateFromCity(city string) (Governorate, bool) {
	city = strings.ToLower(strings.TrimSpace(city))
	if city == "" {
		return "", false
	}
	for _, g := range Governorates() {
		if city == strings.ToLower(g.Label(English)) || city == g.Label(Arabic) {
			return g, true
		}
	}
	return "", false
}
