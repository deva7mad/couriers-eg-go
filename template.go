package couriers

import (
	"encoding/json"
	"regexp"
	"strconv"
)

var (
	wholePlaceholder = regexp.MustCompile(`^\{([\w.]+)\}$`)
	placeholder      = regexp.MustCompile(`\{([\w.]+)\}`)
)

// FillTemplate fills a config-only carrier's request template from a context: "{receiverName}",
// "{sender.phone}", "{cashOnDelivery}" (major units, a number), "{cashOnDelivery.minor}",
// "{trackingNumber}"…
//
// A string that is exactly one placeholder keeps the value's type (a number stays a number, nil
// drops the key); placeholders inside longer text are interpolated. Maps and lists are filled
// recursively.
func FillTemplate(template map[string]any, context map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range template {
		if filled := fillValue(value, context); filled != nil {
			out[key] = filled
		}
	}
	return out
}

func fillValue(value any, context map[string]any) any {
	switch v := value.(type) {
	case map[string]any:
		return FillTemplate(v, context)
	case []any:
		out := []any{}
		for _, item := range v {
			if filled := fillValue(item, context); filled != nil {
				out = append(out, filled)
			}
		}
		return out
	case string:
		return TemplateValue(v, context)
	}
	return value
}

// TemplateValue fills one template string (see [FillTemplate]).
func TemplateValue(template string, context map[string]any) any {
	if m := wholePlaceholder.FindStringSubmatch(template); m != nil {
		return templateLookup(context, m[1])
	}
	return placeholder.ReplaceAllStringFunc(template, func(match string) string {
		value := templateLookup(context, match[1:len(match)-1])
		switch v := value.(type) {
		case bool:
			return strconv.FormatBool(v)
		case nil:
			return ""
		}
		if isScalar(value) {
			return str(value)
		}
		return ""
	})
}

// TemplatePath fills a path template, every placeholder URL-encoded (PHP's rawurlencode).
func TemplatePath(template string, context map[string]any) string {
	return placeholder.ReplaceAllStringFunc(template, func(match string) string {
		value := templateLookup(context, match[1:len(match)-1])
		if b, ok := value.(bool); ok {
			if b {
				return "1"
			}
			return ""
		}
		return rawURLEncode(str(value))
	})
}

func templateLookup(context map[string]any, path string) any {
	if value, ok := context[path]; ok {
		return value
	}
	return dig(context, path)
}

// shipmentContext is the values a booking template can name: the request's fields under the PHP
// package's names (Money as major units, ".minor" and ".currency" beside it), empty optional
// fields as nil so an exact placeholder drops its key.
func shipmentContext(r ShipmentRequest) map[string]any {
	ctx := map[string]any{
		"reference":           r.Reference,
		"receiverName":        r.ReceiverName,
		"receiverPhone":       r.ReceiverPhone,
		"receiverSecondPhone": orNil(r.ReceiverSecondPhone),
		"receiverEmail":       orNil(r.ReceiverEmail),
		"addressLine":         r.AddressLine,
		"building":            orNil(r.Building),
		"floor":               orNil(r.Floor),
		"apartment":           orNil(r.Apartment),
		"area":                orNil(r.Area),
		"city":                r.City,
		"governorate":         orNil(r.Governorate),
		"latitude":            nil,
		"longitude":           nil,
		"description":         r.Description,
		"pieces":              json.Number(strconv.Itoa(r.Pieces)),
		"fragile":             r.Fragile,
		"insure":              r.Insure,
		"waybillNote":         r.WaybillNote,
		"locality":            orNil(r.Locality),
		"weightGrams":         nil,
		"allowOpen":           r.AllowOpen,
		"courier":             orNil(r.Courier),
	}
	if r.Latitude != nil {
		ctx["latitude"] = *r.Latitude
	}
	if r.Longitude != nil {
		ctx["longitude"] = *r.Longitude
	}
	if r.WeightGrams > 0 {
		ctx["weightGrams"] = json.Number(strconv.Itoa(r.WeightGrams))
	}
	photos := make([]any, 0, len(r.PhotoURLs))
	for _, u := range r.PhotoURLs {
		photos = append(photos, u)
	}
	ctx["photoUrls"] = photos
	addMoney(ctx, "cashOnDelivery", r.CashOnDelivery)
	addMoney(ctx, "declaredValue", r.DeclaredValue)
	return ctx
}

func addMoney(ctx map[string]any, key string, m Money) {
	ctx[key] = m.major()
	ctx[key+".minor"] = json.Number(strconv.FormatInt(m.Minor, 10))
	currency := m.Currency
	if currency == "" {
		currency = DefaultCurrency
	}
	ctx[key+".currency"] = currency
}
