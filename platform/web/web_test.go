package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestLocalPath(t *testing.T) {
	for next, want := range map[string]string{
		"/projects":            "/projects",
		"/projects?page=2#top": "/projects?page=2#top",
		"":                     "/",
		"projects":             "/",
		"//evil.example":       "/",
		"/\\evil.example":      "/",
		"https://evil.example": "/",
		"/%0d%0aSet-Cookie:x":  "/%0d%0aSet-Cookie:x", // Still escaped: harmless.
		"/a\r\nb":              "/",
		"/\tb":                 "/",
		"javascript:alert(1)":  "/",
	} {
		if got := LocalPath(next); got != want {
			t.Errorf("LocalPath(%q) = %q, want %q", next, got, want)
		}
	}
}

func TestSessionCookie(t *testing.T) {
	for _, tt := range []struct {
		url    string
		name   string
		secure bool
	}{
		{"https://pm.example.com", "__Host-session", true},
		{"http://localhost:8080", "session", false},
	} {
		u, _ := url.Parse(tt.url)
		s := &Site{URL: u}
		w := httptest.NewRecorder()
		s.SetSession(w, "secret")
		c := w.Result().Cookies()[0]
		if c.Name != tt.name || c.Value != "secret" || c.Secure != tt.secure || !c.HttpOnly ||
			c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
			t.Errorf("%s: cookie = %+v", tt.url, c)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(c)
		if got := s.Session(r); got != "secret" {
			t.Errorf("%s: Session = %q", tt.url, got)
		}
		w = httptest.NewRecorder()
		s.ClearSession(w)
		if c := w.Result().Cookies()[0]; c.Name != tt.name || c.MaxAge >= 0 {
			t.Errorf("%s: cleared cookie = %+v", tt.url, c)
		}
	}
}

func TestClientAddress(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:5555"
	r.Header.Add("X-Forwarded-For", "203.0.113.9, 198.51.100.7")
	r.Header.Add("X-Forwarded-For", "192.0.2.4")
	if got := (&Site{}).ClientAddress(r); got != "10.0.0.1" {
		t.Errorf("without a header: %q, want the connection's address", got)
	}
	if got := (&Site{AddressHeader: "X-Forwarded-For"}).ClientAddress(r); got != "192.0.2.4" {
		t.Errorf("with a header: %q, want the last address", got)
	}
	r.Header.Del("X-Forwarded-For")
	if got := (&Site{AddressHeader: "X-Forwarded-For"}).ClientAddress(r); got != "10.0.0.1" {
		t.Errorf("header missing: %q, want the connection's address", got)
	}
}
