package couriers

import (
	"context"
	"strings"
	"sync"
	"testing"
)

// Each carrier's codes onto ours (the explicit tables), and codes no table lists.
func TestADocumentedCarrierCodeMapsToItsStatus(t *testing.T) {
	cases := map[string]struct {
		carrier CarrierID
		code    string
		want    TrackingStatus
	}{
		"bosta pickup requested":          {Bosta, "10", StatusCreated},
		"bosta picked up from business":   {Bosta, "21", StatusPickedUp},
		"bosta between hubs":              {Bosta, "30", StatusInTransit},
		"bosta out for delivery":          {Bosta, "41", StatusOutForDelivery},
		"bosta delivered":                 {Bosta, "45", StatusDelivered},
		"bosta returned to business":      {Bosta, "46", StatusReturned},
		"bosta exception":                 {Bosta, "47", StatusDeliveryFailed},
		"bosta terminated":                {Bosta, "48", StatusCancelled},
		"bosta lost":                      {Bosta, "100", StatusLost},
		"bosta damaged":                   {Bosta, "101", StatusDamaged},
		"bosta on hold":                   {Bosta, "105", StatusOnHold},
		"jnt collected":                   {Jnt, "1", StatusPickedUp},
		"jnt delivery scan":               {Jnt, "8", StatusOutForDelivery},
		"jnt signed for":                  {Jnt, "10", StatusDelivered},
		"jnt problem scan":                {Jnt, "11", StatusDeliveryFailed},
		"jnt return scan":                 {Jnt, "14", StatusReturning},
		"jnt return signature":            {Jnt, "13", StatusReturned},
		"sideup booked without a courier": {SideUp, "to_be_assigned", StatusCreated},
		"sideup waiting for pickup":       {SideUp, "to_be_picked", StatusCreated},
		"sideup with the courier":         {SideUp, "to_be_delivered", StatusInTransit},
		"sideup delivered":                {SideUp, "delivered", StatusDelivered},
		"sideup returned":                 {SideUp, "returned", StatusReturned},
		"sideup cancelled":                {SideUp, "cancelled", StatusCancelled},
		"sideup needs action":             {SideUp, "needs_action", StatusOnHold},
		"fincart out for delivery":        {Fincart, "processing:out for delivery", StatusOutForDelivery},
		"fincart delivered":               {Fincart, "successful:delivered to customer", StatusDelivered},
		"fincart held for review":         {Fincart, "pending:missing tracking", StatusOnHold},
		"fincart failed attempt":          {Fincart, "processing:failed attempt", StatusDeliveryFailed},
		"fincart returned":                {Fincart, "successful:returned to merchant", StatusReturned},
		"fincart cancelled":               {Fincart, "cancelled:cancelled", StatusCancelled},
	}
	client := New(Config{})
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := client.MapStatus(context.Background(), tc.carrier, tc.code, "")
			if err != nil {
				t.Fatal(err)
			}
			equal(t, got, tc.want, "status")
		})
	}
}

func TestACodeTheCarrierTableDoesNotListMapsToUnknown(t *testing.T) {
	cases := map[string]struct {
		carrier CarrierID
		code    string
	}{
		"bosta unlisted":                {Bosta, "999"},
		"jnt text instead of a number":  {Jnt, "Delivery scan"},
		"sideup words instead of codes": {SideUp, "To Be Picked"},
		"fincart unlisted pair":         {Fincart, "processing:lost in space"},
	}
	client := New(Config{})
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, _ := client.MapStatus(context.Background(), tc.carrier, tc.code, "")
			equal(t, got, StatusUnknown, "status")
		})
	}
}

func TestWhatOurStatusesMeanForAnOrder(t *testing.T) {
	equal(t, StatusDelivered.IsTerminal(), true, "delivered is terminal")
	equal(t, StatusReturning.IsTerminal(), false, "returning is not terminal")
	equal(t, StatusOnHold.NeedsAttention(), true, "on hold needs attention")
	equal(t, StatusInTransit.NeedsAttention(), false, "in transit does not")
	equal(t, StatusDeliveryFailed.IsShownToShopper(), true, "a failed attempt is shown")
	equal(t, StatusLost.IsShownToShopper(), false, "lost is not shown")
	rank, ok := StatusOutForDelivery.Rank()
	equal(t, rank, 3, "rank")
	equal(t, ok, true, "on the happy path")
	_, ok = StatusDamaged.Rank()
	equal(t, ok, false, "damaged is off the happy path")
	equal(t, len(TrackingStatuses()), 13, "thirteen statuses")
	equal(t, StatusOutForDelivery.Label(Arabic), "خرجت للتسليم", "arabic label")
}

// Codes nobody mapped are remembered with a suggestion; your overrides win; nothing is applied by itself.
func TestAnUnknownCodeIsRememberedCountedAndAnnouncedOnce(t *testing.T) {
	var mu sync.Mutex
	var seen []UnknownStatus
	client := New(Config{OnUnknownStatus: func(_ context.Context, s UnknownStatus) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, s)
	}})
	ctx := context.Background()

	first, _ := client.MapStatus(ctx, Bosta, "99", "Out for delivery with hub courier")
	_, _ = client.MapStatus(ctx, Bosta, "99", "")

	equal(t, first, StatusUnknown, "status")
	rows := client.Statuses().Unknown(ctx, Bosta)
	if len(rows) != 1 {
		t.Fatalf("rows: %v", rows)
	}
	equal(t, rows[0].Code, "99", "code")
	equal(t, rows[0].Count, 2, "count")
	equal(t, rows[0].Note, "Out for delivery with hub courier", "note")
	equal(t, rows[0].Suggestion, StatusOutForDelivery, "suggestion")
	equal(t, len(seen), 1, "announced once")
}

func TestYourOverrideWinsOverTheTableAndOverUnknown(t *testing.T) {
	client := New(Config{StatusOverrides: map[CarrierID]map[string]TrackingStatus{Bosta: {"99": "in_transit", "45": "on_hold"}}})
	ctx := context.Background()

	a, _ := client.MapStatus(ctx, Bosta, "99", "")
	b, _ := client.MapStatus(ctx, Bosta, "45", "")

	equal(t, a, StatusInTransit, "unknown code overridden")
	equal(t, b, StatusOnHold, "table code overridden")
	equal(t, len(client.Statuses().Unknown(ctx, "")), 0, "nothing learned")
}

func TestAKnownCodeIsNotRememberedAndLearningCanBeOff(t *testing.T) {
	ctx := context.Background()
	client := New(Config{})
	_, _ = client.MapStatus(ctx, Bosta, "45", "")
	equal(t, len(client.Statuses().Unknown(ctx, "")), 0, "known code not learned")

	off := New(Config{DisableStatusLearning: true})
	_, _ = off.MapStatus(ctx, Bosta, "98", "")
	equal(t, len(off.Statuses().Unknown(ctx, "")), 0, "learning off")
}

func TestSuggestionsReadTheCarriersWordsInEitherLanguage(t *testing.T) {
	cases := map[string]struct {
		words string
		want  TrackingStatus
	}{
		"delivered":           {"DELIVERED_TO_CUSTOMER", StatusDelivered},
		"out for delivery":    {"Out For Delivery", StatusOutForDelivery},
		"returned to shipper": {"Returned to shipper", StatusReturned},
		"rto":                 {"RTO_IN_PROGRESS", StatusReturning},
		"failed attempt":      {"Delivery attempt failed", StatusDeliveryFailed},
		"arabic delivered":    {"تم التسليم للعميل", StatusDelivered},
		"arabic returning":    {"مرتجع", StatusReturning},
		"arabic in transit":   {"في الطريق", StatusInTransit},
		"nothing to read":     {"ZX-17", ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, _ := SuggestStatus(tc.words, "")
			equal(t, got, tc.want, "suggestion")
		})
	}
}

func TestTheOverrideLinesToPasteAndForgetting(t *testing.T) {
	ctx := context.Background()
	client := New(Config{})
	_, _ = client.MapStatus(ctx, Bosta, "99", "Received at sorting hub")

	snippet := OverridesSnippet(client.Statuses().Unknown(ctx, ""))
	if !strings.Contains(snippet, `"bosta": {`) || !strings.Contains(snippet, `"99": "in_transit",`) {
		t.Errorf("snippet:\n%s", snippet)
	}
	client.Statuses().Forget(ctx, "")
	equal(t, len(client.Statuses().Unknown(ctx, "")), 0, "forgotten")
}
