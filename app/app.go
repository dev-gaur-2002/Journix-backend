// Package app is the whole Journix API: auth, trades CRUD, screenshots, extraction.
package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	cookieName = "journix_session"
	maxBody    = 4 << 20 // Vercel rejects request bodies over 4.5 MB
	timeLayout = "2006-01-02T15:04"
	dateLayout = "2006-01-02"
)

var handler = newMux()

// Handler is shared by the Vercel entry point (api/index.go) and cmd/local.
func Handler() http.Handler { return handler }

func newMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", login)
	mux.HandleFunc("GET /api/trades", authed(listTrades))
	mux.HandleFunc("POST /api/trades", authed(saveTrade))
	mux.HandleFunc("PUT /api/trades/{id}", authed(saveTrade))
	mux.HandleFunc("DELETE /api/trades/{id}", authed(deleteTrade))
	mux.HandleFunc("GET /api/trades/{id}/{kind}", authed(tradeImage))
	mux.HandleFunc("POST /api/extract", authed(extract))
	return mux
}

// ---- auth ----

// sessionToken is the only valid cookie value; rotating APP_PASSWORD logs everyone out.
func sessionToken(password string) string {
	m := hmac.New(sha256.New, []byte(password))
	m.Write([]byte("journix-session"))
	return hex.EncodeToString(m.Sum(nil))
}

func login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	pw := os.Getenv("APP_PASSWORD")
	if pw == "" || subtle.ConstantTimeCompare([]byte(body.Password), []byte(pw)) != 1 {
		httpError(w, http.StatusUnauthorized, "wrong password")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    sessionToken(pw),
		Path:     "/",
		MaxAge:   30 * 24 * 3600,
		HttpOnly: true,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
		SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func authed(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pw := os.Getenv("APP_PASSWORD")
		c, err := r.Cookie(cookieName)
		// An empty password would make the token publicly computable: deny everything.
		if pw == "" || err != nil || !hmac.Equal([]byte(c.Value), []byte(sessionToken(pw))) {
			httpError(w, http.StatusUnauthorized, "login required")
			return
		}
		h(w, r)
	}
}

// ---- trades ----

type Trade struct {
	ID         int64   `json:"id"`
	ExecutedAt string  `json:"executed_at"` // chart wall-clock time, "2006-01-02T15:04"
	Level      string  `json:"level"`
	SLPips     float64 `json:"sl_pips"`
	TPPips     float64 `json:"tp_pips"`
	Result     string  `json:"result"` // "profit" | "loss"
	Notes      string  `json:"notes"`
	HasChart   bool    `json:"has_chart"`
	HasZoom    bool    `json:"has_zoom"`
	UpdatedAt  int64   `json:"updated_at"` // unix ms, busts the image cache
	RR         float64 `json:"rr"`         // targeted reward:risk, 1:RR
	R          float64 `json:"r"`          // realised: +RR on profit, -1 on loss
}

// rMultiple returns the targeted reward:risk and the realised R of a trade.
func rMultiple(slPips, tpPips float64, result string) (rr, r float64) {
	rr = tpPips / slPips
	if result == "profit" {
		return rr, rr
	}
	return rr, -1
}

const tradeCols = `id, executed_at, level, sl_pips, tp_pips, result, notes,
	chart_img IS NOT NULL, zoom_img IS NOT NULL, updated_at`

func scanTrade(row pgx.Row) (Trade, error) {
	var t Trade
	var at, updated time.Time
	err := row.Scan(&t.ID, &at, &t.Level, &t.SLPips, &t.TPPips, &t.Result, &t.Notes,
		&t.HasChart, &t.HasZoom, &updated)
	t.ExecutedAt = at.Format(timeLayout)
	t.UpdatedAt = updated.UnixMilli()
	t.RR, t.R = rMultiple(t.SLPips, t.TPPips, t.Result)
	return t, err
}

func listTrades(w http.ResponseWriter, r *http.Request) {
	from, err1 := time.Parse(dateLayout, r.URL.Query().Get("from"))
	to, err2 := time.Parse(dateLayout, r.URL.Query().Get("to"))
	if err1 != nil || err2 != nil {
		httpError(w, http.StatusBadRequest, "from and to must be YYYY-MM-DD")
		return
	}
	p, err := db(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	rows, err := p.Query(r.Context(), `SELECT `+tradeCols+` FROM trades
		WHERE executed_at >= $1 AND executed_at < $2 ORDER BY executed_at`, from, to.AddDate(0, 0, 1))
	if err != nil {
		serverError(w, err)
		return
	}
	defer rows.Close()
	trades := []Trade{}
	for rows.Next() {
		t, err := scanTrade(rows)
		if err != nil {
			serverError(w, err)
			return
		}
		trades = append(trades, t)
	}
	if err := rows.Err(); err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, trades)
}

// saveTrade handles POST /api/trades (create) and PUT /api/trades/{id} (update).
// On update, an image that isn't sent keeps the stored one.
func saveTrade(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseMultipartForm(maxBody); err != nil {
		httpError(w, http.StatusBadRequest, "form too large or malformed (max 4 MB)")
		return
	}
	at, err := time.Parse(timeLayout, r.FormValue("executed_at"))
	if err != nil {
		httpError(w, http.StatusBadRequest, "executed_at must be YYYY-MM-DDTHH:MM")
		return
	}
	sl, slErr := positive(r.FormValue("sl_pips"))
	tp, tpErr := positive(r.FormValue("tp_pips"))
	if slErr != nil || tpErr != nil {
		httpError(w, http.StatusBadRequest, "SL and TP pips must be positive numbers")
		return
	}
	result := r.FormValue("result")
	if result != "profit" && result != "loss" {
		httpError(w, http.StatusBadRequest, "result must be profit or loss")
		return
	}
	chart, err := formImage(r, "chart")
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	zoom, err := formImage(r, "zoom")
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	level := strings.TrimSpace(r.FormValue("level"))
	notes := r.FormValue("notes")

	p, err := db(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	var row pgx.Row
	if r.Method == http.MethodPost {
		row = p.QueryRow(r.Context(), `INSERT INTO trades
			(executed_at, level, sl_pips, tp_pips, result, notes, chart_img, zoom_img)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+tradeCols,
			at, level, sl, tp, result, notes, chart, zoom)
	} else {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		row = p.QueryRow(r.Context(), `UPDATE trades SET
			executed_at = $1, level = $2, sl_pips = $3, tp_pips = $4, result = $5, notes = $6,
			chart_img = COALESCE($7, chart_img), zoom_img = COALESCE($8, zoom_img),
			updated_at = CASE WHEN $7::bytea IS NULL AND $8::bytea IS NULL THEN updated_at ELSE now() END
			WHERE id = $9 RETURNING `+tradeCols,
			at, level, sl, tp, result, notes, chart, zoom, id)
	}
	t, err := scanTrade(row)
	if errors.Is(err, pgx.ErrNoRows) {
		httpError(w, http.StatusNotFound, "trade not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpError(w, http.StatusNotFound, "trade not found")
	}
	return id, err == nil
}

func positive(s string) (float64, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || !(f > 0) || math.IsInf(f, 0) { // !(f > 0) also rejects NaN
		return 0, errors.New("not a positive number")
	}
	return f, nil
}

// formImage returns the uploaded image bytes, or nil if the field wasn't sent.
func formImage(r *http.Request, field string) ([]byte, error) {
	f, _, err := r.FormFile(field)
	if errors.Is(err, http.ErrMissingFile) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if ct := http.DetectContentType(b); ct != "image/jpeg" && ct != "image/png" {
		return nil, errors.New(field + " must be a JPEG or PNG image")
	}
	return b, nil
}

func deleteTrade(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, err := db(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	tag, err := p.Exec(r.Context(), `DELETE FROM trades WHERE id = $1`, id)
	if err != nil {
		serverError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpError(w, http.StatusNotFound, "trade not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func tradeImage(w http.ResponseWriter, r *http.Request) {
	col := map[string]string{"chart": "chart_img", "zoom": "zoom_img"}[r.PathValue("kind")]
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if col == "" {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	p, err := db(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	var img []byte
	err = p.QueryRow(r.Context(), `SELECT `+col+` FROM trades WHERE id = $1`, id).Scan(&img)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && img == nil) {
		httpError(w, http.StatusNotFound, "no image")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(img))
	// URLs carry ?v=updated_at, so a replaced image gets a new URL.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Write(img)
}

func extract(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseMultipartForm(maxBody); err != nil {
		httpError(w, http.StatusBadRequest, "image too large or malformed (max 4 MB)")
		return
	}
	img, err := formImage(r, "image")
	if err == nil && img == nil {
		err = errors.New("image is required")
	}
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	s, err := extractFromImage(r.Context(), img)
	if err != nil {
		log.Printf("extract: %v", err)
		httpError(w, http.StatusBadGateway, "Couldn't read the screenshot. Fill the fields in manually.")
		return
	}
	writeJSON(w, http.StatusOK, s)
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func serverError(w http.ResponseWriter, err error) {
	log.Printf("server error: %v", err)
	httpError(w, http.StatusInternalServerError, "server error")
}
