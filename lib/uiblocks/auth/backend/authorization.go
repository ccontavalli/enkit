package authbackend

import (
	"net/mail"
	"strings"
	"unicode"

	"github.com/ccontavalli/enkit/lib/oauth"
)

func normalizeEmail(email string) string {
	return strings.TrimSpace(strings.ToLower(email))
}

func identityForEmail(email string) oauth.Identity {
	email = normalizeEmail(email)
	username, organization, _ := strings.Cut(email, "@")
	return oauth.Identity{
		Id:           "email:" + email,
		Username:     username,
		Organization: organization,
	}
}

func identityEmail(identity oauth.Identity) string {
	if identity.Username != "" && identity.Organization != "" {
		return normalizeEmail(identity.GlobalName())
	}
	if email, ok := strings.CutPrefix(identity.Id, "email:"); ok {
		return normalizeEmail(email)
	}
	return normalizeEmail(identity.Id)
}

func canonicalEmailRecipient(value string) (string, bool) {
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", false
	}
	address, err := mail.ParseAddress(strings.TrimSpace(value))
	if err != nil || address == nil {
		return "", false
	}
	email := normalizeEmail(address.Address)
	username, domain, ok := strings.Cut(email, "@")
	if !ok || username == "" || domain == "" || strings.Contains(domain, "@") {
		return "", false
	}
	return email, true
}
