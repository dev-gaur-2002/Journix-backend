// Package handler is the Vercel Go function; every /api/* request is rewritten here (vercel.json).
package handler

import (
	"net/http"

	"journix/app"
)

func Handler(w http.ResponseWriter, r *http.Request) { app.Handler().ServeHTTP(w, r) }
