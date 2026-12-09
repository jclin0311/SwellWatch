package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRoutesWorkWithAndWithoutTheAPIPrefix(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /me", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	h := withAPIPrefix(mux)

	for path, want := range map[string]int{
		"/me":     http.StatusTeapot, // behind Caddy or Vite, which strip /api
		"/api/me": http.StatusTeapot, // behind CloudFront, which does not
		"/other":  http.StatusNotFound,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("GET %s = %d, want %d", path, rec.Code, want)
		}
	}
}
