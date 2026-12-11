package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCivilizationFlagsAreServed(t *testing.T) {
	hub, err := newApp(testDatabase(t), "", "")
	if err != nil {
		t.Fatal(err)
	}
	routes := hub.routes()
	for _, name := range budgetCivs {
		t.Run(name, func(t *testing.T) {
			path := civilizationFlag(name)
			if !strings.HasPrefix(path, "/static/flags/") || path == "/static/flags/unknown.webp" {
				t.Fatalf("civilization %q has no dedicated flag: %q", name, path)
			}
			response := httptest.NewRecorder()
			routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/webp" ||
				http.DetectContentType(response.Body.Bytes()) != "image/webp" {
				t.Fatalf("GET %s returned %d and %q, want a WebP image", path, response.Code, response.Header().Get("Content-Type"))
			}
		})
	}
}
