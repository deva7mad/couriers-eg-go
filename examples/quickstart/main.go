// Command quickstart shows the package end to end. The README's samples are lifted from here.
//
// Offline it prices a parcel from a rate card and ranks carriers; with BOSTA_SANDBOX_API_KEY set it
// also books, labels, tracks and cancels a parcel in Bosta's sandbox.
//
//	go run ./examples/quickstart
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	couriers "github.com/deva7mad/couriers-eg-go"
)

func main() {
	ctx := context.Background()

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

	quote(ctx, client)
	route(ctx, client)
	if os.Getenv("BOSTA_SANDBOX_API_KEY") != "" {
		if err := book(ctx, client); err != nil {
			log.Fatal(err)
		}
	}
	_ = webhooks(client)
}

// book books, labels, tracks and cancels one parcel with Bosta.
func book(ctx context.Context, client *couriers.Client) error {
	bosta, err := client.Carrier(couriers.Bosta)
	if err != nil {
		return err
	}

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
	if ce, ok := couriers.AsCarrierError(err); ok {
		if ce.Transient {
			return fmt.Errorf("retry later: %w", err) // the carrier was down, timed out or rate-limited you
		}
		return fmt.Errorf("%s: %w", ce.Label(couriers.Arabic), err) // an admin-ready message
	} else if err != nil {
		return err
	}

	label, _ := bosta.Label(ctx, booked.TrackingNumber, booked.ExternalID)  // PDF bytes or a link
	update, _ := bosta.Track(ctx, booked.TrackingNumber, booked.ExternalID) // update.Status is a TrackingStatus
	err = bosta.Cancel(ctx, booked.TrackingNumber, booked.ExternalID)

	fmt.Println(len(label.Contents), update.Status)
	return err
}

// route lets the router pick the carrier.
func route(ctx context.Context, client *couriers.Client) {
	parcel := couriers.Parcel{
		Governorate: couriers.Qalyubia, Localities: []string{"مدينة العبور"},
		WeightGrams: 1500, WeightKnown: true, Size: couriers.SizeMedium, SizeKnown: true,
		DeclaredValue: couriers.EGP(40000), CashOnDelivery: couriers.EGP(47500),
	}
	request := couriers.ShipmentRequest{Reference: "ORD-1002", ReceiverName: "Omar", ReceiverPhone: "01012345678", AddressLine: "3 Tahrir St", City: "Qalyubia", Governorate: "qalyubia", Description: "Mug", Pieces: 1, CashOnDelivery: couriers.EGP(47500)}

	booking, err := client.Router("bosta", "sideup", "jnt").Book(ctx, parcel, request)

	var none *couriers.NoCarrierAvailableError
	if errors.As(err, &none) {
		fmt.Println(none.Transient, none.Error()) // each carrier's reason; transient when an outage was involved
	} else if err == nil {
		fmt.Println(booking.Carrier()) // "sideup"
		fmt.Println(booking.Courier()) // "pdc": aggregators compete courier by courier
		fmt.Println(booking.Booked)    // the BookedShipment
		fmt.Println(booking.Failures)  // who failed before it, and why
	}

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

	best, ok, _ := preferBosta.Choose(ctx, parcel)
	fmt.Println(len(candidates), best.Key(), ok)
}

// quote prices a parcel from a zone rate card.
func quote(ctx context.Context, client *couriers.Client) {
	acme, _ := client.Carrier("acme")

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
}

// acmeRateCard is the common Egyptian contract shape, for any carrier.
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

// acmeCarrier is a courier with four endpoints and a signed webhook, described in configuration alone.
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

// webhooks mounts the push endpoint carriers call.
func webhooks(client *couriers.Client) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("POST /webhooks/couriers/{carrier}", client.WebhookHandler(
		func(ctx context.Context, event couriers.WebhookEvent) error {
			// event.Carrier, event.Update.TrackingNumber, .Status, .OccurredAt
			// carriers retry pushes: apply each event.Update.EventKey once
			return nil
		}))
	return &http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
}
