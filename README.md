<p align="center">
  <img src="art/banner.svg?v=1" alt="Couriers EG for Go: every courier that delivers in Egypt, behind one interface" width="100%">
</p>

<p align="center">
  <a href="https://pkg.go.dev/github.com/deva7mad/couriers-eg-go"><img src="https://pkg.go.dev/badge/github.com/deva7mad/couriers-eg-go.svg" alt="Go reference"></a>
  <img src="https://img.shields.io/badge/go-1.22%2B-00add8?style=flat-square" alt="Go 1.22+">
  <a href="https://github.com/deva7mad/couriers-eg-go/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/deva7mad/couriers-eg-go/ci.yml?branch=main&style=flat-square&label=tests" alt="Tests"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-0b7a4b?style=flat-square" alt="License MIT"></a>
</p>

<p align="center">
  <b>Book, label, track and cancel parcels with Egypt's couriers through one Go API,</b><br>
  let the router pick the cheapest one that can deliver, and add any other courier from configuration alone.
</p>

<p align="center">
  <a href="#-quick-start">Quick start</a> ·
  <a href="#-smart-routing">Smart routing</a> ·
  <a href="#-config-only-carriers">Config-only carriers</a> ·
  <a href="#-status-learning">Status learning</a> ·
  <a href="#-carriers">Carriers</a> ·
  <a href="#-extending">Extending</a> ·
  <a href="#-questions-and-ideas">Questions</a>
</p>

---

## ✨ Highlights

<table>
  <tr>
    <td width="33%" valign="top">
      <h3>🧭 Smart routing</h3>
      Quotes every carrier, skips the ones that can't take the parcel, books the cheapest, and falls back to the next one when a booking fails. A carrier that just went down sits out a cooldown.
    </td>
    <td width="33%" valign="top">
      <h3>🧩 Config-only carriers</h3>
      A small courier with a few JSON endpoints? Describe its endpoints, auth, status words and webhook in configuration. It works like a built-in carrier, with no Go to write.
    </td>
    <td width="33%" valign="top">
      <h3>🧠 Status learning</h3>
      Status codes nobody mapped are recorded with a suggested mapping read from the carrier's own words, in English or Arabic. You confirm it with one override line.
    </td>
  </tr>
  <tr>
    <td valign="top">
      <h3>💰 Real rate cards</h3>
      Quotes from your contract, priced in piastres down to every fee and VAT line. Zones by governorate <i>and</i> by town, however it was typed: "El Obour City" and "مدينة العبور" match.
    </td>
    <td valign="top">
      <h3>🔏 Signed webhooks</h3>
      Each carrier's signature or secret is checked before anything is parsed, then every update reaches your callback with an idempotency key. A ready-made <code>net/http</code> handler, no framework.
    </td>
    <td valign="top">
      <h3>🛡️ Safe by default</h3>
      Production APIs are called only when your app says it is in production. Every call is logged with keys, passwords, names, phones and addresses redacted. Safe for concurrent use.
    </td>
  </tr>
</table>

Every carrier status maps through an explicit table onto one `TrackingStatus`. Codes a carrier's docs don't list become `unknown`; they're never guessed. Labels ship in English and Arabic. Standard library only.

## 🚀 Quick start

```bash
go get github.com/deva7mad/couriers-eg-go
```

Each carrier has a `sandbox` and a `production` set of keys; `<CARRIER>_MODE` picks one, and production is used only when `Config.Production` is true.

```dotenv
BOSTA_MODE=production
BOSTA_PRODUCTION_API_KEY=...
BOSTA_SANDBOX_API_KEY=...
```

```go
client := couriers.New(couriers.Config{
	Production: os.Getenv("APP_ENV") == "production", // production APIs only in production
	Sender:     couriers.Sender{Name: "My Shop", Phone: "01000000000"},
	Carriers: map[couriers.CarrierID]couriers.CarrierConfig{
		// BOSTA_MODE, BOSTA_SANDBOX_API_KEY, BOSTA_PRODUCTION_API_KEY…
		couriers.Bosta: couriers.EnvCarrier("BOSTA", "api_key", "business_location_id"),
		// a courier described in configuration alone
		"acme": acmeCarrier(),
	},
	RateCards: map[couriers.CarrierID]couriers.RateCard{"acme": acmeRateCard()},
})
```

Book a parcel:

```go
bosta, err := client.Carrier(couriers.Bosta)

booked, err := bosta.CreateShipment(ctx, couriers.ShipmentRequest{
	Reference:      "ORD-1001",
	ReceiverName:   "Layla Hassan",
	ReceiverPhone:  "01012345678",
	AddressLine:    "12 Nile St",
	Building:       "4",
	Floor:          "2",
	Apartment:      "8",
	Area:           "Zamalek",
	City:           "Cairo",
	Governorate:    "cairo",
	Description:    "2 × Vase",
	Pieces:         1,
	CashOnDelivery: couriers.EGP(47500), // EGP 475.00: money is always in piastres
	DeclaredValue:  couriers.EGP(40000),
	Fragile:        true,
	WaybillNote:    "FRAGILE - HANDLE WITH CARE",
})

label, _ := bosta.Label(ctx, booked.TrackingNumber, booked.ExternalID)  // PDF bytes or a link
update, _ := bosta.Track(ctx, booked.TrackingNumber, booked.ExternalID) // update.Status is a TrackingStatus
err = bosta.Cancel(ctx, booked.TrackingNumber, booked.ExternalID)
```

> [!TIP]
> Every operation fails only with a `*couriers.CarrierError` (or your context's own error when you cancel). `ce.Transient` tells you whether retrying can help (the carrier was down, timed out or rate-limited you), and `ce.Label(couriers.Arabic)` gives an admin-ready message in English or Arabic.
>
> ```go
> if ce, ok := couriers.AsCarrierError(err); ok {
> 	if ce.Transient {
> 		return fmt.Errorf("retry later: %w", err) // the carrier was down, timed out or rate-limited you
> 	}
> 	return fmt.Errorf("%s: %w", ce.Label(couriers.Arabic), err) // an admin-ready message
> }
> ```

The full program is [`examples/quickstart`](examples/quickstart/main.go): `go run ./examples/quickstart`.

## 🧭 Smart routing

Let the router choose:

```go
booking, err := client.Router("bosta", "sideup", "jnt").Book(ctx, parcel, request)

booking.Carrier()  // "sideup"
booking.Courier()  // "pdc": aggregators compete courier by courier
booking.Booked     // the BookedShipment
booking.Failures   // who failed before it, and why
```

```mermaid
flowchart LR
    A[Parcel] --> B[Quote every carrier]
    B --> C{Can it take<br/>the parcel?}
    C -- not served · over weight<br/>no price · cooling down --> X[Ruled out]
    C -- yes --> D[Rank: cheapest first]
    D --> E[Book with the best]
    E -- CarrierError --> F[Next carrier]
    F --> E
    E -- booked --> G[RoutedBooking]
    F -- nobody left --> H[NoCarrierAvailableError]
```

- **Ruled out:** a rate card that says `not_served`, `over_weight` or `no_price`, your own `Only()` filter, or a carrier that failed transiently in the last 300 seconds (`RoutingConfig.Cooldown`). If every carrier is cooling down, they're tried anyway.
- **Ranked:** `couriers.Cheapest` (the default), `couriers.Priority` (your order), or your own score with `RankBy()`.
- **Gave up:** `*couriers.NoCarrierAvailableError` lists each carrier's reason and is `Transient` when an outage was involved, so a queued job can retry later.

```go
// no UPS for cash on delivery; show the ranking on an admin screen without booking
candidates, _ := client.Router().
	Only(func(c couriers.Candidate, p couriers.Parcel) bool {
		return !(c.Carrier == "ups" && p.CashOnDelivery.Minor > 0)
	}).
	Candidates(ctx, parcel)

// prefer Bosta unless another carrier is at least EGP 15 cheaper
preferBosta := client.Router().RankBy(func(c couriers.Candidate, _ couriers.Parcel) (float64, bool) {
	total, ok := c.Total()
	if !ok {
		return 0, false
	}
	if c.Carrier == couriers.Bosta {
		return float64(total.Minor), true
	}
	return float64(total.Minor + 1500), true
})
```

Cooldowns live in `Config.Cache` (in memory by default); back it with Redis or a table to share them between processes.

## 🧩 Config-only carriers

Give a courier `Driver: "config"` and describe its API. The shape is the PHP package's, so the same JSON loads into a `couriers.CarrierConfig`:

<details>
<summary><b>Full example: a courier with four endpoints and a signed webhook</b></summary>

```go
func acmeCarrier() couriers.CarrierConfig {
	return couriers.CarrierConfig{
		Driver:     "config",
		Mode:       couriers.Environment(os.Getenv("ACME_MODE")),
		Sandbox:    couriers.Settings{"base_url": "https://sandbox.acme.eg/api"},
		Production: couriers.Settings{"base_url": "https://api.acme.eg/api"},
		Shared: couriers.Settings{
			"auth": couriers.ConfigAuth{Type: "bearer", Token: os.Getenv("ACME_TOKEN")}, // none | bearer | header | basic | query
			"endpoints": map[string]couriers.ConfigEndpoint{
				"create": {
					Method: "POST", Path: "orders",
					Body: map[string]any{
						"ref": "{reference}", "name": "{receiverName}", "phone": "{receiverPhone}",
						"address": "{addressLine}, {area}, {city}", "cod": "{cashOnDelivery}",
						"pickup_phone": "{sender.phone}",
					},
					TrackingNumber: "data.awb", ExternalID: "data.id", // dot paths into the answer
				},
				"label":  {Method: "GET", Path: "orders/{externalId}/label", Type: "pdf"}, // pdf | url | base64
				"track":  {Method: "GET", Path: "track/{trackingNumber}", Status: "data.status", OccurredAt: "data.at"},
				"cancel": {Method: "POST", Path: "orders/{externalId}/cancel"},
			},
			"statuses": map[string]string{"NEW": "created", "With Courier": "picked_up", "DELIVERED": "delivered"},
			"webhook": couriers.ConfigWebhook{
				Secret: os.Getenv("ACME_WEBHOOK_SECRET"), Header: "X-Signature",
				Scheme: "hmac_sha256", // secret | hmac_sha256 | hmac_sha256_base64
				Items:  "events", TrackingNumber: "awb", Status: "state", EventID: "id",
			},
		},
	}
}
```

The same carrier as JSON (`json.Unmarshal` into a `couriers.CarrierConfig`): `{"driver": "config", "mode": "sandbox", "sandbox": {"base_url": "…"}, "auth": {"type": "bearer", "token": "…"}, "endpoints": {"create": {"method": "POST", "path": "orders", "body": {…}, "tracking_number": "data.awb"}}, "statuses": {…}, "webhook": {…}}`.

</details>

- **Templates:** every booking field is a placeholder (`{floor}`, `{weightGrams}`, `{cashOnDelivery.minor}`…), as are `{sender.*}`, `{trackingNumber}` and `{externalId}`. A value that is exactly one placeholder keeps its type, and an empty value drops the key.
- **Same guarantees as built-in carriers:** logged and scrubbed calls, 4xx answers become refusals, and the sandbox rules apply.
- **Missing operations** fail with `couriers.CodeNotImplemented`.

## 💰 Rate cards

Bosta, J&T and SideUp have their own contract arithmetic. Any other carrier can use the common Egyptian contract shape:

```go
func acmeRateCard() couriers.RateCard {
	return couriers.RateCard{
		Type:  "zone",
		Rates: map[string]any{"1": 60, "2": 80}, // or per kind: {"forward": {...}, "rto": {...}}
		Fees: map[string]float64{"free_kg": 1, "extra_kg_fee": 5, "cod_fixed": 5, "cod_free_up_to": 1000,
			"cod_percent": 1, "insurance_percent": 1, "vat_percent": 14},
		Zones:     map[couriers.Governorate]string{"cairo": "1", "giza": "1", "damietta": "2", "north_sinai": ""}, // "" = not served
		CityZones: []couriers.CityZone{{Zone: "2", Names: []string{"Obour", "العبور"}}},                           // towns priced apart
	}
}
```

```go
quotes, _ := acme.Quote(ctx, couriers.Parcel{
	Governorate: couriers.Qalyubia,
	Localities:  []string{"مدينة العبور"},
	WeightGrams: 1500, WeightKnown: true,
	Size: couriers.SizeMedium, SizeKnown: true,
	DeclaredValue:  couriers.EGP(40000),
	CashOnDelivery: couriers.EGP(47500),
	Insure:         true,
})

total, _ := quotes[0].Total()
fmt.Println(total.Format(couriers.English)) // "EGP 107.16"
fmt.Println(quotes[0].Lines)                // [{shipping 8000} {weight 500} {cod 500} {insurance 400} {vat 1316}] (piastres)
```

A quote that can't be priced has `Available == false` and a `Reason`: `not_served`, `over_weight`, `no_price` or `cod_over_limit`. The full shape of the three contract cards is in [`testdata/rate_cards.json`](testdata/rate_cards.json) (made-up prices); the tests price it to the same piastres as the PHP package.

## 🧠 Status learning

Real carriers send codes nobody documented. Instead of silently showing `unknown` forever, the package:

1. **remembers each unknown code**, with how often and when it was seen and the carrier's own words;
2. **calls `Config.OnUnknownStatus`** the first time, so you can alert someone;
3. **suggests a mapping** from those words: "Out For Delivery", "Lost In Hub", "مرتجع", "تم التسليم"…

```console
$ go run ./examples/statuses

CARRIER  CODE                    SEEN  LAST SEEN             CARRIER SAYS                                  SUGGESTION
bosta    99                      1     2026-12-07T23:22:32Z  Returning to shipper after 3 failed attempts  returning
fincart  processing:lost in hub  1     2026-12-07T23:22:32Z                                                lost

Check the suggestions, then add to Config.StatusOverrides:
	"bosta": {
		"99": "returning",
	},
	"fincart": {
		"processing:lost in hub": "lost",
	},
```

`client.Statuses().Unknown(ctx, carrier)` lists them and `couriers.OverridesSnippet(rows)` prints the lines; [`examples/statuses`](examples/statuses/main.go) is the whole command. Overrides are checked before any adapter's own table, so they can also correct a mapping. Suggestions are never applied automatically.

## 📦 Tracking and webhooks

A parcel's typical journey through `TrackingStatus`:

```mermaid
stateDiagram-v2
    direction LR
    [*] --> created
    created --> picked_up
    picked_up --> in_transit
    in_transit --> out_for_delivery
    out_for_delivery --> delivered
    out_for_delivery --> delivery_failed
    delivery_failed --> out_for_delivery
    in_transit --> on_hold
    delivery_failed --> returning
    returning --> returned
    delivered --> [*]
    returned --> [*]
```

Also `damaged`, `cancelled`, `lost` and `unknown`. Helpers: `IsTerminal()`, `NeedsAttention()`, `Rank()` (to ignore stale replays), `IsShownToShopper()`, `Label()`.

Mount the handler and point the carrier at `https://your-app.com/webhooks/couriers/{carrier}`:

```go
mux := http.NewServeMux()
mux.Handle("POST /webhooks/couriers/{carrier}", client.WebhookHandler(
	func(ctx context.Context, event couriers.WebhookEvent) error {
		// event.Carrier, event.Update.TrackingNumber, .Status, .OccurredAt
		// carriers retry pushes: apply each event.Update.EventKey once
		return nil
	}))
```

A push with a wrong signature or secret gets a `401` before anything is parsed; an error from your callback answers `500` so the carrier pushes again. Not on `net/http`? `client.HandleWebhook(ctx, carrier, couriers.WebhookRequest{Method, Header, Body}, onUpdate)` returns the status and JSON body to answer with. Carriers without webhooks are polled with `Track()`.

## 🚚 Carriers

<table>
<thead>
<tr><th align="left">Carrier</th><th>Book</th><th>Label</th><th>Track</th><th>Cancel</th><th>Webhook</th><th>Return pickup</th><th>Quote</th></tr>
</thead>
<tbody>
<tr><td colspan="8"><b>Egypt &amp; region</b></td></tr>
<tr><td>Bosta <sup>pickups</sup></td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">contract</td></tr>
<tr><td>J&amp;T Express</td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">➖</td><td align="center">contract</td></tr>
<tr><td>SideUp <sup>aggregator</sup></td><td align="center">✅</td><td align="center">✅ HTML</td><td align="center">✅</td><td align="center">✅</td><td align="center">➖</td><td align="center">✅</td><td align="center">contract</td></tr>
<tr><td>Fincart <sup>aggregator</sup></td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">✅</td><td align="center">zone</td></tr>
<tr><td colspan="8"><b>Coming soon</b>: Speedaf, Mylerz, iMile, Naqel, ShipBlu, DHL Express, FedEx, UPS and Aramex are already in the <a href="https://github.com/deva7mad/laravel-couriers-eg">PHP package</a>. Until they land here, add them as <a href="#-config-only-carriers">config-only carriers</a> or <a href="#-extending">in Go</a>.</td></tr>
<tr><td colspan="8"><b>Waiting for public API docs</b>: Turbo, SMSA, R2S, Egypt Post, Khazenly. Book them by hand (<code>ByHand: true</code>, still quoted from a rate card), or add them as config-only carriers once you have their docs.</td></tr>
</tbody>
</table>

Bosta's pickups: `bosta.(couriers.PickupScheduler)` asks its courier to come for the day's parcels (`PickupDates`, `FindPickup`, `RequestPickup`, `Pickup`, `CancelPickup`). SideUp quotes one price per courier behind it (PDC, J&T, FedEx, Aramex…); Fincart picks the courier itself.

> [!NOTE]
> Every adapter is built only from its carrier's official documentation and matches the PHP package call for call. Where the docs leave something open, the adapter carries a `TODO(<carrier>)` note. Try each carrier in its sandbox before relying on it.

## 🔌 Extending

<details>
<summary><b>Keep credentials in your database</b></summary>

Implement `couriers.SettingsSource`, for example backed by an encrypted settings table edited from an admin page:

```go
type MySettings struct{ db *sql.DB }

func (s MySettings) For(carrier couriers.CarrierID) couriers.Settings {
	return couriers.Settings{"api_key": os.Getenv("BOSTA_SANDBOX_API_KEY"), "base_url": "https://stg-app.bosta.co/api/v2"} // read from your table
}

func (s MySettings) Environment(carrier couriers.CarrierID) couriers.Environment {
	return couriers.Sandbox
}

func (s MySettings) BooksByHand(carrier couriers.CarrierID) bool { return false }
```

</details>

<details>
<summary><b>Keep a call log next to your shipments</b></summary>

```go
client := couriers.New(couriers.Config{
	Settings: MySettings{db: db},
	Logger: couriers.CallLoggerFunc(func(ctx context.Context, call couriers.CarrierCall) {
		// already scrubbed of secrets and personal data: store it next to your shipments
		fmt.Println(call.Carrier, call.Operation, call.StatusCode, call.Reference)
	}),
})

// tie every log entry of one booking to your record
bosta, _ := client.Carrier(couriers.Bosta)
_, _ = bosta.Track(couriers.WithReference(ctx, shipmentID), "7234", "")
```

Or set `Logger: couriers.SlogLogger{Logger: slog.Default()}` to write calls to a `log/slog` logger.

</details>

<details>
<summary><b>Add a carrier in Go</b></summary>

```go
client.Extend("acme", func(deps couriers.CarrierDeps) (couriers.Provider, error) {
	return &AcmeProvider{couriers.NewBaseProvider(deps)}, nil
})
```

Implement `couriers.Provider`, embedding `couriers.BaseProvider` to get settings, logged HTTP calls, error helpers and the default operations for free. [`examples/extending`](examples/extending/main.go) has a whole one.

</details>

## 🌍 Translations

Carriers, statuses, sizes, kinds, pickup states, governorates, quote reasons and errors carry English and Arabic labels:

```go
couriers.StatusOutForDelivery.Label(couriers.Arabic) // "خرجت للتسليم"
couriers.Qalyubia.Label(couriers.English)            // "Qalyubia"
couriers.Translate(couriers.Arabic, "errors.carrier_refused")
```

## 🧪 Testing

```bash
go test ./...
```

93 tests and examples (145 with their table cases) cover the carrier adapters against their carriers' documented payloads on fake servers, the rate-card arithmetic, routing, config-only carriers, webhooks and status learning. No network, no real credentials.

## 💬 Questions and ideas

Have a question, an idea, or a courier you'd like added? Start a thread in [GitHub Discussions](https://github.com/deva7mad/couriers-eg-go/discussions):

- [**Q&A**](https://github.com/deva7mad/couriers-eg-go/discussions/categories/q-a) for how-to questions
- [**Ideas**](https://github.com/deva7mad/couriers-eg-go/discussions/categories/ideas) for new carriers or features
- [**Show and tell**](https://github.com/deva7mad/couriers-eg-go/discussions/categories/show-and-tell) if you've shipped something with it

Found a bug? [Open an issue](https://github.com/deva7mad/couriers-eg-go/issues/new).

## 📄 License

MIT © [Ahmad Elkenany](https://github.com/deva7mad)
