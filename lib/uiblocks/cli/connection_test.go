package uiblockcli

import "testing"

func TestParseCookie(t *testing.T) {
	cookie, err := ParseCookie("session=abc=123")
	if err != nil {
		t.Fatalf("ParseCookie() error = %v", err)
	}
	if cookie.Name != "session" || cookie.Value != "abc=123" {
		t.Fatalf("cookie = %#v, want session=abc=123", cookie)
	}
}

func TestParseCookieRejectsMissingName(t *testing.T) {
	if _, err := ParseCookie("=abc"); err == nil {
		t.Fatalf("ParseCookie() error = nil, want error")
	}
}
