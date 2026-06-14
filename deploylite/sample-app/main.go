// Command sample-app is the tiny workload DeployLite builds and deploys.
//
// It serves on :8000:
//
//	GET /health   -> 200 normally; 503 when env FAIL_HEALTH=true
//	GET /version  -> the VERSION env (baked from the build ARG VERSION)
//	GET /         -> a short greeting including the version
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
)

func main() {
	version := getenv("VERSION", "dev")
	failHealth := os.Getenv("FAIL_HEALTH") == "true"
	addr := ":" + getenv("PORT", "8000")

	mux := http.NewServeMux()

	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		if failHealth {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"unhealthy"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"version": version})
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"app":     "sample-app",
			"version": version,
		})
	})

	log.Printf("sample-app version=%s fail_health=%v listening on %s", version, failHealth, addr)
	srv := &http.Server{Addr: addr, Handler: mux}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
