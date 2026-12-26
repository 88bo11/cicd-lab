package main

import (
	"fmt"
	"net/http"
	"os"
)

func main() {
	http.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		if os.Getenv("APP_MODE") == "broken" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		fmt.Fprintln(w, os.Getenv("APP_VER"))
	})
	http.ListenAndServe(":18080", nil)
}
