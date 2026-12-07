package couriers

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UnknownStatus is a carrier status code no table maps, as the [StatusLearner] remembers it.
type UnknownStatus struct {
	Carrier   CarrierID `json:"carrier"`
	Code      string    `json:"code"`
	Count     int       `json:"count"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	// Note is the carrier's own words about the code, when it sent any.
	Note string `json:"note,omitempty"`
	// Suggestion is our reading of the carrier's words, for a person to confirm; "" when nothing matches.
	Suggestion TrackingStatus `json:"suggestion,omitempty"`
}

// statusWords are read in order: the first family whose words appear wins (Arabic and English).
var statusWords = []struct {
	status TrackingStatus
	words  []string
}{
	{StatusReturned, []string{"returned to", "returned to shipper", "rto delivered", "return delivered", "تم الارتجاع", "تم إرجاع", "عاد للراسل", "رجع للراسل"}},
	{StatusReturning, []string{"return", "rto", "مرتجع", "ارتجاع", "إرجاع", "راجع"}},
	{StatusCancelled, []string{"cancel", "ملغي", "ملغى", "الغاء", "إلغاء"}},
	{StatusLost, []string{"lost", "missing", "مفقود"}},
	{StatusDamaged, []string{"damage", "broken", "تالف", "تلف", "مكسور"}},
	{StatusDeliveryFailed, []string{"fail", "attempt", "refus", "reject", "not available", "unreachable", "no answer", "فشل", "رفض", "لم يرد", "تعذر", "محاولة"}},
	{StatusOnHold, []string{"hold", "held", "delay", "reschedul", "postpon", "معلق", "تأجيل", "مؤجل"}},
	{StatusOutForDelivery, []string{"out for delivery", "with courier for delivery", "on the way to customer", "خرج للتوصيل", "جاري التوصيل", "مع المندوب للتسليم"}},
	{StatusDelivered, []string{"deliver", "تم التسليم", "تم التوصيل", "سلمت", "استلم العميل"}},
	{StatusPickedUp, []string{"picked", "pickup", "collected", "تم الاستلام من", "استلام"}},
	{StatusInTransit, []string{"transit", "hub", "sort", "warehouse", "arrived", "depart", "facility", "في الطريق", "مخزن", "فرز", "وصل"}},
	{StatusCreated, []string{"created", "new", "pending", "booked", "registered", "جديد", "قيد الانتظار", "تم الإنشاء"}},
}

// SuggestStatus is our best reading of a carrier's words (its code and any note), for a person
// to confirm; ok is false when nothing matches. Suggestions are never applied by themselves.
func SuggestStatus(code, note string) (TrackingStatus, bool) {
	text := strings.ToLower(strings.NewReplacer("_", " ", "-", " ").Replace(code + " " + note))
	for _, family := range statusWords {
		for _, word := range family.words {
			if strings.Contains(text, word) {
				return family.status, true
			}
		}
	}
	return "", false
}

const unknownStatusesKey = "couriers-eg:unknown-statuses"

// StatusLearner turns a carrier's status code into ours, and learns from the codes nobody mapped:
//
//  1. your correction in [Config.StatusOverrides] wins;
//  2. then the adapter's table, built from the carrier's docs;
//  3. anything else is [StatusUnknown], and is remembered (how often, when, the carrier's own
//     words) with a suggestion read from those words. [Config.OnUnknownStatus] fires the first
//     time a code is seen.
//
// Suggestions are never applied by themselves: [StatusLearner.Unknown] lists them and
// [OverridesSnippet] prints the override lines to paste once you've checked them.
type StatusLearner struct {
	cache     Cache
	overrides map[CarrierID]map[string]TrackingStatus
	enabled   bool
	onUnknown func(context.Context, UnknownStatus)
	now       func() time.Time
	mu        sync.Mutex
}

// NewStatusLearner builds a learner over a cache (nil: in memory). overrides may be nil;
// onUnknown, when set, is called once per newly seen code.
func NewStatusLearner(cache Cache, overrides map[CarrierID]map[string]TrackingStatus, learn bool, onUnknown func(context.Context, UnknownStatus)) *StatusLearner {
	if cache == nil {
		cache = NewMemoryCache()
	}
	return &StatusLearner{cache: cache, overrides: overrides, enabled: learn, onUnknown: onUnknown, now: time.Now}
}

// Map is our status for a carrier's code: the override, else the adapter's table, else unknown
// (remembered with the note).
func (l *StatusLearner) Map(ctx context.Context, carrier CarrierID, code string, table map[string]TrackingStatus, note string) TrackingStatus {
	if override, ok := l.overrides[carrier][code]; ok {
		if _, valid := ParseTrackingStatus(string(override)); valid {
			return override
		}
		return StatusUnknown
	}
	if status, ok := table[code]; ok {
		return status
	}
	if code != "" && l.enabled {
		l.remember(ctx, carrier, code, note)
	}
	return StatusUnknown
}

type learnedRow struct {
	Carrier   CarrierID `json:"carrier"`
	Code      string    `json:"code"`
	Count     int       `json:"count"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Note      string    `json:"note,omitempty"`
}

func (l *StatusLearner) load(ctx context.Context) []learnedRow {
	var rows []learnedRow
	cacheGetJSON(ctx, l.cache, unknownStatusesKey, &rows)
	return rows
}

func (l *StatusLearner) remember(ctx context.Context, carrier CarrierID, code, note string) {
	l.mu.Lock()
	rows := l.load(ctx)
	now := l.now().UTC().Truncate(time.Second)
	index := -1
	for i, row := range rows {
		if row.Carrier == carrier && row.Code == code {
			index = i
		}
	}
	first := index < 0
	if first {
		rows = append(rows, learnedRow{Carrier: carrier, Code: code, FirstSeen: now})
		index = len(rows) - 1
	}
	rows[index].Count++
	rows[index].LastSeen = now
	if note != "" {
		rows[index].Note = cut(note, 200)
	}
	row := rows[index]
	cacheSetJSON(ctx, l.cache, unknownStatusesKey, rows, 0)
	l.mu.Unlock()

	if first && l.onUnknown != nil {
		l.onUnknown(ctx, toUnknown(row))
	}
}

func toUnknown(row learnedRow) UnknownStatus {
	suggestion, _ := SuggestStatus(row.Code, row.Note)
	return UnknownStatus{Carrier: row.Carrier, Code: row.Code, Count: row.Count, FirstSeen: row.FirstSeen, LastSeen: row.LastSeen, Note: row.Note, Suggestion: suggestion}
}

// Unknown is what has been seen and not mapped, most frequent first; carrier "" lists every carrier.
func (l *StatusLearner) Unknown(ctx context.Context, carrier CarrierID) []UnknownStatus {
	l.mu.Lock()
	rows := l.load(ctx)
	l.mu.Unlock()
	out := []UnknownStatus{}
	for _, row := range rows {
		if carrier == "" || row.Carrier == carrier {
			out = append(out, toUnknown(row))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}

// Forget clears what was learned, for one carrier or (carrier "") for all.
func (l *StatusLearner) Forget(ctx context.Context, carrier CarrierID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if carrier == "" {
		l.cache.Delete(ctx, unknownStatusesKey)
		return
	}
	var kept []learnedRow
	for _, row := range l.load(ctx) {
		if row.Carrier != carrier {
			kept = append(kept, row)
		}
	}
	cacheSetJSON(ctx, l.cache, unknownStatusesKey, kept, 0)
}

// OverridesSnippet is the Go to paste into [Config.StatusOverrides] for these rows, one carrier
// at a time, each code mapped to its suggestion ("unknown" when there is none):
//
//	"acme": {
//		"rto_in_progress": "returning",
//		"lost in hub":     "lost",
//	},
func OverridesSnippet(rows []UnknownStatus) string {
	var b strings.Builder
	var order []CarrierID
	grouped := map[CarrierID][]UnknownStatus{}
	for _, row := range rows {
		if _, seen := grouped[row.Carrier]; !seen {
			order = append(order, row.Carrier)
		}
		grouped[row.Carrier] = append(grouped[row.Carrier], row)
	}
	for _, carrier := range order {
		fmt.Fprintf(&b, "\t%s: {\n", strconv.Quote(string(carrier)))
		for _, row := range grouped[carrier] {
			suggestion := row.Suggestion
			if suggestion == "" {
				suggestion = StatusUnknown
			}
			fmt.Fprintf(&b, "\t\t%s: %s,\n", strconv.Quote(row.Code), strconv.Quote(string(suggestion)))
		}
		b.WriteString("\t},\n")
	}
	return b.String()
}
