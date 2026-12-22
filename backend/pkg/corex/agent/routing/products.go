package routing

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Products contains display data only. No authority, internal IDs, URLs,
// plugin instructions or additional model-readable fields are projected.
type Products struct {
	Total     int64     `json:"total"`
	CountOnly bool      `json:"count_only"`
	Items     []Product `json:"items"`
}

type Product struct {
	Code    string `json:"spu_code"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Updated string `json:"updated_at"`
}

func productText(text string, max int) bool {
	return strings.TrimSpace(text) != "" && utf8.ValidString(text) && utf8.RuneCountInString(text) <= max &&
		strings.IndexFunc(text, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == utf8.RuneError || r == '\u2028' || r == '\u2029'
		}) < 0
}

func (p Products) Valid() bool {
	if p.Total < 0 || p.Total >= 1<<53 || p.Items == nil || len(p.Items) > 10 || int64(len(p.Items)) > p.Total ||
		(len(p.Items) == 0) != (p.CountOnly || p.Total == 0) {
		return false
	}
	var previous time.Time
	for _, item := range p.Items {
		t, err := time.Parse(time.RFC3339Nano, item.Updated)
		if err != nil || t.IsZero() || item.Updated != t.UTC().Format(time.RFC3339Nano) || !previous.IsZero() && t.After(previous) ||
			!productText(item.Code, 120) || strings.TrimSpace(item.Code) != item.Code || !productText(item.Name, 255) ||
			(item.Status != "draft" && item.Status != "reviewing" && item.Status != "published") {
			return false
		}
		previous = t
	}
	return true
}
