package fx

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"coins/internal/db"
)

const DefaultBaseURL = "https://api.frankfurter.dev"

// Converter resolves exchange rates using SQLite cache, Frankfurter API (ECB),
// and falls back to manual currency rates configured in Settings when offline.
type Converter struct {
	BaseURL string
	Client  *http.Client
}

// NewConverter returns a Converter configured for the Frankfurter API.
func NewConverter() *Converter {
	return &Converter{
		BaseURL: DefaultBaseURL,
		Client: &http.Client{
			Timeout: 3 * time.Second,
		},
	}
}

type frankfurterResponse struct {
	Rates map[string]float64 `json:"rates"`
}

// GetRate resolves the exchange rate for 1 unit of fromCode in toCode on dateStr (YYYY-MM-DD).
// Returns (rate, usedFallback, error).
func (c *Converter) GetRate(
	ctx context.Context,
	store *db.Store,
	fromCode, toCode, dateStr string,
) (float64, bool, error) {
	fromCode = strings.ToUpper(strings.TrimSpace(fromCode))
	toCode = strings.ToUpper(strings.TrimSpace(toCode))
	if fromCode == "" || toCode == "" || fromCode == toCode {
		return 1.0, false, nil
	}

	// 1. Check SQLite cache first
	if cached, ok, err := store.GetCachedRate(ctx, dateStr, fromCode, toCode); err == nil && ok && cached > 0 {
		return cached, false, nil
	}

	// 2. Fetch live/historical rate from Frankfurter API
	if rate, err := c.fetchFrankfurter(ctx, fromCode, toCode, dateStr); err == nil && rate > 0 {
		_ = store.SaveCachedRate(ctx, dateStr, fromCode, toCode, rate)
		return rate, false, nil
	}

	// 3. Offline / unsupported currency fallback via stored rate_to_base
	fromCur, errFrom := store.GetCurrency(ctx, fromCode)
	toCur, errTo := store.GetCurrency(ctx, toCode)
	if errFrom == nil && errTo == nil && fromCur.RateToBase > 0 && toCur.RateToBase > 0 {
		return fromCur.RateToBase / toCur.RateToBase, true, nil
	}

	return 0, false, fmt.Errorf("could not fetch exchange rate %s -> %s and no fallback rate available", fromCode, toCode)
}

// Convert converts amountCents from fromCode to toCode on dateStr (YYYY-MM-DD).
// Returns (convertedCents, rate, usedFallback, error).
func (c *Converter) Convert(
	ctx context.Context,
	store *db.Store,
	amountCents int64,
	fromCode, toCode, dateStr string,
) (int64, float64, bool, error) {
	rate, usedFallback, err := c.GetRate(ctx, store, fromCode, toCode, dateStr)
	if err != nil {
		return 0, 0, false, err
	}
	return applyRate(amountCents, rate), rate, usedFallback, nil
}

func (c *Converter) fetchFrankfurter(ctx context.Context, fromCode, toCode, dateStr string) (float64, error) {
	today := time.Now().Format("2006-01-02")
	endpoint := "latest"
	if dateStr != "" && dateStr <= today {
		endpoint = dateStr
	}

	baseURL := strings.TrimRight(c.BaseURL, "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	reqURL := fmt.Sprintf("%s/v1/%s?base=%s&symbols=%s", baseURL, endpoint, fromCode, toCode)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return 0, err
	}

	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("frankfurter API status %d", resp.StatusCode)
	}

	var payload frankfurterResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return 0, err
	}
	rate, ok := payload.Rates[toCode]
	if !ok || rate <= 0 {
		return 0, fmt.Errorf("rate %s not present in response", toCode)
	}
	return rate, nil
}

func applyRate(amountCents int64, rate float64) int64 {
	return int64(math.Round(float64(amountCents) * rate))
}
