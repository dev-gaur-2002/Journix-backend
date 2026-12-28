// Local dev server: go run ./cmd/local
package main

import (
	"log"
	"net/http"

	"journix/app"
)

func main() {
	log.Println("journix api on http://localhost:8080")
	log.Fatal(http.ListenAndServe(":8080", app.Handler()))
}
