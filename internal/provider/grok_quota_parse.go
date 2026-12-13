package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

type grokImageQuota struct {
	available      bool
	remaining      *int64
	reset          time.Time
	resetEstimated bool
	reason         string
}

func parseGrokImageQuota(data []byte, observedAt time.Time) (grokImageQuota, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return grokImageQuota{}, err
	}
	// Prefer Image Pro over legacy aliases; null products do not supply quota.
	var product json.RawMessage
	hasProduct := false
	for _, key := range []string{"imagePro", "image_pro", "image"} {
		if raw, ok := root[key]; ok {
			hasProduct = true
			if !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				product = raw
				break
			}
		}
	}
	if product == nil {
		_, imageEdit := root["imageEdit"]
		_, video := root["video"]
		_, video720p := root["video720p"]
		if hasProduct || imageEdit || video || video720p {
			return grokImageQuota{}, errors.New("missing image quota product")
		}
		product = data // Legacy flat response.
	}
	var fields struct {
		Available         *bool      `json:"available"`
		LegacyAvailable   *bool      `json:"isAvailable"`
		RemainingQueries  *int64     `json:"remainingQueries"`
		Remaining         *int64     `json:"remaining"`
		RemainingCount    *int64     `json:"remainingCount"`
		WindowSizeSeconds *int64     `json:"windowSizeSeconds"`
		NextAvailableAt   *time.Time `json:"nextAvailableAt"`
		ResetAt           *time.Time `json:"resetAt"`
		LegacyResetAt     *time.Time `json:"reset_at"`
		NextResetAt       *time.Time `json:"nextResetAt"`
		Reason            string     `json:"reason"`
		Message           string     `json:"message"`
		Status            string     `json:"status"`
	}
	if err := json.Unmarshal(product, &fields); err != nil {
		return grokImageQuota{}, err
	}
	q := grokImageQuota{}
	for _, count := range []*int64{fields.RemainingQueries, fields.Remaining, fields.RemainingCount} {
		if count != nil {
			remaining := max(0, *count)
			q.remaining = &remaining
			break
		}
	}
	available := fields.Available
	if available == nil {
		available = fields.LegacyAvailable
	}
	if available == nil && q.remaining == nil {
		return grokImageQuota{}, errors.New("missing image quota availability")
	}
	q.available = (available == nil || *available) && (q.remaining == nil || *q.remaining > 0)
	if window := fields.WindowSizeSeconds; window != nil && (*window <= 0 || *window > int64((1<<63-1)/time.Second)) {
		return grokImageQuota{}, errors.New("invalid image quota window")
	}
	for _, reset := range []*time.Time{fields.NextAvailableAt, fields.ResetAt, fields.LegacyResetAt, fields.NextResetAt} {
		if reset != nil && !reset.IsZero() {
			q.reset = reset.UTC()
			break
		}
	}
	if q.reset.IsZero() && fields.WindowSizeSeconds != nil {
		q.reset = observedAt.Add(time.Duration(*fields.WindowSizeSeconds) * time.Second)
		q.resetEstimated = true
	}
	for _, phrase := range []string{fields.Reason, fields.Message, fields.Status} {
		if isGrokImagePlanLimit(phrase) {
			q.reason = "当前方案不含生图额度 (IMAGINE_USAGE_REASON_NOT_IN_PLAN)"
			break
		}
	}
	if !q.available && q.reason == "" {
		q.reason = "上游报告生图额度不可用"
	}
	return q, nil
}
