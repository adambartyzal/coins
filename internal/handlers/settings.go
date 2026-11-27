package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"coins/internal/db"
)

// SettingsView holds view data for GET /settings and GET /settings/currencies.
type SettingsView struct {
	ActiveCurrency db.Currency
	Currencies     []db.Currency
}

// HandleSettings renders GET /settings (hub menu).
func (h *Handler) HandleSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	active, err := h.store.GetActiveCurrency(ctx)
	if err != nil {
		http.Error(w, "Failed to load active currency: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.setCachedCurrency(ctx, active)

	h.render(w, r, "settings.html", PageData{
		Title:     "Settings",
		ActiveNav: "settings",
		Data: SettingsView{
			ActiveCurrency: active,
		},
	})
}

// HandleCurrenciesSettings renders GET /settings/currencies.
func (h *Handler) HandleCurrenciesSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	active, err := h.store.GetActiveCurrency(ctx)
	if err != nil {
		http.Error(w, "Failed to load active currency: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.setCachedCurrency(ctx, active)

	currencies, err := h.store.ListCurrencies(ctx)
	if err != nil {
		http.Error(w, "Failed to load currencies: "+err.Error(), http.StatusInternalServerError)
		return
	}

	h.render(w, r, "settings_currencies.html", PageData{
		Title:     "Currencies",
		ActiveNav: "settings",
		Data: SettingsView{
			ActiveCurrency: active,
			Currencies:     currencies,
		},
	})
}

// HandleSetActiveCurrency handles POST /settings/currency.
func (h *Handler) HandleSetActiveCurrency(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	code := strings.ToUpper(strings.TrimSpace(r.FormValue("currency")))
	if code == "" {
		http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Please select a currency."), http.StatusSeeOther)
		return
	}

	cur, err := h.store.SetActiveCurrency(r.Context(), code)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Selected currency does not exist."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Could not update currency."), http.StatusSeeOther)
		return
	}

	h.setCachedCurrency(r.Context(), cur)
	http.Redirect(w, r, appendQueryParam("/settings/currencies", "msg", "Display currency changed to "+cur.Code+"."), http.StatusSeeOther)
}

// HandleCreateCurrency handles POST /settings/currencies.
func (h *Handler) HandleCreateCurrency(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	code := strings.ToUpper(strings.TrimSpace(r.FormValue("code")))
	symbol := strings.TrimSpace(r.FormValue("symbol"))
	pos := strings.TrimSpace(r.FormValue("position"))

	if len(code) < 2 || len(code) > 8 {
		http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Currency code must be 2–8 characters (e.g. GBP, PLN)."), http.StatusSeeOther)
		return
	}
	if symbol == "" || len(symbol) > 8 {
		http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Please enter a currency symbol (e.g. £, zł)."), http.StatusSeeOther)
		return
	}
	if pos != db.CurrencyPosBefore && pos != db.CurrencyPosAfter {
		pos = db.CurrencyPosAfter
	}

	rateToBase := 1.0
	if rawRate := strings.TrimSpace(strings.ReplaceAll(r.FormValue("rate_to_base"), ",", ".")); rawRate != "" {
		parsed, err := strconv.ParseFloat(rawRate, 64)
		if err != nil || parsed <= 0 {
			http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Fallback rate must be a positive number."), http.StatusSeeOther)
			return
		}
		rateToBase = parsed
	}

	err := h.store.CreateCurrency(r.Context(), db.Currency{
		Code:       code,
		Symbol:     symbol,
		Position:   pos,
		RateToBase: rateToBase,
	})
	if err != nil {
		if errors.Is(err, db.ErrDuplicateCurrency) {
			http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Currency "+code+" already exists."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Could not add currency."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam("/settings/currencies", "msg", "Currency "+code+" added."), http.StatusSeeOther)
}

// HandleDeleteCurrency handles POST /settings/currencies/{code}/delete.
func (h *Handler) HandleDeleteCurrency(w http.ResponseWriter, r *http.Request) {
	code := strings.ToUpper(strings.TrimSpace(r.PathValue("code")))
	if code == "" {
		http.Error(w, "Invalid currency code", http.StatusBadRequest)
		return
	}

	if err := h.store.DeleteCurrency(r.Context(), code); err != nil {
		if errors.Is(err, db.ErrCurrencyInUse) {
			http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Cannot delete the currently active currency."), http.StatusSeeOther)
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Currency not found."), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, appendQueryParam("/settings/currencies", "err", "Could not delete currency."), http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, appendQueryParam("/settings/currencies", "msg", "Currency "+code+" deleted."), http.StatusSeeOther)
}
