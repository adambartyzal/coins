package handlers

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"coins/internal/db"
	"coins/internal/market"
)

const assetPriceCacheTTL = time.Hour

// AssetSummaryView holds computed metrics for a single asset.
type AssetSummaryView struct {
	Asset              db.Asset
	KindLabel          string
	Units              float64
	UnitsLabel         string
	InvestedCents      int64
	ValueCents         int64
	GainCents          int64
	GainPct            float64
	HasGain            bool
	IsPositive         bool
	SharePct           float64
	SpotPriceLabel     string
	FXRateToCZK        float64
	LastUpdatedLabel   string
	SparklinePoints    string
	SparklineColor     string
	LinkedTxCount      int
}

// AssetAllocationSlice represents a slice in the portfolio allocation donut chart.
type AssetAllocationSlice struct {
	Name       string
	Color      string
	Icon       string
	Total      int64
	Percentage float64
}

// SVGChartPoint is a single hoverable point in a Zero-JS inline SVG chart.
type SVGChartPoint struct {
	X       float64
	Y       float64
	Tooltip string
}

// SVGLineChart holds precomputed coordinates for a Zero-JS inline SVG chart.
type SVGLineChart struct {
	HasData        bool
	ValuePath      string
	AreaPath       string
	InvestedPath   string
	HasInvested    bool
	Points         []SVGChartPoint
	GridLines      []SVGGridLine
	StartLabel     string
	MidLabel       string
	EndLabel       string
	LatestLabel    string
	ChangePctLabel string
	IsPositive     bool
}

// SVGGridLine represents a horizontal guide line with a Y-axis label.
type SVGGridLine struct {
	Y     float64
	Label string
}

// AssetsOverviewView holds data for GET /assets.
type AssetsOverviewView struct {
	Assets            []AssetSummaryView
	TotalValueCents   int64
	TotalInvested     int64
	TotalGainCents    int64
	TotalGainPct      float64
	HasTotalGain      bool
	IsTotalPositive   bool
	Range             string
	PortfolioChart    SVGLineChart
	Allocation        []AssetAllocationSlice
	DonutGradient     string
	GroupTotals       []AssetAllocationSlice
	Today             string
	Currencies        []db.Currency
}

// AssetDetailView holds data for GET /assets/{id}.
type AssetDetailView struct {
	Summary       AssetSummaryView
	Range         string
	Chart         SVGLineChart
	Transactions  []db.Transaction
	PriceHistory  []db.AssetPricePoint
	Today         string
	Currencies    []db.Currency
}

func (h *Handler) assetFXToCZK(ctx context.Context, code string) float64 {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" || code == db.BaseCurrencyCode {
		return 1.0
	}
	if r, _, err := h.fx.GetRate(ctx, h.store, code, db.BaseCurrencyCode, todayISO()); err == nil && r > 0 {
		return r
	}
	if cur, err := h.store.GetCurrency(ctx, code); err == nil && cur.RateToBase > 0 {
		return cur.RateToBase
	}
	// Sensible emergency fallback rates if completely offline and currency not in table.
	switch code {
	case "EUR":
		return 25.0
	case "USD":
		return 23.0
	case "GBP":
		return 29.5
	default:
		return 1.0
	}
}

func rangeStartDate(rangeKey string) string {
	now := time.Now()
	switch rangeKey {
	case "1m":
		return now.AddDate(0, -1, 0).Format("2006-01-02")
	case "6m":
		return now.AddDate(0, -6, 0).Format("2006-01-02")
	case "1y":
		return now.AddDate(-1, 0, 0).Format("2006-01-02")
	case "all":
		return ""
	default:
		return now.AddDate(-1, 0, 0).Format("2006-01-02")
	}
}

func normalizeAssetRange(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1m", "6m", "1y", "all":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "1y"
	}
}

func assetKindLabel(kind string) string {
	switch kind {
	case db.AssetKindCash:
		return "Bank / Cash"
	case db.AssetKindETF:
		return "ETF"
	case db.AssetKindCrypto:
		return "Crypto"
	default:
		return "Savings / Fund"
	}
}

func formatUnits(kind string, units float64) string {
	if kind == db.AssetKindManual || kind == db.AssetKindCash {
		return ""
	}
	if units == 0 {
		return "0"
	}
	if kind == db.AssetKindCrypto && math.Abs(units) < 10 {
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.6f", units), "0"), ".")
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", units), "0"), ".")
}

// priceOnOrBefore returns the last known price on or before targetDate (or first price if none before).
func priceOnOrBefore(points []db.AssetPricePoint, targetDate string) float64 {
	if len(points) == 0 {
		return 0
	}
	idx := sort.Search(len(points), func(i int) bool {
		return points[i].Date > targetDate
	}) - 1
	if idx >= 0 {
		return points[idx].Price
	}
	return points[0].Price
}

type computedAsset struct {
	summary   AssetSummaryView
	txs       []db.Transaction
	prices    []db.AssetPricePoint
	cashflow  []db.CashflowDelta
	fxRate    float64
}

func (h *Handler) computeAsset(ctx context.Context, a db.Asset) (computedAsset, error) {
	if a.Kind == db.AssetKindCash {
		prices, err := h.store.ListAssetPrices(ctx, a.ID, "")
		if err != nil {
			return computedAsset{}, err
		}
		deltas, err := h.store.ListCashflowDeltasAfter(ctx, a.InitialDate)
		if err != nil {
			return computedAsset{}, err
		}
		val := a.ManualValue
		for _, d := range deltas {
			val += d.Delta
		}
		lastUpdated := a.InitialDate
		if lastUpdated == "" && a.LastPriceAt != nil {
			lastUpdated = a.LastPriceAt.Format("2006-01-02")
		}
		if lastUpdated == "" {
			lastUpdated = "auto"
		}
		return computedAsset{
			summary: AssetSummaryView{
				Asset:            a,
				KindLabel:        assetKindLabel(a.Kind),
				InvestedCents:    val, // Cash has 0 unrealized gain so portfolio gain reflects investments only.
				ValueCents:       val,
				GainCents:        0,
				HasGain:          false,
				IsPositive:       true,
				FXRateToCZK:      1.0,
				LastUpdatedLabel: lastUpdated,
			},
			prices:   prices,
			cashflow: deltas,
			fxRate:   1.0,
		}, nil
	}

	txs, err := h.store.ListAssetTransactions(ctx, a.ID)
	if err != nil {
		return computedAsset{}, err
	}
	prices, err := h.store.ListAssetPrices(ctx, a.ID, "")
	if err != nil {
		return computedAsset{}, err
	}

	fxRate := h.assetFXToCZK(ctx, a.Currency)
	invested := a.InitialInvested
	units := a.InitialUnits

	for _, tr := range txs {
		// When an explicit baseline date is set, initial_units / initial_invested already
		// capture everything up to and including initial_date; only apply later transfers.
		if a.InitialDate != "" && tr.Date <= a.InitialDate {
			continue
		}
		isIn := db.IsTransferIn(tr.CategoryName)
		if isIn {
			invested -= tr.Amount
		} else {
			invested += tr.Amount
		}

		if a.Kind != db.AssetKindManual {
			u := tr.AssetUnits
			if u == 0 {
				p := priceOnOrBefore(prices, tr.Date)
				if p <= 0 {
					p = a.LastPrice
				}
				if p > 0 && fxRate > 0 {
					u = (float64(tr.Amount) / 100.0) / (p * fxRate)
				}
			}
			if isIn {
				units -= u
			} else {
				units += u
			}
		}
	}
	if units < 0 {
		units = 0
	}

	var valueCents int64
	var spotLabel string
	if a.Kind == db.AssetKindManual {
		if a.ManualValue > 0 {
			valueCents = a.ManualValue
		} else if len(prices) > 0 {
			valueCents = int64(math.Round(prices[len(prices)-1].Price * 100))
		} else if invested > 0 {
			valueCents = invested
		}
	} else {
		spot := a.LastPrice
		if spot <= 0 && len(prices) > 0 {
			spot = prices[len(prices)-1].Price
		}
		if spot > 0 {
			valueCents = int64(math.Round(units * spot * fxRate * 100))
			spotLabel = fmt.Sprintf("%.2f %s", spot, a.Currency)
		}
	}

	gainCents := valueCents - invested
	var gainPct float64
	hasGain := invested > 0
	if hasGain {
		gainPct = (float64(gainCents) / float64(invested)) * 100
	}

	lastUpdated := "Not synced"
	if a.LastPriceAt != nil {
		lastUpdated = a.LastPriceAt.Format("2006-01-02 15:04")
	} else if a.Kind == db.AssetKindManual && len(prices) > 0 {
		lastUpdated = prices[len(prices)-1].Date
	}

	sparkPts, sparkColor := buildSparkline(prices)

	return computedAsset{
		summary: AssetSummaryView{
			Asset:            a,
			KindLabel:        assetKindLabel(a.Kind),
			Units:            units,
			UnitsLabel:       formatUnits(a.Kind, units),
			InvestedCents:    invested,
			ValueCents:       valueCents,
			GainCents:        gainCents,
			GainPct:          gainPct,
			HasGain:          hasGain,
			IsPositive:       gainCents >= 0,
			SpotPriceLabel:   spotLabel,
			FXRateToCZK:      fxRate,
			LastUpdatedLabel: lastUpdated,
			SparklinePoints:  sparkPts,
			SparklineColor:   sparkColor,
			LinkedTxCount:    len(txs),
		},
		txs:    txs,
		prices: prices,
		fxRate: fxRate,
	}, nil
}

func (c computedAsset) stateOnDate(date string) (valueCZK float64, investedCZK float64) {
	a := c.summary.Asset
	if a.Kind == db.AssetKindCash {
		val := a.ManualValue
		if a.InitialDate == "" || date > a.InitialDate {
			for _, d := range c.cashflow {
				if d.Date > date {
					break
				}
				val += d.Delta
			}
		}
		v := float64(val) / 100.0
		return v, v
	}

	investedCZK = float64(a.InitialInvested) / 100.0
	units := a.InitialUnits
	manualDelta := 0.0

	txUnits := func(tr db.Transaction, amt float64) float64 {
		if tr.AssetUnits > 0 {
			return tr.AssetUnits
		}
		p := priceOnOrBefore(c.prices, tr.Date)
		if p <= 0 {
			p = a.LastPrice
		}
		if p > 0 && c.fxRate > 0 {
			return amt / (p * c.fxRate)
		}
		return 0
	}

	for _, tr := range c.txs {
		isIn := db.IsTransferIn(tr.CategoryName)
		amt := float64(tr.Amount) / 100.0

		if a.InitialDate != "" && date < a.InitialDate {
			// Walk backwards from baseline: undo transfers that happened between (date, initial_date].
			if tr.Date > date && tr.Date <= a.InitialDate {
				if isIn {
					investedCZK += amt
					manualDelta += amt
					if a.Kind != db.AssetKindManual {
						units += txUnits(tr, amt)
					}
				} else {
					investedCZK -= amt
					manualDelta -= amt
					if a.Kind != db.AssetKindManual {
						units -= txUnits(tr, amt)
					}
				}
			}
			continue
		}

		// Forward from baseline (or from zero when no baseline date is set).
		if tr.Date > date {
			break
		}
		if a.InitialDate != "" && tr.Date <= a.InitialDate {
			continue
		}
		if isIn {
			investedCZK -= amt
			manualDelta -= amt
		} else {
			investedCZK += amt
			manualDelta += amt
		}
		if a.Kind != db.AssetKindManual {
			u := txUnits(tr, amt)
			if isIn {
				units -= u
			} else {
				units += u
			}
		}
	}
	if units < 0 {
		units = 0
	}

	if a.Kind == db.AssetKindManual {
		if len(c.prices) > 0 {
			idx := sort.Search(len(c.prices), func(i int) bool {
				return c.prices[i].Date > date
			}) - 1
			if idx >= 0 {
				valueCZK = c.prices[idx].Price
			} else if a.ManualValue > 0 && a.InitialDate != "" && date < a.InitialDate {
				valueCZK = math.Max(0, float64(a.ManualValue)/100.0+manualDelta)
			} else {
				valueCZK = math.Max(0, investedCZK)
			}
		} else if a.ManualValue > 0 {
			valueCZK = math.Max(0, float64(a.ManualValue)/100.0+manualDelta)
		} else {
			valueCZK = math.Max(0, investedCZK)
		}
	} else {
		p := priceOnOrBefore(c.prices, date)
		if p <= 0 {
			p = a.LastPrice
		}
		valueCZK = units * p * c.fxRate
	}

	if investedCZK < 0 {
		investedCZK = 0
	}
	return valueCZK, investedCZK
}

func buildSparkline(prices []db.AssetPricePoint) (string, string) {
	if len(prices) < 2 {
		return "", "#94a3b8"
	}
	pts := prices
	if len(pts) > 30 {
		pts = pts[len(pts)-30:]
	}
	minP, maxP := pts[0].Price, pts[0].Price
	for _, p := range pts {
		if p.Price < minP {
			minP = p.Price
		}
		if p.Price > maxP {
			maxP = p.Price
		}
	}
	span := maxP - minP
	if span <= 0 {
		span = 1
	}

	const w, h = 100.0, 30.0
	coords := make([]string, len(pts))
	for i, p := range pts {
		x := (float64(i) / float64(len(pts)-1)) * w
		y := h - 3 - ((p.Price-minP)/span)*(h-6)
		coords[i] = fmt.Sprintf("%.1f,%.1f", x, y)
	}
	color := "#16a34a"
	if pts[len(pts)-1].Price < pts[0].Price {
		color = "#dc2626"
	}
	return strings.Join(coords, " "), color
}

func formatCompactNumber(v float64, unit string) string {
	abs := math.Abs(v)
	var s string
	switch {
	case abs >= 1_000_000:
		s = fmt.Sprintf("%.2fM", v/1_000_000)
	case abs >= 10_000:
		s = fmt.Sprintf("%.0fk", v/1_000)
	case abs >= 1_000:
		s = fmt.Sprintf("%.1fk", v/1_000)
	default:
		s = fmt.Sprintf("%.0f", v)
	}
	if unit != "" {
		return s + " " + unit
	}
	return s
}

func buildSVGLineChart(dates []string, values []float64, invested []float64, unit string) SVGLineChart {
	if len(dates) < 2 || len(values) != len(dates) {
		return SVGLineChart{}
	}

	// Downsample to at most 64 points for crisp, lightweight SVG.
	if len(dates) > 64 {
		step := float64(len(dates)-1) / 63.0
		sd := make([]string, 64)
		sv := make([]float64, 64)
		var si []float64
		if len(invested) == len(dates) {
			si = make([]float64, 64)
		}
		for i := 0; i < 64; i++ {
			idx := int(math.Round(float64(i) * step))
			if idx >= len(dates) {
				idx = len(dates) - 1
			}
			sd[i] = dates[idx]
			sv[i] = values[idx]
			if si != nil {
				si[i] = invested[idx]
			}
		}
		dates, values, invested = sd, sv, si
	}

	hasInv := len(invested) == len(dates)
	minV, maxV := values[0], values[0]
	for i, v := range values {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
		if hasInv {
			if invested[i] < minV {
				minV = invested[i]
			}
			if invested[i] > maxV {
				maxV = invested[i]
			}
		}
	}
	if minV == maxV {
		minV = math.Max(0, minV*0.95)
		maxV = maxV * 1.05
		if maxV == 0 {
			maxV = 1
		}
	} else {
		pad := (maxV - minV) * 0.08
		minV = math.Max(0, minV-pad)
		maxV = maxV + pad
	}

	const (
		leftPad   = 62.0
		rightPad  = 14.0
		topPad    = 14.0
		bottomPad = 24.0
		width     = 720.0
		height    = 220.0
	)
	plotW := width - leftPad - rightPad
	plotH := height - topPad - bottomPad

	toX := func(i int) float64 {
		return leftPad + (float64(i)/float64(len(dates)-1))*plotW
	}
	// Use true calendar-time X positioning when dates parse as YYYY-MM-DD.
	parsedTimes := make([]int64, len(dates))
	allParsed := true
	for i, d := range dates {
		if t, err := time.Parse("2006-01-02", d); err == nil {
			parsedTimes[i] = t.Unix()
		} else {
			allParsed = false
			break
		}
	}
	midLabel := dates[len(dates)/2]
	if allParsed && parsedTimes[len(parsedTimes)-1] > parsedTimes[0] {
		minT := float64(parsedTimes[0])
		spanT := float64(parsedTimes[len(parsedTimes)-1] - parsedTimes[0])
		toX = func(i int) float64 {
			return leftPad + ((float64(parsedTimes[i])-minT)/spanT)*plotW
		}
		midUnix := parsedTimes[0] + (parsedTimes[len(parsedTimes)-1]-parsedTimes[0])/2
		midLabel = time.Unix(midUnix, 0).UTC().Format("2006-01-02")
	}
	toY := func(v float64) float64 {
		return topPad + plotH - ((v-minV)/(maxV-minV))*plotH
	}

	var valCoords, invCoords []string
	var pts []SVGChartPoint
	for i := range dates {
		x := toX(i)
		y := toY(values[i])
		valCoords = append(valCoords, fmt.Sprintf("%.1f,%.1f", x, y))

		tip := fmt.Sprintf("%s: %.0f %s", dates[i], values[i], unit)
		if hasInv {
			iy := toY(invested[i])
			invCoords = append(invCoords, fmt.Sprintf("%.1f,%.1f", x, iy))
			tip = fmt.Sprintf("%s · Value: %.0f %s · Invested: %.0f %s", dates[i], values[i], unit, invested[i], unit)
		}
		pts = append(pts, SVGChartPoint{X: x, Y: y, Tooltip: tip})
	}

	valPath := "M " + strings.Join(valCoords, " L ")
	areaPath := fmt.Sprintf("%s L %.1f,%.1f L %.1f,%.1f Z", valPath, toX(len(dates)-1), topPad+plotH, toX(0), topPad+plotH)
	invPath := ""
	if hasInv {
		invPath = "M " + strings.Join(invCoords, " L ")
	}

	gridLines := make([]SVGGridLine, 4)
	for i := 0; i < 4; i++ {
		frac := float64(i) / 3.0
		v := maxV - frac*(maxV-minV)
		gridLines[i] = SVGGridLine{
			Y:     topPad + frac*plotH,
			Label: formatCompactNumber(v, ""),
		}
	}

	firstVal := values[0]
	lastVal := values[len(values)-1]
	changeLabel := ""
	isPos := lastVal >= firstVal
	if firstVal > 0 {
		pct := ((lastVal - firstVal) / firstVal) * 100
		sign := "+"
		if pct < 0 {
			sign = ""
		}
		changeLabel = fmt.Sprintf("%s%.1f%%", sign, pct)
	}

	return SVGLineChart{
		HasData:        true,
		ValuePath:      valPath,
		AreaPath:       areaPath,
		InvestedPath:   invPath,
		HasInvested:    hasInv,
		Points:         pts,
		GridLines:      gridLines,
		StartLabel:     dates[0],
		MidLabel:       midLabel,
		EndLabel:       dates[len(dates)-1],
		LatestLabel:    formatCompactNumber(lastVal, unit),
		ChangePctLabel: changeLabel,
		IsPositive:     isPos,
	}
}

// HandleAssets renders GET /assets (portfolio overview + SVG chart + allocation).
func (h *Handler) HandleAssets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rangeKey := normalizeAssetRange(r.URL.Query().Get("range"))

	assets, err := h.store.ListAssets(ctx)
	if err != nil {
		http.Error(w, "Failed to load assets: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Best-effort refresh of stale market prices (cached in SQLite for 1 hour).
	for i := range assets {
		if updated, err := h.market.RefreshIfStale(ctx, h.store, assets[i], assetPriceCacheTTL); err == nil {
			assets[i] = updated
		}
	}

	computed := make([]computedAsset, 0, len(assets))
	var totalValue, totalInvested int64
	for _, a := range assets {
		c, err := h.computeAsset(ctx, a)
		if err != nil {
			http.Error(w, "Failed to compute asset: "+err.Error(), http.StatusInternalServerError)
			return
		}
		computed = append(computed, c)
		totalValue += c.summary.ValueCents
		totalInvested += c.summary.InvestedCents
	}

	summaries := make([]AssetSummaryView, len(computed))
	var alloc []AssetAllocationSlice
	groupMap := map[string]*AssetAllocationSlice{
		db.AssetKindCash:   {Name: "Cash", Color: "#64748b", Icon: "💳"},
		db.AssetKindETF:    {Name: "ETF", Color: "#2563eb", Icon: "📈"},
		db.AssetKindCrypto: {Name: "Crypto", Color: "#f59e0b", Icon: "₿"},
		db.AssetKindManual: {Name: "Savings / Funds", Color: "#10b981", Icon: "🏦"},
	}

	for i, c := range computed {
		if totalValue > 0 && c.summary.ValueCents > 0 {
			c.summary.SharePct = (float64(c.summary.ValueCents) / float64(totalValue)) * 100
			alloc = append(alloc, AssetAllocationSlice{
				Name:       c.summary.Asset.Name,
				Color:      c.summary.Asset.Color,
				Icon:       c.summary.Asset.Icon,
				Total:      c.summary.ValueCents,
				Percentage: c.summary.SharePct,
			})
			if g, ok := groupMap[c.summary.Asset.Kind]; ok {
				g.Total += c.summary.ValueCents
			}
		}
		summaries[i] = c.summary
	}

	// Build allocation donut gradient.
	sort.Slice(alloc, func(i, j int) bool { return alloc[i].Total > alloc[j].Total })
	var gradParts []string
	cursor := 0.0
	for _, s := range alloc {
		next := cursor + s.Percentage
		gradParts = append(gradParts, fmt.Sprintf("%s %.2f%% %.2f%%", s.Color, cursor, next))
		cursor = next
	}
	donutGrad := ""
	if len(gradParts) > 0 {
		donutGrad = "conic-gradient(" + strings.Join(gradParts, ", ") + ")"
	}

	var groupTotals []AssetAllocationSlice
	for _, key := range []string{db.AssetKindCash, db.AssetKindETF, db.AssetKindCrypto, db.AssetKindManual} {
		g := groupMap[key]
		if g.Total > 0 && totalValue > 0 {
			g.Percentage = (float64(g.Total) / float64(totalValue)) * 100
			groupTotals = append(groupTotals, *g)
		}
	}

	// Build combined portfolio SVG time-series chart.
	fromDate := rangeStartDate(rangeKey)
	earliestMarketDate := ""
	for _, c := range computed {
		if c.summary.Asset.Kind == db.AssetKindManual || c.summary.Asset.Kind == db.AssetKindCash {
			continue
		}
		for _, p := range c.prices {
			if earliestMarketDate == "" || p.Date < earliestMarketDate {
				earliestMarketDate = p.Date
			}
		}
	}

	dateSet := make(map[string]struct{})
	for _, c := range computed {
		for _, p := range c.prices {
			if fromDate == "" || p.Date >= fromDate {
				dateSet[p.Date] = struct{}{}
			}
		}
		for _, tr := range c.txs {
			// Skip pre-baseline transfers (already folded into initial_units / initial_invested).
			if c.summary.Asset.InitialDate != "" && tr.Date <= c.summary.Asset.InitialDate {
				continue
			}
			// Don't stretch portfolio chart before earliest market price history when range is "all".
			if fromDate == "" && earliestMarketDate != "" && tr.Date < earliestMarketDate {
				continue
			}
			if fromDate == "" || tr.Date >= fromDate {
				dateSet[tr.Date] = struct{}{}
			}
		}
	}
	if len(computed) > 0 {
		dateSet[todayISO()] = struct{}{}
	}

	dates := make([]string, 0, len(dateSet))
	for d := range dateSet {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	var portValues, portInvested []float64
	for _, d := range dates {
		var sumV, sumI float64
		for _, c := range computed {
			v, inv := c.stateOnDate(d)
			sumV += v
			sumI += inv
		}
		portValues = append(portValues, sumV)
		portInvested = append(portInvested, sumI)
	}
	portfolioChart := buildSVGLineChart(dates, portValues, portInvested, "Kč")

	totalGain := totalValue - totalInvested
	var totalGainPct float64
	hasTotalGain := totalInvested > 0
	if hasTotalGain {
		totalGainPct = (float64(totalGain) / float64(totalInvested)) * 100
	}

	currencies, _ := h.store.ListCurrencies(ctx)

	h.render(w, r, "assets.html", PageData{
		Title:     "Assets",
		ActiveNav: "assets",
		Data: AssetsOverviewView{
			Assets:          summaries,
			TotalValueCents: totalValue,
			TotalInvested:   totalInvested,
			TotalGainCents:  totalGain,
			TotalGainPct:    totalGainPct,
			HasTotalGain:    hasTotalGain,
			IsTotalPositive: totalGain >= 0,
			Range:           rangeKey,
			PortfolioChart:  portfolioChart,
			Allocation:      alloc,
			DonutGradient:   donutGrad,
			GroupTotals:     groupTotals,
			Today:           todayISO(),
			Currencies:      currencies,
		},
	})
}

// HandleCreateAsset handles POST /assets.
func (h *Handler) HandleCreateAsset(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		redirectErr(w, r, "/assets", "Asset name is required.")
		return
	}

	kind := strings.TrimSpace(r.FormValue("kind"))
	if kind != db.AssetKindETF && kind != db.AssetKindCrypto && kind != db.AssetKindManual && kind != db.AssetKindCash {
		kind = db.AssetKindETF
	}

	ticker := market.NormalizeTicker(kind, r.FormValue("ticker"))
	currency := strings.ToUpper(strings.TrimSpace(r.FormValue("currency")))
	if kind == db.AssetKindManual || kind == db.AssetKindCash {
		ticker = ""
		currency = db.BaseCurrencyCode
	} else if currency == "" {
		if kind == db.AssetKindCrypto {
			currency = "USD"
		} else {
			currency = "EUR"
		}
	}

	var initUnits float64
	if raw := strings.TrimSpace(strings.ReplaceAll(r.FormValue("initial_units"), ",", ".")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v >= 0 {
			initUnits = v
		}
	}

	var initInvested int64
	if raw := strings.TrimSpace(r.FormValue("initial_invested")); raw != "" {
		if c, err := parseMoneyToCents(raw); err == nil && c >= 0 {
			initInvested = c
		}
	}

	var manualVal int64
	if raw := strings.TrimSpace(r.FormValue("manual_value")); raw != "" {
		if c, err := parseMoneyToCents(raw); err == nil && c >= 0 {
			manualVal = c
		}
	}

	initDate := strings.TrimSpace(r.FormValue("initial_date"))
	if initDate != "" {
		if _, err := time.Parse("2006-01-02", initDate); err != nil {
			initDate = ""
		}
	}

	a := db.Asset{
		Name:            name,
		Kind:            kind,
		Ticker:          ticker,
		Currency:        currency,
		Color:           strings.TrimSpace(r.FormValue("color")),
		Icon:            strings.TrimSpace(r.FormValue("icon")),
		MatchKeywords:   strings.TrimSpace(r.FormValue("match_keywords")),
		InitialUnits:    initUnits,
		InitialInvested: initInvested,
		InitialDate:     initDate,
		ManualValue:     manualVal,
	}

	id, err := h.store.CreateAsset(r.Context(), a)
	if err != nil {
		redirectErr(w, r, "/assets", "Could not create asset.")
		return
	}
	a.ID = id

	// Immediately fetch initial price history for market assets (best-effort).
	if a.Kind != db.AssetKindManual && a.Ticker != "" {
		_, _ = h.market.RefreshAsset(r.Context(), h.store, a, "5y")
	}

	redirectMsg(w, r, "/assets/"+strconv.FormatInt(id, 10), "Asset "+a.Name+" added.")
}

// HandleRefreshAllAssets handles POST /assets/refresh.
func (h *Handler) HandleRefreshAllAssets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	assets, err := h.store.ListAssets(ctx)
	if err != nil {
		redirectErr(w, r, "/assets", "Could not load assets.")
		return
	}

	refreshed, failed := 0, 0
	for _, a := range assets {
		if a.Kind == db.AssetKindManual || a.Ticker == "" {
			continue
		}
		if _, err := h.market.RefreshAsset(ctx, h.store, a, "5y"); err != nil {
			failed++
		} else {
			refreshed++
		}
	}

	if failed > 0 && refreshed == 0 {
		redirectErr(w, r, "/assets", "Could not refresh market prices right now (offline or Yahoo Finance unavailable).")
		return
	}
	msg := fmt.Sprintf("Refreshed %d market asset(s).", refreshed)
	if failed > 0 {
		msg = fmt.Sprintf("Refreshed %d asset(s) (%d failed).", refreshed, failed)
	}
	redirectMsg(w, r, "/assets", msg)
}

// HandleAssetDetail renders GET /assets/{id}.
func (h *Handler) HandleAssetDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid asset ID", http.StatusBadRequest)
		return
	}

	a, err := h.store.GetAsset(ctx, id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			redirectErr(w, r, "/assets", "Asset not found.")
			return
		}
		http.Error(w, "Failed to load asset: "+err.Error(), http.StatusInternalServerError)
		return
	}

	if updated, err := h.market.RefreshIfStale(ctx, h.store, a, assetPriceCacheTTL); err == nil {
		a = updated
	}

	c, err := h.computeAsset(ctx, a)
	if err != nil {
		http.Error(w, "Failed to compute asset: "+err.Error(), http.StatusInternalServerError)
		return
	}

	rangeKey := normalizeAssetRange(r.URL.Query().Get("range"))
	fromDate := rangeStartDate(rangeKey)

	var chart SVGLineChart
	if a.Kind == db.AssetKindManual || a.Kind == db.AssetKindCash {
		dateSet := make(map[string]struct{})
		for _, p := range c.prices {
			if fromDate == "" || p.Date >= fromDate {
				dateSet[p.Date] = struct{}{}
			}
		}
		for _, tr := range c.txs {
			if fromDate == "" || tr.Date >= fromDate {
				dateSet[tr.Date] = struct{}{}
			}
		}
		for _, d := range c.cashflow {
			if fromDate == "" || d.Date >= fromDate {
				dateSet[d.Date] = struct{}{}
			}
		}
		if a.InitialDate != "" && (fromDate == "" || a.InitialDate >= fromDate) {
			dateSet[a.InitialDate] = struct{}{}
		}
		dateSet[todayISO()] = struct{}{}
		dates := make([]string, 0, len(dateSet))
		for d := range dateSet {
			dates = append(dates, d)
		}
		sort.Strings(dates)
		vals := make([]float64, len(dates))
		var invs []float64
		if a.Kind == db.AssetKindManual {
			invs = make([]float64, len(dates))
		}
		for i, d := range dates {
			v, inv := c.stateOnDate(d)
			vals[i] = v
			if invs != nil {
				invs[i] = inv
			}
		}
		chart = buildSVGLineChart(dates, vals, invs, "Kč")
	} else {
		var dates []string
		var vals []float64
		for _, p := range c.prices {
			if fromDate == "" || p.Date >= fromDate {
				dates = append(dates, p.Date)
				vals = append(vals, p.Price)
			}
		}
		chart = buildSVGLineChart(dates, vals, nil, a.Currency)
	}

	// Reverse transactions so newest appear first in detail table.
	txsDesc := make([]db.Transaction, len(c.txs))
	for i := range c.txs {
		txsDesc[len(c.txs)-1-i] = c.txs[i]
	}

	currencies, _ := h.store.ListCurrencies(ctx)

	h.render(w, r, "asset_detail.html", PageData{
		Title:     a.Name + " — Assets",
		ActiveNav: "assets",
		Data: AssetDetailView{
			Summary:      c.summary,
			Range:        rangeKey,
			Chart:        chart,
			Transactions: txsDesc,
			PriceHistory: c.prices,
			Today:        todayISO(),
			Currencies:   currencies,
		},
	})
}

// HandleUpdateAsset handles POST /assets/{id}/update.
func (h *Handler) HandleUpdateAsset(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid asset ID", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	existing, err := h.store.GetAsset(r.Context(), id)
	if err != nil {
		redirectErr(w, r, "/assets", "Asset not found.")
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		redirectErr(w, r, "/assets/"+strconv.FormatInt(id, 10), "Asset name is required.")
		return
	}

	kind := strings.TrimSpace(r.FormValue("kind"))
	if kind != db.AssetKindETF && kind != db.AssetKindCrypto && kind != db.AssetKindManual && kind != db.AssetKindCash {
		kind = existing.Kind
	}

	ticker := market.NormalizeTicker(kind, r.FormValue("ticker"))
	currency := strings.ToUpper(strings.TrimSpace(r.FormValue("currency")))
	if kind == db.AssetKindManual || kind == db.AssetKindCash {
		ticker = ""
		currency = db.BaseCurrencyCode
	}

	var initUnits float64
	if raw := strings.TrimSpace(strings.ReplaceAll(r.FormValue("initial_units"), ",", ".")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v >= 0 {
			initUnits = v
		}
	}

	var initInvested int64
	if raw := strings.TrimSpace(r.FormValue("initial_invested")); raw != "" {
		if c, err := parseMoneyToCents(raw); err == nil && c >= 0 {
			initInvested = c
		}
	}

	manualVal := existing.ManualValue
	if raw := strings.TrimSpace(r.FormValue("manual_value")); raw != "" {
		if c, err := parseMoneyToCents(raw); err == nil && c >= 0 {
			manualVal = c
		}
	}

	existing.Name = name
	existing.Kind = kind
	existing.Ticker = ticker
	existing.Currency = currency
	existing.Color = strings.TrimSpace(r.FormValue("color"))
	existing.Icon = strings.TrimSpace(r.FormValue("icon"))
	existing.MatchKeywords = strings.TrimSpace(r.FormValue("match_keywords"))
	existing.InitialUnits = initUnits
	existing.InitialInvested = initInvested
	existing.InitialDate = strings.TrimSpace(r.FormValue("initial_date"))
	existing.ManualValue = manualVal

	if err := h.store.UpdateAsset(r.Context(), existing); err != nil {
		redirectErr(w, r, "/assets/"+strconv.FormatInt(id, 10), "Could not update asset.")
		return
	}
	redirectMsg(w, r, "/assets/"+strconv.FormatInt(id, 10), "Asset updated.")
}

// HandleRecordManualAssetValue handles POST /assets/{id}/value.
func (h *Handler) HandleRecordManualAssetValue(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid asset ID", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}
	detailURL := "/assets/" + strconv.FormatInt(id, 10)

	cents, err := parseMoneyToCents(r.FormValue("value"))
	if err != nil || cents < 0 {
		redirectErr(w, r, detailURL, "Enter a valid balance amount.")
		return
	}
	dateStr := strings.TrimSpace(r.FormValue("date"))
	if dateStr == "" {
		dateStr = todayISO()
	} else if _, err := time.Parse("2006-01-02", dateStr); err != nil {
		redirectErr(w, r, detailURL, "Invalid date format.")
		return
	}

	if err := h.store.RecordManualAssetValue(r.Context(), id, cents, dateStr); err != nil {
		redirectErr(w, r, detailURL, "Could not save balance snapshot.")
		return
	}
	redirectMsg(w, r, detailURL, "Balance snapshot saved.")
}

// HandleRefreshAsset handles POST /assets/{id}/refresh.
func (h *Handler) HandleRefreshAsset(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid asset ID", http.StatusBadRequest)
		return
	}
	detailURL := "/assets/" + strconv.FormatInt(id, 10)

	a, err := h.store.GetAsset(r.Context(), id)
	if err != nil {
		redirectErr(w, r, "/assets", "Asset not found.")
		return
	}
	if _, err := h.market.RefreshAsset(r.Context(), h.store, a, "5y"); err != nil {
		redirectErr(w, r, detailURL, "Price refresh failed: "+err.Error())
		return
	}
	redirectMsg(w, r, detailURL, "Market price and history updated.")
}

// HandleAutoLinkAssetTransfers handles POST /assets/{id}/autolink.
func (h *Handler) HandleAutoLinkAssetTransfers(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid asset ID", http.StatusBadRequest)
		return
	}
	detailURL := "/assets/" + strconv.FormatInt(id, 10)

	a, err := h.store.GetAsset(r.Context(), id)
	if err != nil {
		redirectErr(w, r, "/assets", "Asset not found.")
		return
	}
	count, err := h.store.AutoLinkAssetTransfers(r.Context(), a, a.InitialDate)
	if err != nil {
		redirectErr(w, r, detailURL, "Could not auto-link transfers.")
		return
	}
	if count == 0 {
		redirectMsg(w, r, detailURL, "No unlinked matching transfers found.")
		return
	}
	redirectMsg(w, r, detailURL, fmt.Sprintf("Linked %d matching transfer(s) to %s.", count, a.Name))
}

// HandleDeleteAsset handles POST /assets/{id}/delete.
func (h *Handler) HandleDeleteAsset(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePathID(r)
	if !ok {
		http.Error(w, "Invalid asset ID", http.StatusBadRequest)
		return
	}
	if err := h.store.DeleteAsset(r.Context(), id); err != nil {
		redirectErr(w, r, "/assets", "Could not delete asset.")
		return
	}
	redirectMsg(w, r, "/assets", "Asset deleted (linked transfers were preserved).")
}
