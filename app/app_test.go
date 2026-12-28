package app

import (
	"bytes"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRMultiple(t *testing.T) {
	rr, r := rMultiple(30.06, 150.39, "profit")
	if math.Abs(rr-5.003) > 0.001 || r != rr {
		t.Fatalf("profit: rr=%v r=%v, want ~5.003 both", rr, r)
	}
	if rr, r = rMultiple(30.06, 150.39, "loss"); r != -1 || math.Abs(rr-5.003) > 0.001 {
		t.Fatalf("loss: rr=%v r=%v, want rr ~5.003, r -1", rr, r)
	}
}

func TestAuth(t *testing.T) {
	call := func(cookie string) int {
		req := httptest.NewRequest("GET", "/api/trades?from=2026-12-01&to=2026-12-31", nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		}
		rec := httptest.NewRecorder()
		authed(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })(rec, req)
		return rec.Code
	}

	t.Setenv("APP_PASSWORD", "")
	if code := call(sessionToken("")); code != 401 {
		t.Fatalf("empty APP_PASSWORD must lock everything, got %d", code)
	}

	t.Setenv("APP_PASSWORD", "hunter2-long-secret")
	if code := call(""); code != 401 {
		t.Fatalf("no cookie: got %d", code)
	}
	if code := call(sessionToken("wrong")); code != 401 {
		t.Fatalf("wrong cookie: got %d", code)
	}
	if code := call(sessionToken("hunter2-long-secret")); code != 200 {
		t.Fatalf("valid cookie: got %d", code)
	}

	rec := httptest.NewRecorder()
	login(rec, httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"password":"nope"}`)))
	if rec.Code != 401 {
		t.Fatalf("wrong password login: got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	login(rec, httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"password":"hunter2-long-secret"}`)))
	if rec.Code != 204 || !strings.Contains(rec.Header().Get("Set-Cookie"), sessionToken("hunter2-long-secret")) {
		t.Fatalf("good login: got %d, cookie %q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
}

// Validation runs before any DB access, so bad input never needs a database.
func TestSaveTradeValidation(t *testing.T) {
	good := map[string]string{"executed_at": "2026-12-01T11:10", "sl_pips": "30.06", "tp_pips": "150.39", "result": "profit"}
	cases := map[string][2]string{
		"bad time":     {"executed_at", "11:10"},
		"zero sl":      {"sl_pips", "0"},
		"negative tp":  {"tp_pips", "-5"},
		"NaN sl":       {"sl_pips", "NaN"},
		"Inf tp":       {"tp_pips", "Inf"},
		"bad result":   {"result", "breakeven"},
		"not an image": {"chart", "hello"},
	}
	for name, c := range cases {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for k, v := range good {
			if k != c[0] {
				mw.WriteField(k, v)
			}
		}
		if c[0] == "chart" {
			f, _ := mw.CreateFormFile("chart", "x.jpg")
			f.Write([]byte(c[1]))
		} else {
			mw.WriteField(c[0], c[1])
		}
		mw.Close()
		req := httptest.NewRequest("POST", "/api/trades", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		saveTrade(rec, req)
		if rec.Code != 400 {
			t.Errorf("%s: got %d, want 400 (%s)", name, rec.Code, rec.Body)
		}
	}
}
