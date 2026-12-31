package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"coins/internal/db"
)

const defaultYahooBaseURL = "https://query1.finance.yahoo.com"

// Client fetches spot and historical daily prices from Yahoo Finance.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewClient creates a market price client with sensible defaults.
func NewClient() *Client {
	return &Client{
		BaseURL: defaultYahooBaseURL,
		HTTPClient: &http.Client{
			Timeout: 8 * time.Second,
		},
	}
}

// QuoteHistory holds the latest market price, currency, and daily close series for a ticker.
type QuoteHistory struct {
	Ticker   string
	Currency string
	Price    float64
	Points   []db.AssetPricePoint
}

// NormalizeTicker converts shorthand crypto symbols (e.g. "BTC") into Yahoo Finance pairs ("BTC-USD").
func NormalizeTicker(kind, ticker string) string {
	t := strings.ToUpper(strings.TrimSpace(ticker))
	if t == "" {
		return ""
	}
	if kind == db.AssetKindCrypto && !strings.Contains(t, "-") {
		return t + "-USD"
	}
	return t
}

type yahooChartResponse struct {
	Chart struct {
		Result []struct {
			Meta struct {
				Currency           string  `json:"currency"`
				RegularMarketPrice float64 `json:"regularMarketPrice"`
			} `json:"meta"`
			Timestamp  []int64 `json:"timestamp"`
			Indicators struct {
				Quote []struct {
					Close []*float64 `json:"close"`
				} `json:"quote"`
			} `json:"indicators"`
		} `json:"result"`
		Error *struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"error"`
	} `json:"chart"`
}

// FetchHistory downloads daily closing prices and the latest market price for a ticker.
// rangeStr accepts Yahoo ranges such as "1mo", "6mo", "1y", "2y", "5y".
func (c *Client) FetchHistory(ctx context.Context, ticker, rangeStr string) (QuoteHistory, error) {
	ticker = strings.ToUpper(strings.TrimSpace(ticker))
	if ticker == "" {
		return QuoteHistory{}, errors.New("ticker is required")
	}
	if rangeStr == "" {
		rangeStr = "1y"
	}

	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = defaultYahooBaseURL
	}
	endpoint := fmt.Sprintf("%s/v8/finance/chart/%s?range=%s&interval=1d",
		base, url.PathEscape(ticker), url.QueryEscape(rangeStr))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return QuoteHistory{}, fmt.Errorf("build yahoo request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Coins/1.0)")
	req.Header.Set("Accept", "application/json")

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 8 * time.Second}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return QuoteHistory{}, fmt.Errorf("fetch yahoo chart for %s: %w", ticker, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return QuoteHistory{}, fmt.Errorf("yahoo finance returned HTTP %d for %s", resp.StatusCode, ticker)
	}

	var parsed yahooChartResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return QuoteHistory{}, fmt.Errorf("decode yahoo response for %s: %w", ticker, err)
	}
	if parsed.Chart.Error != nil {
		return QuoteHistory{}, fmt.Errorf("yahoo error for %s: %s", ticker, parsed.Chart.Error.Description)
	}
	if len(parsed.Chart.Result) == 0 {
		return QuoteHistory{}, fmt.Errorf("no chart data returned for %s", ticker)
	}

	res := parsed.Chart.Result[0]
	currency := strings.TrimSpace(res.Meta.Currency)
	scale := 1.0
	if currency == "GBp" || currency == "GBX" {
		currency = "GBP"
		scale = 0.01
	}
	currency = strings.ToUpper(currency)

	spot := res.Meta.RegularMarketPrice * scale

	var closes []*float64
	if len(res.Indicators.Quote) > 0 {
		closes = res.Indicators.Quote[0].Close
	}

	byDate := make(map[string]float64, len(res.Timestamp))
	dates := make([]string, 0, len(res.Timestamp))
	for i, ts := range res.Timestamp {
		if i >= len(closes) || closes[i] == nil {
			continue
		}
		price := (*closes[i]) * scale
		if price <= 0 {
			continue
		}
		day := time.Unix(ts, 0).UTC().Format("2006-01-02")
		if _, exists := byDate[day]; !exists {
			dates = append(dates, day)
		}
		byDate[day] = price
	}

	points := make([]db.AssetPricePoint, 0, len(dates))
	for _, day := range dates {
		points = append(points, db.AssetPricePoint{
			Date:  day,
			Price: byDate[day],
		})
	}

	if spot <= 0 && len(points) > 0 {
		spot = points[len(points)-1].Price
	}
	if spot <= 0 {
		return QuoteHistory{}, fmt.Errorf("no valid price found for %s", ticker)
	}

	return QuoteHistory{
		Ticker:   ticker,
		Currency: currency,
		Price:    spot,
		Points:   points,
	}, nil
}

// RefreshAsset fetches fresh market data for an ETF/crypto asset and caches it in SQLite.
func (c *Client) RefreshAsset(ctx context.Context, store *db.Store, a db.Asset, rangeStr string) (db.Asset, error) {
	if a.Kind == db.AssetKindManual || a.Kind == db.AssetKindCash || strings.TrimSpace(a.Ticker) == "" {
		return a, nil
	}
	ticker := NormalizeTicker(a.Kind, a.Ticker)
	qh, err := c.FetchHistory(ctx, ticker, rangeStr)
	if err != nil {
		return a, err
	}

	if len(qh.Points) > 0 {
		if err := store.UpsertAssetPrices(ctx, a.ID, qh.Points); err != nil {
			return a, err
		}
	}
	if err := store.UpdateAssetMarketPrice(ctx, a.ID, qh.Price, qh.Currency); err != nil {
		return a, err
	}

	a.LastPrice = qh.Price
	if qh.Currency != "" {
		a.Currency = qh.Currency
	}
	now := time.Now()
	a.LastPriceAt = &now
	return a, nil
}

// RefreshIfStale refreshes a market asset only when its cached price is missing or older than maxAge.
func (c *Client) RefreshIfStale(ctx context.Context, store *db.Store, a db.Asset, maxAge time.Duration) (db.Asset, error) {
	if a.Kind == db.AssetKindManual || a.Kind == db.AssetKindCash || strings.TrimSpace(a.Ticker) == "" {
		return a, nil
	}
	if a.LastPrice > 0 && a.LastPriceAt != nil && time.Since(*a.LastPriceAt) < maxAge {
		return a, nil
	}
	return c.RefreshAsset(ctx, store, a, "1y")
}
