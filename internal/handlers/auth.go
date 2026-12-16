package handlers

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"coins/internal/db"
)

const (
	sessionCookieName = "coins_session"
	sessionTTL        = 30 * 24 * time.Hour

	loginMaxFailures = 5
	loginRateWindow  = 5 * time.Minute
)

// loginRateLimiter tracks recent failed login attempts per client IP.
type loginRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{
		attempts: make(map[string][]time.Time),
	}
}

func (l *loginRateLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-loginRateWindow)
	recent := pruneTimestamps(l.attempts[ip], cutoff)
	if len(recent) == 0 {
		delete(l.attempts, ip)
		return true
	}
	l.attempts[ip] = recent
	return len(recent) < loginMaxFailures
}

func (l *loginRateLimiter) recordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-loginRateWindow)
	if len(l.attempts) > 1000 {
		for k, ts := range l.attempts {
			pruned := pruneTimestamps(ts, cutoff)
			if len(pruned) == 0 {
				delete(l.attempts, k)
			} else {
				l.attempts[k] = pruned
			}
		}
	}
	recent := pruneTimestamps(l.attempts[ip], cutoff)
	l.attempts[ip] = append(recent, now)
}

func (l *loginRateLimiter) reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, ip)
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	n := 0
	for _, t := range ts {
		if t.After(cutoff) {
			ts[n] = t
			n++
		}
	}
	return ts[:n]
}

func clientIP(r *http.Request) string {
	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		return cf
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if ip, _, ok := strings.Cut(xff, ","); ok {
			return strings.TrimSpace(ip)
		}
		return xff
	}
	if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

type authUserContextKey struct{}

func withAuthUser(ctx context.Context, u db.User) context.Context {
	return context.WithValue(ctx, authUserContextKey{}, u)
}

func authUserFromRequest(r *http.Request) (db.User, bool) {
	u, ok := r.Context().Value(authUserContextKey{}).(db.User)
	return u, ok
}

// requireAuth verifies the session cookie, attaches the authenticated user & userID to r.Context(),
// and redirects unauthenticated visitors to /login (or /register when no users exist yet).
func (h *Handler) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err == nil && strings.TrimSpace(cookie.Value) != "" {
			if user, err := h.store.GetUserBySession(r.Context(), cookie.Value); err == nil {
				ctx := db.WithUserID(r.Context(), user.ID)
				ctx = withAuthUser(ctx, user)
				next(w, r.WithContext(ctx))
				return
			}
		}

		// No valid session: if no accounts exist yet and registration is allowed, send to /register.
		if h.allowRegister {
			if count, err := h.store.CountUsers(r.Context()); err == nil && count == 0 {
				http.Redirect(w, r, "/register", http.StatusSeeOther)
				return
			}
		}

		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}
}

// AuthView holds view data for /login and /register.
type AuthView struct {
	Email         string
	IsFirstUser   bool
	AllowRegister bool
}

// HandleLoginPage renders GET /login.
func (h *Handler) HandleLoginPage(w http.ResponseWriter, r *http.Request) {
	if h.isAuthenticated(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	h.render(w, r, "login.html", PageData{
		Title:   "Sign In",
		HideNav: true,
		Data: AuthView{
			AllowRegister: h.allowRegister,
		},
	})
}

// HandleLogin handles POST /login.
func (h *Handler) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	ip := clientIP(r)
	now := time.Now()
	if !h.loginLimiter.allow(ip, now) {
		redirectErr(w, r, "/login", "Too many failed login attempts. Please try again in a few minutes.")
		return
	}

	email := strings.TrimSpace(r.FormValue("email"))
	password := r.FormValue("password")

	user, err := h.store.AuthenticateUser(r.Context(), email, password)
	if err != nil {
		h.loginLimiter.recordFailure(ip, now)
		redirectErr(w, r, "/login", "Invalid email or password.")
		return
	}
	h.loginLimiter.reset(ip)

	token, err := h.store.CreateSession(r.Context(), user.ID, sessionTTL)
	if err != nil {
		redirectErr(w, r, "/login", "Could not start session. Please try again.")
		return
	}

	setSessionCookie(w, r, token)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// HandleRegisterPage renders GET /register.
func (h *Handler) HandleRegisterPage(w http.ResponseWriter, r *http.Request) {
	if h.isAuthenticated(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !h.allowRegister {
		redirectErr(w, r, "/login", "Registrations are currently closed.")
		return
	}
	count, _ := h.store.CountUsers(r.Context())
	h.render(w, r, "register.html", PageData{
		Title:   "Create Account",
		HideNav: true,
		Data: AuthView{
			IsFirstUser:   count == 0,
			AllowRegister: true,
		},
	})
}

// HandleRegister handles POST /register.
func (h *Handler) HandleRegister(w http.ResponseWriter, r *http.Request) {
	if !h.allowRegister {
		redirectErr(w, r, "/login", "Registrations are currently closed.")
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form submission", http.StatusBadRequest)
		return
	}

	email := strings.ToLower(strings.TrimSpace(r.FormValue("email")))
	password := r.FormValue("password")
	confirm := r.FormValue("password_confirm")

	if !strings.Contains(email, "@") || len(email) < 5 {
		redirectErr(w, r, "/register", "Please enter a valid email address.")
		return
	}
	if len(password) < 6 {
		redirectErr(w, r, "/register", "Password must be at least 6 characters long.")
		return
	}
	if confirm != "" && password != confirm {
		redirectErr(w, r, "/register", "Passwords do not match.")
		return
	}

	user, err := h.store.CreateUser(r.Context(), email, password)
	if err != nil {
		if errors.Is(err, db.ErrDuplicateEmail) {
			redirectErr(w, r, "/register", "An account with this email already exists.")
			return
		}
		redirectErr(w, r, "/register", "Could not create account.")
		return
	}

	token, err := h.store.CreateSession(r.Context(), user.ID, sessionTTL)
	if err != nil {
		redirectErr(w, r, "/login", "Account created. Please sign in.")
		return
	}

	setSessionCookie(w, r, token)
	redirectMsg(w, r, "/", "Welcome to Coins!")
}

// HandleLogout handles POST /logout.
func (h *Handler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		_ = h.store.DeleteSession(r.Context(), cookie.Value)
	}
	clearSessionCookie(w, r)
	redirectMsg(w, r, "/login", "You have been signed out.")
}

func (h *Handler) isAuthenticated(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return false
	}
	_, err = h.store.GetUserBySession(r.Context(), cookie.Value)
	return err == nil
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
}
