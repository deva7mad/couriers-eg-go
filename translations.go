package couriers

// Locale picks the language of a label: English or Arabic.
type Locale string

// The languages every label ships in.
const (
	English Locale = "en"
	Arabic  Locale = "ar"
)

// translations holds every label the package can display, per locale, keyed "group.key" as in
// the PHP package's lang/{en,ar}/couriers.php and governorates.php.
var translations = map[Locale]map[string]string{
	English: {
		"carriers.bosta":   "Bosta",
		"carriers.jnt":     "J&T Express",
		"carriers.sideup":  "SideUp",
		"carriers.fincart": "Fincart",

		"couriers.pdc":    "PDC",
		"couriers.jnt":    "J&T",
		"couriers.fedex":  "FedEx",
		"couriers.aramex": "Aramex",
		"couriers.mylerz": "Mylerz",
		"couriers.smsa":   "SMSA",

		"sizes.small":     "Small",
		"sizes.medium":    "Medium",
		"sizes.large":     "Large",
		"sizes.xl":        "Extra large",
		"sizes.white_bag": "White bag",
		"sizes.bulky":     "Bulky",

		"kinds.forward":       "Delivery",
		"kinds.rto":           "Returned undelivered (RTO)",
		"kinds.exchange":      "Exchange",
		"kinds.return_pickup": "Customer return pickup",

		"tracking.created":          "Waiting for the courier",
		"tracking.picked_up":        "With the courier",
		"tracking.in_transit":       "In transit",
		"tracking.out_for_delivery": "Out for delivery",
		"tracking.delivery_failed":  "Delivery attempt failed",
		"tracking.on_hold":          "On hold at the carrier",
		"tracking.delivered":        "Delivered",
		"tracking.returning":        "Coming back to us",
		"tracking.returned":         "Returned to us",
		"tracking.damaged":          "Reported damaged",
		"tracking.cancelled":        "Cancelled at the carrier",
		"tracking.lost":             "Lost",
		"tracking.unknown":          "Unrecognised carrier status",

		"pickup_status.requested": "Booked",
		"pickup_status.picked_up": "Picked up",
		"pickup_status.cancelled": "cancelled",
		"pickup_status.missed":    "missed (the courier didn’t come)",

		"errors.carrier_unavailable":     "The carrier didn’t answer. We keep retrying.",
		"errors.carrier_refused":         "The carrier refused the booking.",
		"errors.carrier_not_configured":  "This carrier isn’t set up for this environment yet.",
		"errors.carrier_not_implemented": "This carrier isn’t connected yet.",
		"errors.carrier_error":           "The carrier returned an error.",
		"errors.carrier_by_hand":         "This courier is booked by hand: there is no API to call.",
		"errors.no_carrier_available":    "No carrier could take the parcel.",

		"quote_reasons.not_served":     "Doesn’t deliver there",
		"quote_reasons.over_weight":    "Too heavy for the contract",
		"quote_reasons.no_price":       "No price list",
		"quote_reasons.price_failed":   "Couldn’t get a price",
		"quote_reasons.cod_over_limit": "Cash to collect is above its limit",

		"governorates.cairo":          "Cairo",
		"governorates.giza":           "Giza",
		"governorates.alexandria":     "Alexandria",
		"governorates.qalyubia":       "Qalyubia",
		"governorates.sharqia":        "Sharqia",
		"governorates.dakahlia":       "Dakahlia",
		"governorates.gharbia":        "Gharbia",
		"governorates.monufia":        "Monufia",
		"governorates.beheira":        "Beheira",
		"governorates.kafr_el_sheikh": "Kafr El Sheikh",
		"governorates.damietta":       "Damietta",
		"governorates.port_said":      "Port Said",
		"governorates.ismailia":       "Ismailia",
		"governorates.suez":           "Suez",
		"governorates.north_sinai":    "North Sinai",
		"governorates.south_sinai":    "South Sinai",
		"governorates.red_sea":        "Red Sea",
		"governorates.matrouh":        "Matrouh",
		"governorates.faiyum":         "Faiyum",
		"governorates.beni_suef":      "Beni Suef",
		"governorates.minya":          "Minya",
		"governorates.asyut":          "Asyut",
		"governorates.sohag":          "Sohag",
		"governorates.qena":           "Qena",
		"governorates.luxor":          "Luxor",
		"governorates.aswan":          "Aswan",
		"governorates.new_valley":     "New Valley",
	},
	Arabic: {
		"carriers.bosta":   "بوسطة",
		"carriers.jnt":     "جي آند تي إكسبريس",
		"carriers.sideup":  "سايد أب",
		"carriers.fincart": "فين كارت",

		"couriers.pdc":    "PDC",
		"couriers.jnt":    "جي آند تي",
		"couriers.fedex":  "فيديكس",
		"couriers.aramex": "أرامكس",
		"couriers.mylerz": "مايلرز",
		"couriers.smsa":   "سمسا",

		"sizes.small":     "صغير",
		"sizes.medium":    "متوسط",
		"sizes.large":     "كبير",
		"sizes.xl":        "كبير جدًا",
		"sizes.white_bag": "كيس أبيض",
		"sizes.bulky":     "ضخم",

		"kinds.forward":       "توصيل",
		"kinds.rto":           "مرتجع لم يُسلَّم (RTO)",
		"kinds.exchange":      "استبدال",
		"kinds.return_pickup": "استلام مرتجع من العميل",

		"tracking.created":          "في انتظار المندوب",
		"tracking.picked_up":        "مع المندوب",
		"tracking.in_transit":       "في الطريق",
		"tracking.out_for_delivery": "خرجت للتسليم",
		"tracking.delivery_failed":  "فشلت محاولة التسليم",
		"tracking.on_hold":          "معلّقة لدى شركة الشحن",
		"tracking.delivered":        "تم التسليم",
		"tracking.returning":        "في طريق العودة إلينا",
		"tracking.returned":         "عادت إلينا",
		"tracking.damaged":          "أُبلغ عن تلفها",
		"tracking.cancelled":        "أُلغيت لدى شركة الشحن",
		"tracking.lost":             "مفقودة",
		"tracking.unknown":          "حالة غير معروفة من شركة الشحن",

		"pickup_status.requested": "محجوز",
		"pickup_status.picked_up": "تم الاستلام",
		"pickup_status.cancelled": "أُلغي",
		"pickup_status.missed":    "فات موعده (لم يحضر المندوب)",

		"errors.carrier_unavailable":     "لم تستجب شركة الشحن. نواصل المحاولة.",
		"errors.carrier_refused":         "رفضت شركة الشحن الحجز.",
		"errors.carrier_not_configured":  "شركة الشحن هذه غير مُعدّة لهذه البيئة بعد.",
		"errors.carrier_not_implemented": "شركة الشحن هذه غير مربوطة بعد.",
		"errors.carrier_error":           "أعادت شركة الشحن خطأ.",
		"errors.carrier_by_hand":         "شركة الشحن هذه تُحجز يدويًا: لا توجد واجهة لاستدعائها.",
		"errors.no_carrier_available":    "لا توجد شركة شحن تستطيع أخذ الشحنة.",

		"quote_reasons.not_served":     "لا توصّل إلى هناك",
		"quote_reasons.over_weight":    "أثقل مما يغطيه العقد",
		"quote_reasons.no_price":       "لا توجد قائمة أسعار",
		"quote_reasons.price_failed":   "تعذّر الحصول على السعر",
		"quote_reasons.cod_over_limit": "المبلغ المطلوب تحصيله يتجاوز حدّها",

		"governorates.cairo":          "القاهرة",
		"governorates.giza":           "الجيزة",
		"governorates.alexandria":     "الإسكندرية",
		"governorates.qalyubia":       "القليوبية",
		"governorates.sharqia":        "الشرقية",
		"governorates.dakahlia":       "الدقهلية",
		"governorates.gharbia":        "الغربية",
		"governorates.monufia":        "المنوفية",
		"governorates.beheira":        "البحيرة",
		"governorates.kafr_el_sheikh": "كفر الشيخ",
		"governorates.damietta":       "دمياط",
		"governorates.port_said":      "بورسعيد",
		"governorates.ismailia":       "الإسماعيلية",
		"governorates.suez":           "السويس",
		"governorates.north_sinai":    "شمال سيناء",
		"governorates.south_sinai":    "جنوب سيناء",
		"governorates.red_sea":        "البحر الأحمر",
		"governorates.matrouh":        "مطروح",
		"governorates.faiyum":         "الفيوم",
		"governorates.beni_suef":      "بني سويف",
		"governorates.minya":          "المنيا",
		"governorates.asyut":          "أسيوط",
		"governorates.sohag":          "سوهاج",
		"governorates.qena":           "قنا",
		"governorates.luxor":          "الأقصر",
		"governorates.aswan":          "أسوان",
		"governorates.new_valley":     "الوادي الجديد",
	},
}

// Translate returns the label for a key such as "tracking.delivered" or "errors.carrier_refused"
// in the given locale, falling back to English, then to the key itself (as Laravel's __() does).
func Translate(locale Locale, key string) string {
	if text, ok := translations[locale][key]; ok {
		return text
	}
	if text, ok := translations[English][key]; ok {
		return text
	}
	return key
}

// QuoteReasonLabel is the label for an unavailable quote's Reason ("not_served", "over_weight"…).
func QuoteReasonLabel(reason string, locale Locale) string {
	return Translate(locale, "quote_reasons."+reason)
}
