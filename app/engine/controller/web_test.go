package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestWebRouteBoundaries(t *testing.T) {
	h := New(new(stub))
	for _, path := range []string{
		"/index.html", "/.gitkeep", "/assets", "/assets/", "/assets/missing.js",
		"/assets/../index.html", "/assets/%2e%2e/index.html", "/assets/..%2findex.html",
		"/web/src/main.js", "/users/alice", "/unknown?x=1",
	} {
		for _, method := range []string{"GET", "HEAD"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if w.Code != http.StatusNotFound || w.Body.String() != "404 page not found" {
				t.Errorf("%s %s: unexpected response %d %q", method, path, w.Code, w.Body)
			}
		}
	}
	for _, path := range []string{"/", "/assets/app.js"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("POST %s: got %d", path, w.Code)
		}
	}
	request(t, h, "GET", rules+"?v=1", "", http.StatusBadRequest)
	request(t, h, "GET", rules, "", http.StatusOK)
}

func TestEmbeddedWeb(t *testing.T) {
	h := New(new(stub))
	index, err := os.ReadFile("../../../web/dist/index.html")
	if os.IsNotExist(err) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("without a UI build got %d", w.Code)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}

	check := func(path, contentType string) []byte {
		t.Helper()
		var body []byte
		for _, method := range []string{"GET", "HEAD"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), contentType) {
				t.Fatalf("%s %s: got %d %v", method, path, w.Code, w.Header())
			}
			csp := w.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "default-src 'self'") || strings.Contains(csp, "unsafe-") ||
				w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("%s %s: unsafe headers %v", method, path, w.Header())
			}
			if method == "GET" {
				body = w.Body.Bytes()
			} else if w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(body)) {
				t.Fatalf("HEAD %s: got %d body bytes and headers %v", path, w.Body.Len(), w.Header())
			}
		}
		return body
	}

	if !bytes.Equal(check("/?v=1", "text/html"), index) {
		t.Fatal("response differs from the built index")
	}
	for ext, mime := range map[string]string{"js": "text/javascript", "css": "text/css"} {
		path := regexp.MustCompile(`/assets/[^"']+\.` + ext + `\b`).FindString(string(index))
		if path == "" || len(check(path+"?v=1", mime)) == 0 {
			t.Fatalf("missing %s asset", ext)
		}
	}
}
